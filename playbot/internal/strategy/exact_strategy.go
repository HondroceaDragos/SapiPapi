package strategy

import (
	"context"
	"log/slog"
	"math"
	"sort"
	"time"

	"github.com/hackathon/playbot/internal/client"
	"github.com/hackathon/playbot/internal/game"
)

// ExactStrategy is the first-principles analytical + online-adaptive bot engine
// for The Spice Rush (strictly SEQUENTIAL auctioning):
// - A1: Cannibalization-aware option-value sequential auction bidding + Anti-DNQ
// - A2: Discrete exact integer lookahead pricer J_t(p) + shadow rating value V_{r,i}(t)
// - A3 + M1: Pipeline base-stock + d=L+1 endgame + (t_end-1) refund arbitrage + min-cost allocator
// - O1 + O2: Algebraic zone-price inversion from newRating + rival stockout/budget tracker
// - ML2: Online per-supplier clearing-price bandit
type ExactStrategy struct {
	gp     GameParams
	params ExactParams
	priors OpponentPriors
	client ActionClient
	state  *game.State
	opp    *OpponentTracker

	lastGameTick         int64
	lastPhase            string
	learnedMaxDur        int
	inferredPlayingTicks int64
	contractLimitHit     bool

	seenRoundOpen map[int64]bool
	lastBidSentAt time.Time
	lastPrice     map[int64]int64
	predDemanded  map[int64]int
	predSold      map[int64]int
	mpcOrderQty   map[int64]int
	mpcOrderValid map[int64]bool
}

// NewExact creates a new ExactStrategy.
func NewExact(gp GameParams, params ExactParams, priors OpponentPriors, c ActionClient, s *game.State) *ExactStrategy {
	if gp.PlayingTicks <= 0 {
		gp = DefaultExprConfig().Game
	}
	return &ExactStrategy{
		gp:            gp,
		params:        params,
		priors:        priors,
		client:        c,
		state:         s,
		opp:           NewOpponentTracker(),
		seenRoundOpen: make(map[int64]bool),
		lastPrice:     make(map[int64]int64),
		predDemanded:  make(map[int64]int),
		predSold:      make(map[int64]int),
		mpcOrderQty:   make(map[int64]int),
		mpcOrderValid: make(map[int64]bool),
	}
}

// OnTick executes one decision cycle for the current game phase with panic recovery.
func (s *ExactStrategy) OnTick(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("panic recovered in ExactStrategy.OnTick", "panic", r)
		}
	}()

	snap := s.state.Snapshot()
	if snap.Phase == "" {
		return
	}

	// Detect game reset / new game transition.
	if (s.lastPhase == "FINISHED" || s.lastPhase == "PLAYING") && (snap.Phase == "LOBBY" || snap.Phase == "AUCTION") {
		s.resetTracking()
	}
	if snap.Tick < s.lastGameTick {
		s.resetTracking()
	}
	s.lastPhase = snap.Phase

	switch snap.Phase {
	case "LOBBY":
		s.ensureStoreDetails(ctx, snap)
	case "AUCTION":
		s.ensureStoreDetails(ctx, snap)
		s.handleSequentialAuction(ctx, snap)
		s.ensureInitialAuctionPrices(ctx, snap)
	case "PLAYING":
		if snap.Tick <= s.lastGameTick {
			return
		}
		s.onPlayingTick(ctx, snap)
		s.lastGameTick = snap.Tick
	case "FINISHED":
		if s.lastGameTick >= 0 {
			s.logFinalPosition(snap)
			s.lastGameTick = -1
		}
	}
}

func (s *ExactStrategy) resetTracking() {
	s.lastGameTick = 0
	s.learnedMaxDur = 0
	s.inferredPlayingTicks = 0
	s.contractLimitHit = false
	s.seenRoundOpen = make(map[int64]bool)
	s.lastPrice = make(map[int64]int64)
	s.predDemanded = make(map[int64]int)
	s.predSold = make(map[int64]int)
	s.mpcOrderQty = make(map[int64]int)
	s.mpcOrderValid = make(map[int64]bool)
	s.opp.Reset()
}

