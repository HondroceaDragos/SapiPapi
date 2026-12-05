// Package bidding implements an automated auction bidder driven by valuation.Estimator.
// It tracks rival purchases to know how many active competitors remain, ranks all outposts
// with an opportunity-cost + rank heuristic, waits briefly on round open to observe early
// bids, opens at a profit-proportional bid, and rebids in clean geometric steps when outbid.
package bidding

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"regexp"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/hackathon/sapibot/internal/client"
	"github.com/hackathon/sapibot/internal/telemetry"
	"github.com/hackathon/sapibot/internal/valuation"
	"github.com/hackathon/sapibot/internal/world"
)

const (
	defaultCooldownBuffer      = 25 * time.Millisecond
	defaultFallbackCool        = 500 * time.Millisecond
	defaultRoundDuration       = 10 * time.Second
	defaultInitialObserveDelay = 1500 * time.Millisecond // Wait briefly to observe early bids while leaving time to rebid
	defaultOpeningBidFraction  = 0.20                    // Open at up to 20% of maxBid when rivals are active
	defaultRebidStepFraction   = 0.15                    // Step 15% of remaining (maxBid - highBid) headroom when outbid
	defaultMinRebidFraction    = 0.02                    // Minimum rebid step = 2% of maxBid to prevent +1 server spam
	defaultSelectivity         = 0.90                    // Weight on future opportunity cost & top-tier rank gate
	defaultTopSnipeRank        = 2                       // Top-N unclosed outposts eligible for end-of-round +1 maxBid override
	defaultProxyJumpFraction   = 0.88                    // Proxy-style immediate deterrence jump as fraction of maxBid
)

// BidStyle selects the structural auction bidding algorithm used by Bidder.
const (
	BidStyleStandard    = ""            // Observe -> profit-scaled opening -> geometric rebid steps
	BidStyleProxy       = "proxy"       // Immediate deterrence jump to ProxyJumpFraction of maxBid
	BidStyleIncremental = "incremental" // Strict +1 minimum increment (Vickrey penny-pincher)
	BidStyleAmbush      = "ambush"      // Silent until final AmbushWindow before round close, then sharp strike
	BidStyleLateWave    = "late-wave"   // Dynamic progress curve: stingy early, normal mid-auction, 1.15x surge late
)

var bidTooLowPattern = regexp.MustCompile(`current high bid of (\d+)`)

// BidPlacer abstracts GameClient's auction bid endpoint for easy unit testing.
type BidPlacer interface {
	PlaceBid(ctx context.Context, roundID, amount int64) error
}

// Config tunes observation delay, profit-scaled bid sizing, selectivity, and safety behavior.
type Config struct {
	// DryRun evaluates and logs decisions without calling POST /auction/bid.
	DryRun bool
	// InitialObserveDelay waits briefly after a round opens before placing the first bid
	// so early rival bids are visible while still leaving most of the round for rebidding.
	// Defaults to 1.5s (clamped to <= 25% of roundDuration). Set to -1 to disable.
	InitialObserveDelay time.Duration
	// OpeningBidFraction sets the opening bid as a fraction of effectiveMaxBid when active
	// competitors remain (scaled by competition pressure). Defaults to 0.20 (20%).
	OpeningBidFraction float64
	// RebidStepFraction sets each counter-bid step as a fraction of remaining headroom
	// (maxBid - currentHighBid). Defaults to 0.15 (15%).
	RebidStepFraction float64
	// MinRebidFraction sets the minimum rebid step as a fraction of maxBid to avoid +1 spam.
	// Defaults to 0.02 (2%).
	MinRebidFraction float64
	// CooldownBuffer adds a small timing cushion on top of auctionSettings.bidCooldownMs.
	// Defaults to 25ms.
	CooldownBuffer time.Duration
	// Selectivity controls how aggressively the heuristic holds out for higher-ranked remaining
	// outposts in (0, 1]. Defaults to 0.90. Set to -1 to disable selectivity filtering.
	Selectivity float64
	// AvoidDNQ relaxes the bid ceiling from RiskAdjustedProfit up to BreakEvenBid (while still
	// preserving working capital) if we own 0 stores and <= storelessRivals+2 unclosed stores remain.
	AvoidDNQ bool
	// SnipeMode holds bids until the final SnipeWindowFraction of an auction round's timer
	// (when EndsAtEpochMs is present) to avoid early bidding wars.
	SnipeMode bool
	// SnipeWindowFraction is the final fraction of roundDuration when SnipeMode fires (default 0.35).
	SnipeWindowFraction float64
	// BargainWindowFraction is the final fraction of roundDuration when uncontested profitable
	// outposts (highBid==0) are sniped at minBid (default 0.35).
	BargainWindowFraction float64
	// TopSnipeRank enables an end-of-round +1 snipe that overrides normal maxBid caps (while
	// still preserving working capital and positive profit) for outposts ranked in the top N
	// unclosed outposts. Defaults to 2; set to -1 to disable.
	TopSnipeRank int
	// TopSnipeWindow is how close to round close the top-N +1 snipe triggers.
	// Defaults to max(900ms, bidCooldown + 350ms), clamped to <= roundDuration/3.
	TopSnipeWindow time.Duration
	// BidStyle selects the structural auction bidding mechanic (""=standard, "proxy", "incremental", "ambush", "late-wave").
	BidStyle string
	// ProxyJumpFraction sets the opening jump bid fraction of maxBid when BidStyle=="proxy" (default 0.88).
	ProxyJumpFraction float64
	// AmbushWindow sets how close to round end BidStyle=="ambush" wakes up and strikes
	// (defaults to max(1500ms, cooldown*2 + 350ms), clamped to <= roundDuration/2).
	AmbushWindow time.Duration
	// OnGameReset is optionally invoked if POST /auction/bid returns 409 GAME_RESET.
	OnGameReset func(ctx context.Context)
	// Metrics optionally records bid decision, ranking, and HTTP latencies.
	Metrics *telemetry.Tracker
}

func (c Config) normalized() Config {
	if c.InitialObserveDelay == 0 {
		c.InitialObserveDelay = defaultInitialObserveDelay
	} else if c.InitialObserveDelay < 0 {
		c.InitialObserveDelay = 0
	}
	if c.OpeningBidFraction <= 0 || c.OpeningBidFraction > 1 {
		c.OpeningBidFraction = defaultOpeningBidFraction
	}
	if c.RebidStepFraction <= 0 || c.RebidStepFraction > 1 {
		c.RebidStepFraction = defaultRebidStepFraction
	}
	if c.MinRebidFraction <= 0 || c.MinRebidFraction > 1 {
		c.MinRebidFraction = defaultMinRebidFraction
	}
	if c.CooldownBuffer < 0 {
		c.CooldownBuffer = defaultCooldownBuffer
	}
	if c.Selectivity == 0 {
		c.Selectivity = defaultSelectivity
	} else if c.Selectivity < 0 {
		c.Selectivity = 0
	} else if c.Selectivity > 1 {
		c.Selectivity = 1
	}
	if c.SnipeWindowFraction <= 0 || c.SnipeWindowFraction > 0.9 {
		c.SnipeWindowFraction = 0.35
	}
	if c.BargainWindowFraction <= 0 || c.BargainWindowFraction > 0.9 {
		c.BargainWindowFraction = 0.35
	}
	if c.TopSnipeRank == 0 {
		c.TopSnipeRank = defaultTopSnipeRank
	} else if c.TopSnipeRank < 0 {
		c.TopSnipeRank = 0
	}
	if c.ProxyJumpFraction <= 0 || c.ProxyJumpFraction > 1 {
		c.ProxyJumpFraction = defaultProxyJumpFraction
	}
	return c
}

// Decision captures a single bidding evaluation result for one open round.
type Decision struct {
	RoundID           int64
	StoreName         string
	ShouldBid         bool
	BidAmount         int64
	OutpostRank       int
	TotalOutposts     int
	OpportunityCost   int64
	ActiveCompetitors int
	RivalSlotsLeft    int
	DecisionDuration  time.Duration
	RankDuration      time.Duration
	Evaluation        valuation.BidEvaluation
	Reason            string
}

// Bidder coordinates automated auction bidding (with rebidding when outbid) on its own goroutine.
type Bidder struct {
	cfg       Config
	placer    BidPlacer
	world     *world.State
	estimator *valuation.Estimator

	wakeCh chan struct{}

	mu                sync.Mutex
	nextBidAllowedAt  time.Time
	roundFirstSeen    map[int64]time.Time // roundID -> local timestamp when first seen OPEN
	observedLogged    map[int64]bool      // roundID -> already logged initial observation wait
	optimisticLeads   map[int64]int64     // roundID -> our accepted bid awaiting SSE confirmation
	knownHighFloors   map[int64]int64     // roundID -> higher bid learned from BID_TOO_LOW before SSE updates
	closedRounds      map[int64]bool      // roundIDs confirmed closed/expired via HTTP error
	lastLoggedRoundID map[int64]int64     // roundID -> last logged highBid (prevents log spam on pass/dry-run)
	biddingDisabled   bool                // set on STORE_LIMIT_REACHED, NOT_PARTICIPANT, or 401
	ratioSampleSum    float64             // Bayesian clearing-price sample sum
	ratioSampleCount  int                 // Bayesian clearing-price sample count
}

// New creates a Bidder wired to placer, world state, and valuation estimator.
func New(cfg Config, placer BidPlacer, worldState *world.State, estimator *valuation.Estimator) *Bidder {
	return &Bidder{
		cfg:               cfg.normalized(),
		placer:            placer,
		world:             worldState,
		estimator:         estimator,
		wakeCh:            make(chan struct{}, 1),
		roundFirstSeen:    make(map[int64]time.Time),
		observedLogged:    make(map[int64]bool),
		optimisticLeads:   make(map[int64]int64),
		knownHighFloors:   make(map[int64]int64),
		closedRounds:      make(map[int64]bool),
		lastLoggedRoundID: make(map[int64]int64),
	}
}

// Notify signals the bidder that auction/world state has changed. Non-blocking.
func (b *Bidder) Notify() {
	select {
	case b.wakeCh <- struct{}{}:
	default:
	}
}

// RecordClosedRound feeds a closed auction's clearing price into the market price-ratio
// estimator so the heuristic adapts quickly to passive or aggressive rivals.
func (b *Bidder) RecordClosedRound(snap world.Snapshot, ev client.AuctionEvent) {
	val, ok := b.estimator.ValueOutpost(snap, ev.StoreName)
	if !ok || val.RiskAdjustedProfit <= 0 {
		return
	}

	var winBid int64
	if ev.WinOutcome == client.WinOutcomeHighBidder || ev.WinOutcome == client.WinOutcomeFallback {
		winBid = ev.CurrentHighBid
	}

	sample := float64(winBid) / val.RiskAdjustedProfit
	if sample < 0 {
		sample = 0
	} else if sample > 1 {
		sample = 1
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	b.ratioSampleSum += sample
	b.ratioSampleCount++
}

// Reset clears per-auction tracking state (for example after a game reset).
func (b *Bidder) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nextBidAllowedAt = time.Time{}
	clear(b.roundFirstSeen)
	clear(b.observedLogged)
	clear(b.optimisticLeads)
	clear(b.knownHighFloors)
	clear(b.closedRounds)
	clear(b.lastLoggedRoundID)
	b.biddingDisabled = false
	b.ratioSampleSum = 0
	b.ratioSampleCount = 0
}

// Run processes auction updates and places bids/rebids until ctx is cancelled.
func (b *Bidder) Run(ctx context.Context) {
	var timer *time.Timer
	var timerCh <-chan time.Time

	stopTimer := func() {
		if timer != nil {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer = nil
			timerCh = nil
		}
	}
	defer stopTimer()

	for {
		select {
		case <-ctx.Done():
			return
		case <-b.wakeCh:
			stopTimer()
			if wait := b.step(ctx); wait > 0 {
				timer = time.NewTimer(wait)
				timerCh = timer.C
			}
		case <-timerCh:
			timer = nil
			timerCh = nil
			if wait := b.step(ctx); wait > 0 {
				timer = time.NewTimer(wait)
				timerCh = timer.C
			}
		}
	}
}

// step inspects open auctions, honors any initial observation delay and bid cooldown,
// and executes at most one bid/rebid. Returns a positive wait duration when a future wake is needed.
func (b *Bidder) step(ctx context.Context) time.Duration {
	if ctx.Err() != nil {
		return 0
	}

	snap := b.world.Snapshot()
	if snap.Phase != client.PhaseAuction || len(snap.ActiveAuctions) == 0 {
		return 0
	}

	now := time.Now()
	b.reconcileWithSnapshot(snap, now)

	b.mu.Lock()
	if b.biddingDisabled {
		b.mu.Unlock()
		return 0
	}
	nextAllowed := b.nextBidAllowedAt
	b.mu.Unlock()

	decisionStart := time.Now()
	decision, ready, earliestWait := b.pickBestReadyBid(snap, now)
	decisionDur := time.Since(decisionStart)
	if !ready {
		return earliestWait
	}
	decision.DecisionDuration = decisionDur
	b.cfg.Metrics.Record("bid_decision", decisionDur)

	if b.cfg.DryRun {
		b.logDecisionOnce(decision, snap.ActiveAuctions[decision.RoundID].CurrentHighBid)
		return earliestWait
	}

	// Honor bid cooldown before firing POST /auction/bid.
	if now.Before(nextAllowed) {
		return time.Until(nextAllowed)
	}

	b.executeBid(ctx, snap, decision)

	b.mu.Lock()
	disabled := b.biddingDisabled
	coolWait := time.Until(b.nextBidAllowedAt)
	b.mu.Unlock()
	if disabled {
		return 0
	}

	if len(b.world.Snapshot().ActiveAuctions) == 0 {
		return 0
	}
	if earliestWait > 0 && (coolWait <= 0 || earliestWait < coolWait) {
		return earliestWait
	}
	if coolWait > 0 {
		return coolWait
	}
	return 0
}