func (s *ExactStrategy) onPlayingTick(ctx context.Context, snap game.Snapshot) {
	// Refresh suppliers once per tick so UsedCapacity is current for contracting.
	if sups, err := s.client.GetSuppliers(ctx); err == nil && len(sups) > 0 {
		s.state.ApplySuppliers(sups)
		snap.Suppliers = sups
	}

	// 1. Update opponent trackers (O1 algebraic zone-price inversion, O2 rival stockouts, ML2 clearing prices).
	s.opp.UpdateRivalStockouts(snap)
	s.opp.InvertZonePricesFromRating(snap, s.lastPrice, s.predDemanded, s.predSold, s.gp)
	s.opp.UpdateSupplierClearingPrices(snap, s.params, s.priors)

	// Record actual vs predicted sales error for A4 Newsvendor safety buffer.
	for _, ms := range snap.MyStores {
		if prev, ok := snap.PrevMyStores[ms.StoreId]; ok {
			delivered := s.activeDeliveryAt(snap.Contracts, ms.StoreId, snap.Tick)
			avail := prev.UsedShelfSpace + delivered
			if ms.ShelfCapacity > 0 && avail > ms.ShelfCapacity {
				avail = ms.ShelfCapacity
			}
			actualSold := max(0, avail-ms.UsedShelfSpace)
			if pred, ok := s.predSold[ms.StoreId]; ok && pred > 0 {
				s.opp.RecordDemandError(ms.StoreId, float64(pred), float64(actualSold))
			}
		}
	}

	// 2. A2: Exact integer lookahead pricing for tick t+1.
	s.handlePricing(ctx, snap)

	// 3. A3 + M1 + ML2: Arbitrage cancellations & multi-store min-cost contracting.
	s.handleContracts(ctx, snap)
}

func (s *ExactStrategy) ensureStoreDetails(ctx context.Context, snap game.Snapshot) {
	for id, ws := range snap.WorldStores {
		if ws.ShelfCapacity > 0 {
			continue
		}
		detail, err := s.client.GetStore(ctx, id)
		if err != nil {
			return
		}
		s.state.ApplyStoreDetail(detail)
	}
}

func (s *ExactStrategy) gameParams() GameParams {
	gp := s.gp
	if s.inferredPlayingTicks > 0 && s.inferredPlayingTicks < gp.PlayingTicks {
		gp.PlayingTicks = s.inferredPlayingTicks
	}
	return gp
}

// effectivePlayingTicks returns the planning horizon T for the current tick.
// If the game continues PLAYING past our configured/inferred PlayingTicks (e.g., tournament
// playingTicks=1800 with default 500), it seamlessly extends the horizon so the bot never freezes.
func (s *ExactStrategy) effectivePlayingTicks(currentTick int64) int64 {
	gp := s.gameParams()
	T := gp.PlayingTicks
	if T <= 0 {
		T = 500
	}
	if currentTick >= T {
		dMax := int64(s.effectiveMaxDuration(gp))
		ext := max(int64(20), dMax*2)
		return currentTick + ext
	}
	return T
}

func (s *ExactStrategy) effectiveMaxDuration(gp GameParams) int {
	if s.learnedMaxDur > 0 {
		return s.learnedMaxDur
	}
	frac := gp.MaxContractDurationFraction
	if frac <= 0 || frac > 1 {
		frac = 0.1
	}
	d := int(math.Floor(float64(gp.PlayingTicks) * frac))
	if d < 1 {
		d = 1
	}
	if int64(d) > gp.PlayingTicks {
		d = int(gp.PlayingTicks)
	}
	return d
}

func (s *ExactStrategy) primarySKU(suppliers []client.Supplier) skuKey {
	if len(suppliers) == 0 {
		return skuKey{Category: "SPICE", Tier: "STANDARD"}
	}
	// Deterministic: sort by category, tier, pick first.
	keys := make([]skuKey, 0, len(suppliers))
	for _, sup := range suppliers {
		keys = append(keys, skuKey{Category: sup.ProductCategory, Tier: sup.QualityTier})
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Category != keys[j].Category {
			return keys[i].Category < keys[j].Category
		}
		return keys[i].Tier < keys[j].Tier
	})
	return keys[0]
}

func (s *ExactStrategy) logFinalPosition(snap game.Snapshot) {
	var myScore, myBalance, myRev int64
	rank := 0
	for i, e := range snap.Leaderboard {
		if e.TeamName == snap.TeamName {
			rank = i + 1
			myScore = e.Score
			myBalance = e.Balance
			myRev = e.TotalRevenue
			break
		}
	}
	slog.Info("exact strategy finished",
		"team", snap.TeamName,
		"rank", rank,
		"totalTeams", len(snap.Leaderboard),
		"netWorth", myScore,
		"balance", myBalance,
		"revenue", myRev,
		"stores", snap.WonStores,
	)
}