// reconcileWithSnapshot tracks first-seen timestamps and drops stale optimistic leads once outbid.
func (b *Bidder) reconcileWithSnapshot(snap world.Snapshot, now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()

	for roundID, round := range snap.ActiveAuctions {
		if round.Status == client.AuctionStatusOpen {
			if _, seen := b.roundFirstSeen[roundID]; !seen {
				b.roundFirstSeen[roundID] = now
			}
		}
	}

	for roundID, ourBid := range b.optimisticLeads {
		round, stillOpen := snap.ActiveAuctions[roundID]
		if !stillOpen {
			delete(b.optimisticLeads, roundID)
			continue
		}
		if round.CurrentHighBid > ourBid && round.CurrentLeader != snap.TeamName {
			delete(b.optimisticLeads, roundID)
		}
	}

	for roundID := range b.knownHighFloors {
		round, stillOpen := snap.ActiveAuctions[roundID]
		if !stillOpen || round.CurrentHighBid >= b.knownHighFloors[roundID] {
			delete(b.knownHighFloors, roundID)
		}
	}

	for roundID := range b.roundFirstSeen {
		if _, stillOpen := snap.ActiveAuctions[roundID]; !stillOpen {
			delete(b.roundFirstSeen, roundID)
			delete(b.observedLogged, roundID)
		}
	}
	for roundID := range b.closedRounds {
		if _, stillOpen := snap.ActiveAuctions[roundID]; !stillOpen {
			delete(b.closedRounds, roundID)
		}
	}
}

func (b *Bidder) roundReadyAtLocked(snap world.Snapshot, round client.AuctionEvent, now time.Time) time.Time {
	roundDur := time.Duration(snap.AuctionSettings.RoundDurationSeconds) * time.Second
	if roundDur <= 0 {
		roundDur = defaultRoundDuration
	}
	// In Ambush style, remain completely silent until the final AmbushWindow before round close.
	if b.cfg.BidStyle == BidStyleAmbush && round.EndsAtEpochMs > 0 {
		endsAt := time.UnixMilli(round.EndsAtEpochMs)
		ambushWin := b.cfg.AmbushWindow
		if ambushWin <= 0 {
			cool := time.Duration(snap.AuctionSettings.BidCooldownMs) * time.Millisecond
			if cool <= 0 {
				cool = defaultFallbackCool
			}
			ambushWin = cool*2 + 350*time.Millisecond
			if ambushWin < 1500*time.Millisecond {
				ambushWin = 1500 * time.Millisecond
			}
		}
		if maxWin := roundDur / 2; maxWin > 0 && ambushWin > maxWin {
			ambushWin = maxWin
		}
		strikeAt := endsAt.Add(-ambushWin)
		if strikeAt.After(now) {
			return strikeAt
		}
		return now
	}
	// In SnipeMode, hold bids until the final SnipeWindowFraction of the round when endsAt is known.
	if b.cfg.SnipeMode && round.EndsAtEpochMs > 0 {
		endsAt := time.UnixMilli(round.EndsAtEpochMs)
		snipeWin := time.Duration(float64(roundDur) * b.cfg.SnipeWindowFraction)
		if snipeWin < 1200*time.Millisecond {
			snipeWin = 1200 * time.Millisecond
		}
		snipeAt := endsAt.Add(-snipeWin)
		if snipeAt.After(now) {
			return snipeAt
		}
		return now
	}
	if b.cfg.InitialObserveDelay <= 0 {
		return now
	}
	delay := b.cfg.InitialObserveDelay
	maxDelay := roundDur / 4
	if delay > maxDelay && maxDelay > 0 {
		delay = maxDelay
	}
	firstSeen, ok := b.roundFirstSeen[round.RoundID]
	if !ok {
		firstSeen = now
		b.roundFirstSeen[round.RoundID] = now
	}
	return firstSeen.Add(delay)
}

func (b *Bidder) pickBestReadyBid(snap world.Snapshot, now time.Time) (Decision, bool, time.Duration) {
	b.mu.Lock()
	optLeads := make(map[int64]int64, len(b.optimisticLeads))
	for k, v := range b.optimisticLeads {
		optLeads[k] = v
	}
	highFloors := make(map[int64]int64, len(b.knownHighFloors))
	for k, v := range b.knownHighFloors {
		highFloors[k] = v
	}
	closed := make(map[int64]bool, len(b.closedRounds))
	for k, v := range b.closedRounds {
		closed[k] = v
	}
	readyAtByRound := make(map[int64]time.Time, len(snap.ActiveAuctions))
	for roundID, round := range snap.ActiveAuctions {
		if round.Status == client.AuctionStatusOpen {
			readyAtByRound[roundID] = b.roundReadyAtLocked(snap, round, now)
		}
	}
	b.mu.Unlock()

	// Identify rounds we are currently leading (confirmed via SSE or optimistic).
	leadingRounds := make(map[int64]int64)
	leadingStores := make(map[string]bool)
	var committedCash int64
	var committedWC int64
	for roundID, round := range snap.ActiveAuctions {
		if closed[roundID] || round.Status != client.AuctionStatusOpen {
			continue
		}
		if round.CurrentLeader == snap.TeamName {
			bidAmt := round.CurrentHighBid
			if opt, ok := optLeads[roundID]; ok && opt > bidAmt {
				bidAmt = opt
			}
			leadingRounds[roundID] = bidAmt
			leadingStores[round.StoreName] = true
			committedCash += bidAmt
			if val, ok := b.estimator.ValueOutpost(snap, round.StoreName); ok {
				committedWC += val.WorkingCapitalNeeded
			}
		} else if opt, ok := optLeads[roundID]; ok && opt > round.CurrentHighBid {
			leadingRounds[roundID] = opt
			leadingStores[round.StoreName] = true
			committedCash += opt
			if val, ok := b.estimator.ValueOutpost(snap, round.StoreName); ok {
				committedWC += val.WorkingCapitalNeeded
			}
		}
	}

	maxStores := snap.AuctionSettings.MaxStoresPerTeam
	effectiveOwned := snap.OwnedCount() + len(leadingRounds)
	if maxStores > 0 && effectiveOwned >= maxStores {
		return Decision{}, false, 0
	}
	slotsLeft := maxStores - effectiveOwned
	if slotsLeft <= 0 {
		slotsLeft = 1
	}

	// Rank ALL outposts on the map to evaluate rank gate & opportunity cost against remaining unclosed outposts.
	rankStart := time.Now()
	allRanked := b.estimator.RankOutposts(snap)
	rankDur := time.Since(rankStart)
	b.cfg.Metrics.Record("bid_rank_outposts", rankDur)
	rankByName := make(map[string]int, len(allRanked))
	unclosedValuations := make([]valuation.OutpostValuation, 0, len(allRanked))
	unclosedRankByName := make(map[string]int, len(allRanked))
	for i, v := range allRanked {
		rankByName[v.OutpostName] = i + 1
		o, exists := snap.OutpostsByName[v.OutpostName]
		if !exists || o.AuctionClosed || o.Owner != "" || leadingStores[v.OutpostName] {
			continue
		}
		unclosedValuations = append(unclosedValuations, v)
		unclosedRankByName[v.OutpostName] = len(unclosedValuations)
	}

	activeCompetitors := snap.ActiveCompetitorCount()
	rivalSlotsLeft := snap.RemainingRivalSlots()

	b.mu.Lock()
	priceRatio := b.effectivePriceRatioLocked(activeCompetitors, rivalSlotsLeft, len(unclosedValuations))
	b.mu.Unlock()

	adjSnap := snap
	adjSnap.Balance = snap.Balance - committedCash - committedWC
	if adjSnap.Balance < 0 {
		adjSnap.Balance = 0
	}

	rivals := snap.Rivals()
	storelessRivals := 0
	for _, r := range rivals {
		if r.StillInMarket && r.OwnedStores == 0 {
			storelessRivals++
		}
	}
	avoidDNQThreshold := storelessRivals + 2
	if avoidDNQThreshold < 2 {
		avoidDNQThreshold = 2
	}
	avoidDNQMode := b.cfg.AvoidDNQ && effectiveOwned == 0 && len(unclosedValuations) <= avoidDNQThreshold

	roundDur := time.Duration(snap.AuctionSettings.RoundDurationSeconds) * time.Second
	if roundDur <= 0 {
		roundDur = defaultRoundDuration
	}
	bargainWindow := time.Duration(float64(roundDur) * b.cfg.BargainWindowFraction)
	if bargainWindow < 1200*time.Millisecond {
		bargainWindow = 1200 * time.Millisecond
	}
	if bargainWindow > roundDur/2 {
		bargainWindow = roundDur / 2
	}

	cooldownDur := time.Duration(snap.AuctionSettings.BidCooldownMs) * time.Millisecond
	if cooldownDur <= 0 {
		cooldownDur = defaultFallbackCool
	}
	topSnipeWindow := b.cfg.TopSnipeWindow
	if topSnipeWindow <= 0 {
		topSnipeWindow = cooldownDur + 350*time.Millisecond
		if topSnipeWindow < 900*time.Millisecond {
			topSnipeWindow = 900 * time.Millisecond
		}
		if maxWin := roundDur / 3; maxWin > 0 && topSnipeWindow > maxWin {
			topSnipeWindow = maxWin
		}
	}

	minBid := snap.AuctionSettings.MinBid
	if minBid <= 0 {
		minBid = 1
	}

	var earliestWait time.Duration
	var candidates []Decision

	for roundID, round := range snap.ActiveAuctions {
		if closed[roundID] || round.Status != client.AuctionStatusOpen {
			continue
		}
		if _, alreadyLeading := leadingRounds[roundID]; alreadyLeading {
			continue
		}

		// Wait through the brief initial observation delay when opening on a round.
		readyAt := readyAtByRound[roundID]
		if now.Before(readyAt) {
			rem := readyAt.Sub(now)
			if earliestWait == 0 || rem < earliestWait {
				earliestWait = rem
			}
			b.logObservingOnce(roundID, round.StoreName, rankByName[round.StoreName], len(allRanked), activeCompetitors, rivalSlotsLeft, rem)
			continue
		}

		effectiveHigh := round.CurrentHighBid
		if floor, ok := highFloors[roundID]; ok && floor > effectiveHigh {
			effectiveHigh = floor
		}

		nextMinBid := effectiveHigh + 1
		if nextMinBid < minBid {
			nextMinBid = minBid
		}

		eval := b.estimator.EvaluateBid(adjSnap, round.StoreName, nextMinBid)
		baseProfitable := eval.Profitable
		baseMaxBid := eval.RecommendedMaxBid
		maxBid := eval.RecommendedMaxBid
		inLateWaveSurge := false

		// Late-wave dynamic progress curve: conserve cash in the noisy early rounds (0.72x cap),
		// bid normally mid-auction (1.0x), and surge up to 1.15x late once rivals are filled/drained
		// (always strictly preserving working capital and positive RiskAdjustedProfit).
		if b.cfg.BidStyle == BidStyleLateWave && len(allRanked) > 0 && eval.Valuation.RiskAdjustedProfit > 0 {
			closedCount := len(allRanked) - len(unclosedValuations)
			progress := float64(closedCount) / float64(len(allRanked))
			waveMult := 1.0
			switch {
			case progress < 0.35:
				waveMult = 0.72
			case progress >= 0.70:
				waveMult = 1.15
			}
			if waveMult != 1.0 && baseMaxBid > 0 {
				waveCap := int64(math.Floor(float64(baseMaxBid) * waveMult))
				cashCap := adjSnap.Balance - eval.RequiredWorkingCapital
				if cashCap < waveCap {
					waveCap = cashCap
				}
				profitLim := int64(math.Floor(eval.Valuation.RiskAdjustedProfit)) - 1
				if profitLim < waveCap {
					waveCap = profitLim
				}
				if snap.AuctionSettings.MaxBid > 0 && snap.AuctionSettings.MaxBid < waveCap {
					waveCap = snap.AuctionSettings.MaxBid
				}
				if waveCap < 0 {
					waveCap = 0
				}
				if waveMult < 1.0 {
					maxBid = waveCap
					eval.RecommendedMaxBid = maxBid
					if eval.Profitable && nextMinBid > maxBid {
						eval.Profitable = false
						eval.Reason = fmt.Sprintf("late-wave early restraint (%.0f%% closed, cap %d < bid %d)", progress*100, maxBid, nextMinBid)
					}
				} else if waveCap > maxBid {
					maxBid = waveCap
					eval.RecommendedMaxBid = maxBid
					inLateWaveSurge = true
					if !eval.Profitable && nextMinBid <= maxBid && nextMinBid >= minBid && adjSnap.Balance-nextMinBid >= eval.RequiredWorkingCapital {
						eval.Profitable = true
						eval.Reason = fmt.Sprintf("late-wave surge (%.0f%% closed, expanded cap %d)", progress*100, maxBid)
					}
				}
			}
		}

		rank := rankByName[round.StoreName]
		unclosedRank := unclosedRankByName[round.StoreName]
		oppCost := b.computeOpportunityCost(unclosedValuations, round.StoreName, slotsLeft, effectiveOwned, activeCompetitors, rivalSlotsLeft, priceRatio)

		// Detect closing bargain window: if a profitable store still has 0 bids in the final ~35%
		// of its round, snipe it cheaply instead of letting profitable outposts close with NO_BIDS.
		inClosingBargain := false
		if baseProfitable && effectiveHigh == 0 && round.EndsAtEpochMs > 0 {
			endsAt := time.UnixMilli(round.EndsAtEpochMs)
			timeLeft := endsAt.Sub(now)
			if timeLeft > 0 && timeLeft <= bargainWindow {
				inClosingBargain = true
			} else if timeLeft > bargainWindow {
				waitToBargain := timeLeft - bargainWindow
				if earliestWait == 0 || waitToBargain < earliestWait {
					earliestWait = waitToBargain
				}
			}
		}

		if eval.Profitable && !avoidDNQMode && !inClosingBargain && b.cfg.Selectivity > 0 {
			totalDemandForFirst := storelessRivals
			if effectiveOwned == 0 {
				totalDemandForFirst++
			}
			// Competition-aware rank gate: scale allowed rank with total remaining market slot demand
			// so 20 bots don't all fight over only the top ~23% while leaving profitable stores unsold.
			if len(unclosedValuations) > slotsLeft*3 && len(unclosedValuations) > totalDemandForFirst+2 && unclosedRank > 0 {
				maxAllowedRank := int(math.Ceil(float64(len(unclosedValuations)) * (1.0 - b.cfg.Selectivity*0.85)))
				compFloor := slotsLeft + int(math.Ceil(float64(rivalSlotsLeft)*0.75))
				if effectiveOwned == 0 && totalDemandForFirst+slotsLeft > compFloor {
					compFloor = totalDemandForFirst + slotsLeft
				}
				if compFloor > maxAllowedRank {
					maxAllowedRank = compFloor
				}
				// Even in crowded markets, keep the very worst bottom-tail stores gated early on
				// (they will still be sniped for minBid in the closing bargain window if uncontested).
				maxGateCap := len(unclosedValuations) - 2
				if maxGateCap < slotsLeft {
					maxGateCap = slotsLeft
				}
				if maxAllowedRank > maxGateCap {
					maxAllowedRank = maxGateCap
				}
				if maxAllowedRank < slotsLeft {
					maxAllowedRank = slotsLeft
				}
				if unclosedRank > maxAllowedRank {
					eval.Profitable = false
					eval.RecommendedMaxBid = 0
					eval.Reason = fmt.Sprintf(
						"heuristic pass (rank gate): rank %d/%d among %d unclosed (need top %d; activeRivals=%d)",
						unclosedRank, len(unclosedValuations), len(unclosedValuations), maxAllowedRank, activeCompetitors,
					)
				}
			}

			if eval.Profitable && oppCost > 0 {
				heuristicCap := int64(math.Floor(eval.Valuation.RiskAdjustedProfit)) - oppCost
				if heuristicCap < maxBid {
					maxBid = heuristicCap
				}
				if maxBid < 0 {
					maxBid = 0
				}
				eval.RecommendedMaxBid = maxBid
				if nextMinBid > maxBid {
					eval.Profitable = false
					eval.Reason = fmt.Sprintf(
						"heuristic pass: rank %d/%d, net %d < oppCost %d (maxBid %d; unclosed=%d activeRivals=%d clearing=%.0f%%)",
						rank, len(allRanked), eval.ExpectedNetProfit, oppCost, maxBid, len(unclosedValuations)-1, activeCompetitors, priceRatio*100,
					)
				} else {
					eval.Reason = fmt.Sprintf(
						"heuristic bid: rank %d/%d, net +%d >= oppCost %d (maxBid %d; activeRivals=%d)",
						rank, len(allRanked), eval.ExpectedNetProfit, oppCost, maxBid, activeCompetitors,
					)
				}
			}
		} else if inClosingBargain {
			maxBid = baseMaxBid
			oppCost = 0
			eval.RecommendedMaxBid = maxBid
			eval.Reason = fmt.Sprintf("closing bargain snipe (0 bids near round close; rank %d/%d, maxBid %d)", rank, len(allRanked), maxBid)
		}

		if !eval.Profitable && avoidDNQMode && eval.Valuation.RiskAdjustedProfit > 0 {
			cashCap := adjSnap.Balance - eval.RequiredWorkingCapital
			// Even in AvoidDNQ survival mode, cap at 75% of RiskAdjustedProfit and 50% of balance.
			dnqCap := int64(math.Floor(eval.Valuation.RiskAdjustedProfit * 0.75))
			balCap := int64(math.Floor(float64(adjSnap.Balance) * 0.50))
			if balCap < dnqCap {
				dnqCap = balCap
			}
			if cashCap < dnqCap {
				dnqCap = cashCap
			}
			if snap.AuctionSettings.MaxBid > 0 && dnqCap > snap.AuctionSettings.MaxBid {
				dnqCap = snap.AuctionSettings.MaxBid
			}
			if nextMinBid <= dnqCap && dnqCap >= minBid {
				maxBid = dnqCap
				oppCost = 0
				eval.RecommendedMaxBid = dnqCap
				eval.Profitable = true
				eval.Reason = "avoid-DNQ survival bid (up to 75% risk-adj profit, working capital preserved)"
			}
		}

		// Top-N end-of-round +1 snipe: if this outpost is in the top TopSnipeRank (default top 2)
		// and normal maxBid/opportunity-cost caps rejected it, override normal maxBid caps at the
		// end of the round timer and bid effectiveHigh + 1 (still requiring working capital and
		// positive RiskAdjustedProfit).
		inTopSnipe := false
		if !eval.Profitable && b.cfg.TopSnipeRank > 0 && unclosedRank >= 1 && unclosedRank <= b.cfg.TopSnipeRank &&
			round.EndsAtEpochMs > 0 && eval.Valuation.RiskAdjustedProfit > 0 {
			snipeCap := int64(math.Floor(eval.Valuation.RiskAdjustedProfit)) - 1
			cashCap := adjSnap.Balance - eval.RequiredWorkingCapital
			if cashCap < snipeCap {
				snipeCap = cashCap
			}
			if snap.AuctionSettings.MaxBid > 0 && snap.AuctionSettings.MaxBid < snipeCap {
				snipeCap = snap.AuctionSettings.MaxBid
			}
			if nextMinBid <= snipeCap && nextMinBid >= minBid {
				endsAt := time.UnixMilli(round.EndsAtEpochMs)
				timeLeft := endsAt.Sub(now)
				if timeLeft > 0 && timeLeft <= topSnipeWindow {
					inTopSnipe = true
					maxBid = snipeCap
					oppCost = 0
					eval.RecommendedMaxBid = snipeCap
					eval.Profitable = true
					eval.Reason = fmt.Sprintf(
						"top-%d end-of-round +1 snipe (rank %d/%d, overriding maxBid %d -> %d)",
						b.cfg.TopSnipeRank, unclosedRank, len(unclosedValuations), baseMaxBid, nextMinBid,
					)
				} else if !eval.Profitable && timeLeft > topSnipeWindow {
					waitToSnipe := timeLeft - topSnipeWindow
					if earliestWait == 0 || waitToSnipe < earliestWait {
						earliestWait = waitToSnipe
					}
				}
			}
		}

		if !eval.Profitable {
			b.logPassOnce(roundID, effectiveHigh, round.StoreName, rank, len(allRanked), oppCost, activeCompetitors, rivalSlotsLeft, rankDur, eval)
			continue
		}

		var bidAmount int64
		if inTopSnipe {
			// Exact +1 snipe right before round close.
			bidAmount = nextMinBid
		} else if inClosingBargain && effectiveHigh == 0 {
			// Snipe uncontested rounds at minBid instead of bidding up against nobody.
			bidAmount = minBid
		} else {
			bidAmount = b.chooseBidAmount(effectiveHigh, minBid, maxBid, activeCompetitors, rivalSlotsLeft)
		}
		if bidAmount < nextMinBid || bidAmount > maxBid {
			continue
		}

		finalEval := eval
		if bidAmount != nextMinBid {
			finalEval = b.estimator.EvaluateBid(adjSnap, round.StoreName, bidAmount)
			finalEval.RecommendedMaxBid = maxBid
			if avoidDNQMode || (inLateWaveSurge && bidAmount <= maxBid && adjSnap.Balance-bidAmount >= eval.RequiredWorkingCapital) {
				finalEval.Profitable = true
				finalEval.Reason = eval.Reason
			} else if !finalEval.Profitable || bidAmount > maxBid {
				bidAmount = nextMinBid
				finalEval = eval
			} else {
				finalEval.Reason = eval.Reason
			}
		}

		candidates = append(candidates, Decision{
			RoundID:           roundID,
			StoreName:         round.StoreName,
			ShouldBid:         true,
			BidAmount:         bidAmount,
			OutpostRank:       rank,
			TotalOutposts:     len(allRanked),
			OpportunityCost:   oppCost,
			ActiveCompetitors: activeCompetitors,
			RivalSlotsLeft:    rivalSlotsLeft,
			RankDuration:      rankDur,
			Evaluation:        finalEval,
			Reason:            finalEval.Reason,
		})
	}

	if len(candidates) == 0 {
		return Decision{}, false, earliestWait
	}

	sort.Slice(candidates, func(i, j int) bool {
		surplusI := candidates[i].Evaluation.ExpectedNetProfit - candidates[i].OpportunityCost
		surplusJ := candidates[j].Evaluation.ExpectedNetProfit - candidates[j].OpportunityCost
		if surplusI != surplusJ {
			return surplusI > surplusJ
		}
		if candidates[i].Evaluation.ExpectedNetProfit != candidates[j].Evaluation.ExpectedNetProfit {
			return candidates[i].Evaluation.ExpectedNetProfit > candidates[j].Evaluation.ExpectedNetProfit
		}
		return candidates[i].RoundID < candidates[j].RoundID
	})
	return candidates[0], true, earliestWait
}

func (b *Bidder) computeOpportunityCost(
	unclosed []valuation.OutpostValuation,
	storeName string,
	slotsLeft int,
	effectiveOwned int,
	activeCompetitors int,
	rivalSlotsLeft int,
	priceRatio float64,
) int64 {
	if b.cfg.Selectivity <= 0 || slotsLeft <= 0 {
		return 0
	}

	futureSurpluses := make([]float64, 0, len(unclosed))
	for _, v := range unclosed {
		if v.OutpostName == storeName {
			continue
		}
		if v.RiskAdjustedProfit <= 0 {
			continue
		}
		estSurplus := v.RiskAdjustedProfit * (1.0 - priceRatio)
		if estSurplus > 0 {
			futureSurpluses = append(futureSurpluses, estSurplus)
		}
	}

	if len(futureSurpluses) < slotsLeft {
		return 0
	}

	sort.Slice(futureSurpluses, func(i, j int) bool { return futureSurpluses[i] > futureSurpluses[j] })

	// Account for active rivals also claiming top future outposts so we benchmark against a
	// realistically attainable future rank instead of assuming we win the #slotsLeft store.
	expectedRivalClaims := activeCompetitors / 2
	benchIdx := slotsLeft - 1 + expectedRivalClaims
	if benchIdx >= len(futureSurpluses) {
		benchIdx = len(futureSurpluses) - 1
	}
	benchmarkSurplus := futureSurpluses[benchIdx]

	excess := len(futureSurpluses) - slotsLeft + 1
	scale := float64(slotsLeft * 3)
	if scale < 3 {
		scale = 3
	}
	patience := math.Min(1.0, float64(excess)/scale) * b.cfg.Selectivity

	// Scale patience down when market demand (our slots + rival slots) exceeds remaining stores!
	totalMarketSlots := slotsLeft + rivalSlotsLeft
	if totalMarketSlots > 0 && len(futureSurpluses) < totalMarketSlots {
		supplyRatio := float64(len(futureSurpluses)) / float64(totalMarketSlots)
		patience *= supplyRatio * 0.55
	}
	// If we still own 0 stores in a crowded market, be substantially less willing to pass.
	if effectiveOwned == 0 && activeCompetitors > 0 && len(futureSurpluses) <= activeCompetitors*2 {
		patience *= 0.50
	}

	return int64(math.Floor(benchmarkSurplus * patience))
}

func (b *Bidder) effectivePriceRatioLocked(activeCompetitors, rivalSlotsLeft, unclosedCount int) float64 {
	prior := priorPriceRatio(activeCompetitors, rivalSlotsLeft, unclosedCount)
	// When no active competitors remain, future stores will clear near 0 regardless of past bids.
	if activeCompetitors <= 0 || rivalSlotsLeft <= 0 {
		return 0.0
	}
	if b.ratioSampleCount == 0 {
		return prior
	}
	const priorWeight = 1.0
	return (prior*priorWeight + b.ratioSampleSum) / (priorWeight + float64(b.ratioSampleCount))
}

func priorPriceRatio(activeCompetitors, rivalSlotsLeft, unclosedCount int) float64 {
	if activeCompetitors <= 0 || rivalSlotsLeft <= 0 {
		return 0.0
	}
	base := 0.10 + 0.04*float64(activeCompetitors)
	if base > 0.55 {
		base = 0.55
	}
	// Modulate by how tight rival slot demand is relative to remaining unclosed outposts.
	if unclosedCount > 0 {
		tightness := float64(rivalSlotsLeft) / float64(unclosedCount)
		if tightness < 0.30 {
			tightness = 0.30
		} else if tightness > 1.0 {
			tightness = 1.0
		}
		base *= tightness
	}
	return base
}

// chooseBidAmount sizes bids from the outpost's profitable maxBid and active competition:
// - Opening bid (effectiveHigh == 0): minBid if 0 active competitors remain; otherwise a
//   profit-proportional fraction of maxBid scaled by active competition (avoiding 1-coin starts).
// - Rebid (effectiveHigh > 0): geometric step of remaining headroom (at least MinRebidFraction*maxBid)
//   so bidding converges to maxBid in a few clean steps instead of spamming +1 requests.
func (b *Bidder) chooseBidAmount(effectiveHigh, minBid, maxBid int64, activeCompetitors, rivalSlotsLeft int) int64 {
	// Strict +1 incremental penny-pincher: open at minBid (or tiny probe) and counter by exactly +1.
	if b.cfg.BidStyle == BidStyleIncremental {
		if effectiveHigh <= 0 {
			if minBid <= maxBid {
				return minBid
			}
			return maxBid
		}
		next := effectiveHigh + 1
		if next < minBid {
			next = minBid
		}
		if next > maxBid {
			return maxBid
		}
		return next
	}

	// Proxy deterrence jump-bidder: leap straight to ProxyJumpFraction of maxBid on open when
	// rivals are active, and push 65% of remaining headroom on rebids to end wars quickly.
	if b.cfg.BidStyle == BidStyleProxy {
		if effectiveHigh <= 0 {
			if activeCompetitors <= 0 || rivalSlotsLeft <= 0 {
				if minBid <= maxBid {
					return minBid
				}
				return maxBid
			}
			jump := int64(math.Round(float64(maxBid) * b.cfg.ProxyJumpFraction))
			if jump < minBid {
				jump = minBid
			}
			if jump > maxBid {
				jump = maxBid
			}
			return jump
		}
		headroom := maxBid - effectiveHigh
		if headroom <= 1 {
			return effectiveHigh + 1
		}
		step := int64(math.Floor(float64(headroom) * 0.65))
		if step < 1 {
			step = 1
		}
		bid := effectiveHigh + step
		if bid > maxBid {
			bid = maxBid
		}
		return bid
	}

	// Last-second ambush striker: bid minBid if nobody contested the round, otherwise leap 35% of
	// remaining headroom in one sharp buzzer strike so competing +1/15% bidders cannot catch up.
	if b.cfg.BidStyle == BidStyleAmbush {
		if effectiveHigh <= 0 {
			if minBid <= maxBid {
				return minBid
			}
			return maxBid
		}
		headroom := maxBid - effectiveHigh
		if headroom <= 1 {
			return effectiveHigh + 1
		}
		step := int64(math.Floor(float64(headroom) * 0.35))
		if step < 1 {
			step = 1
		}
		bid := effectiveHigh + step
		if bid > maxBid {
			bid = maxBid
		}
		return bid
	}

	if effectiveHigh <= 0 {
		if activeCompetitors <= 0 || rivalSlotsLeft <= 0 {
			if minBid <= maxBid {
				return minBid
			}
			return maxBid
		}

		// Scale opening fraction with competitor count: 40% of configured fraction at 1 rival,
		// ramping up to 100% at >= 4 active rivals.
		compScale := float64(activeCompetitors) / 4.0
		if compScale < 0.40 {
			compScale = 0.40
		} else if compScale > 1.0 {
			compScale = 1.0
		}
		opening := int64(math.Round(float64(maxBid) * b.cfg.OpeningBidFraction * compScale))
		if opening < minBid {
			opening = minBid
		}
		if opening > maxBid {
			opening = maxBid
		}
		return opening
	}

	headroom := maxBid - effectiveHigh
	if headroom <= 1 {
		return effectiveHigh + 1
	}

	step := int64(math.Floor(float64(headroom) * b.cfg.RebidStepFraction))
	minStep := int64(math.Floor(float64(maxBid) * b.cfg.MinRebidFraction))
	if minStep < 1 {
		minStep = 1
	}
	if step < minStep {
		step = minStep
	}
	bid := effectiveHigh + step
	if bid > maxBid {
		bid = maxBid
	}
	if bid <= effectiveHigh {
		bid = effectiveHigh + 1
	}
	return bid
}

func (b *Bidder) executeBid(ctx context.Context, snap world.Snapshot, d Decision) {
	cooldown := time.Duration(snap.AuctionSettings.BidCooldownMs) * time.Millisecond
	if cooldown <= 0 {
		cooldown = defaultFallbackCool
	}

	slog.Info("placing auction bid",
		"roundId", d.RoundID,
		"store", d.StoreName,
		"rank", fmt.Sprintf("%d/%d", d.OutpostRank, d.TotalOutposts),
		"amount", d.BidAmount,
		"maxBid", d.Evaluation.RecommendedMaxBid,
		"estNetProfit", d.Evaluation.ExpectedNetProfit,
		"oppCost", d.OpportunityCost,
		"activeRivals", d.ActiveCompetitors,
		"rivalSlotsLeft", d.RivalSlotsLeft,
		"workingCap", d.Evaluation.RequiredWorkingCapital,
		"rankTime", telemetry.FormatDuration(d.RankDuration),
		"decisionTime", telemetry.FormatDuration(d.DecisionDuration),
	)

	sentAt := time.Now()
	err := b.placer.PlaceBid(ctx, d.RoundID, d.BidAmount)
	httpDur := time.Since(sentAt)
	b.cfg.Metrics.Record("bid_http", httpDur)

	// Every admitted bid attempt (even rejected) consumes the server cooldown.
	b.mu.Lock()
	b.nextBidAllowedAt = sentAt.Add(cooldown + b.cfg.CooldownBuffer)
	b.mu.Unlock()

	if err == nil {
		b.mu.Lock()
		b.optimisticLeads[d.RoundID] = d.BidAmount
		b.mu.Unlock()
		slog.Info("auction bid accepted",
			"roundId", d.RoundID,
			"store", d.StoreName,
			"amount", d.BidAmount,
			"httpTime", telemetry.FormatDuration(httpDur),
		)
		return
	}

	apiErr, ok := client.AsAPIError(err)
	if !ok {
		slog.Warn("auction bid transport error", "roundId", d.RoundID, "store", d.StoreName, "err", err)
		return
	}

	switch apiErr.Code {
	case client.ErrCodeBidRateLimited:
		wait := apiErr.RetryAfter
		if wait <= 0 {
			wait = cooldown
		}
		b.mu.Lock()
		b.nextBidAllowedAt = time.Now().Add(wait + b.cfg.CooldownBuffer)
		b.mu.Unlock()
		slog.Debug("auction bid rate-limited; backing off",
			"roundId", d.RoundID, "retryAfter", wait)

	case client.ErrCodeAlreadyLeading:
		b.mu.Lock()
		if cur, exists := snap.ActiveAuctions[d.RoundID]; exists {
			b.optimisticLeads[d.RoundID] = cur.CurrentHighBid
		} else {
			delete(b.optimisticLeads, d.RoundID)
		}
		b.mu.Unlock()
		slog.Debug("already leading round", "roundId", d.RoundID, "store", d.StoreName)

	case client.ErrCodeBidTooLow:
		if high, parsed := parseHighBidFromError(apiErr.Message); parsed {
			b.mu.Lock()
			if high > b.knownHighFloors[d.RoundID] {
				b.knownHighFloors[d.RoundID] = high
			}
			b.mu.Unlock()
			slog.Info("bid outpaced before SSE update; updated high floor for rebid",
				"roundId", d.RoundID, "store", d.StoreName, "serverHighBid", high)
		} else {
			slog.Info("bid too low; waiting for next auction snapshot", "roundId", d.RoundID, "err", apiErr.Message)
		}

	case client.ErrCodeRoundClosed, client.ErrCodeRoundExpired, client.ErrCodeNoOpenRound, client.ErrCodeWrongRound:
		b.mu.Lock()
		b.closedRounds[d.RoundID] = true
		delete(b.optimisticLeads, d.RoundID)
		b.mu.Unlock()
		slog.Debug("round no longer open", "roundId", d.RoundID, "code", apiErr.Code)

	case client.ErrCodeStoreLimitReached:
		b.mu.Lock()
		b.biddingDisabled = true
		b.mu.Unlock()
		slog.Info("store ownership limit reached; stopping further bids")

	case client.ErrCodeNotParticipant, client.ErrCodeInvalidAPIKey:
		b.mu.Lock()
		b.biddingDisabled = true
		b.mu.Unlock()
		slog.Warn("team cannot participate in auction; disabling bidder", "code", apiErr.Code, "err", apiErr.Message)

	case client.ErrCodeGameReset:
		b.Reset()
		slog.Warn("server reported GAME_RESET during bid; refreshing state")
		if b.cfg.OnGameReset != nil {
			b.cfg.OnGameReset(ctx)
		}

	default:
		slog.Warn("auction bid rejected",
			"roundId", d.RoundID,
			"store", d.StoreName,
			"amount", d.BidAmount,
			"status", apiErr.StatusCode,
			"code", apiErr.Code,
			"err", apiErr.Message,
		)
	}
}

func (b *Bidder) logObservingOnce(roundID int64, storeName string, rank, total, activeRivals, rivalSlots int, wait time.Duration) {
	b.mu.Lock()
	if b.observedLogged[roundID] {
		b.mu.Unlock()
		return
	}
	b.observedLogged[roundID] = true
	b.mu.Unlock()

	slog.Info("observing auction round before opening bid",
		"roundId", roundID,
		"store", storeName,
		"rank", fmt.Sprintf("%d/%d", rank, total),
		"activeRivals", activeRivals,
		"rivalSlotsLeft", rivalSlots,
		"wait", wait.Round(time.Millisecond),
	)
}

func (b *Bidder) logPassOnce(roundID, highBid int64, storeName string, rank, total int, oppCost int64, activeRivals, rivalSlots int, rankDur time.Duration, eval valuation.BidEvaluation) {
	b.mu.Lock()
	lastHigh, seen := b.lastLoggedRoundID[roundID]
	if seen && lastHigh == highBid {
		b.mu.Unlock()
		return
	}
	b.lastLoggedRoundID[roundID] = highBid
	b.mu.Unlock()

	slog.Info("passing on auction round",
		"roundId", roundID,
		"store", storeName,
		"rank", fmt.Sprintf("%d/%d", rank, total),
		"highBid", highBid,
		"maxBid", eval.RecommendedMaxBid,
		"estNetProfit", eval.ExpectedNetProfit,
		"oppCost", oppCost,
		"activeRivals", activeRivals,
		"rivalSlotsLeft", rivalSlots,
		"rankTime", telemetry.FormatDuration(rankDur),
		"reason", eval.Reason,
	)
}

func (b *Bidder) logDecisionOnce(d Decision, highBid int64) {
	b.mu.Lock()
	lastHigh, seen := b.lastLoggedRoundID[d.RoundID]
	if seen && lastHigh == highBid {
		b.mu.Unlock()
		return
	}
	b.lastLoggedRoundID[d.RoundID] = highBid
	b.mu.Unlock()

	slog.Info("dry-run: would place bid",
		"roundId", d.RoundID,
		"store", d.StoreName,
		"rank", fmt.Sprintf("%d/%d", d.OutpostRank, d.TotalOutposts),
		"amount", d.BidAmount,
		"maxBid", d.Evaluation.RecommendedMaxBid,
		"estNetProfit", d.Evaluation.ExpectedNetProfit,
		"oppCost", d.OpportunityCost,
		"activeRivals", d.ActiveCompetitors,
		"rivalSlotsLeft", d.RivalSlotsLeft,
		"reason", d.Reason,
	)
}

func parseHighBidFromError(msg string) (int64, bool) {
	matches := bidTooLowPattern.FindStringSubmatch(msg)
	if len(matches) < 2 {
		return 0, false
	}
	v, err := strconv.ParseInt(matches[1], 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}
