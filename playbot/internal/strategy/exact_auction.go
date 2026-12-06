package strategy

import (
	"context"
	"log/slog"
	"math"
	"sort"
	"time"

	"github.com/hackathon/playbot/internal/game"
)

// handleSequentialAuction implements A1:
// - Strictly SEQUENTIAL auctioning (single active round at a time; no parallel batching).
// - Cannibalization-aware incremental store valuation V_gross(i | O_ours) using M_owned = min(N_stores, N_teams*K_max).
// - Backward-induction option value \Delta F(k, r) over remaining unclosed stores.
// - Working-capital reserve W_req(O_ours U {i}).
// - Mandatory Anti-DNQ survival override when wonStores == 0 and remainingRounds <= AntiDNQWindow.
// - Clock-synced final snipe window (never early-telegraphs on currentHighBid == 0).
func (s *ExactStrategy) handleSequentialAuction(ctx context.Context, snap game.Snapshot) {
	a := snap.ActiveAuction()
	if a == nil || a.Status == "CLOSED" {
		return
	}

	s.opp.UpdateAuctions(snap)

	roundDurSec := 10
	maxStores := 2
	minBid := int64(1)
	maxBid := int64(1_000_000_000)
	if snap.AuctionSettings != nil {
		if snap.AuctionSettings.RoundDurationSeconds > 0 {
			roundDurSec = snap.AuctionSettings.RoundDurationSeconds
		}
		if snap.AuctionSettings.MaxStoresPerTeam > 0 {
			maxStores = snap.AuctionSettings.MaxStoresPerTeam
		}
		if snap.AuctionSettings.MinBid > 0 {
			minBid = snap.AuctionSettings.MinBid
		}
		if snap.AuctionSettings.MaxBid > 0 {
			maxBid = snap.AuctionSettings.MaxBid
		}
	}

	// Refine server clock offset on first sight of each sequential round.
	if !s.seenRoundOpen[a.RoundId] {
		s.seenRoundOpen[a.RoundId] = true
		s.client.ObserveRoundOpen(a.EndsAtEpochMs, roundDurSec)
	}

	// Check remaining time using synced server clock + WAN-calibrated RTT/jitter.
	serverNow := s.client.ServerNowMs()
	msLeft := a.EndsAtEpochMs - serverNow
	rtt := s.client.RTTMs()
	oneWay := rtt / 2
	jitter := s.client.RTTJitterMs()
	cooldown := s.client.BidCooldownMs()
	if cooldown <= 0 {
		cooldown = 500
	}

	// Track pre-snipe vs late-window high bids on every open round (even outside the snipe window)
	// so our online anti-snipe predictor learns real rival sniping behavior during the auction.
	s.opp.ObserveOpenAuction(a, msLeft)

	// Already at store cap or already leading this sequential round.
	slotsLeft := maxStores - snap.WonStores
	if slotsLeft <= 0 {
		return
	}
	if a.CurrentLeader == snap.TeamName {
		return
	}
	if !s.client.CanBidNow() {
		return
	}

	// Only skip if the round has already expired on our synced clock.
	// When msLeft is small (between 1ms and oneWay+jitter), sending a trailing bid is a
	// free hail mary: if it arrives before server close we win; if ROUND_EXPIRED we lose nothing.
	if msLeft <= 0 {
		return
	}

	// Two-step snipe timing:
	// - snipeMargin covers one-way WAN transit + jitter + small server margin.
	// - Shot 1 enters at cooldown + snipeMargin + 120ms so cooldown resets in time for a
	//   decisive lastShot right before snipeMargin.
	snipeMargin := oneWay + jitter + 60
	if snipeMargin < 70 {
		snipeMargin = 70
	}
	snipeWindow := cooldown + snipeMargin + 120 + s.priors.SnipeWindowOffsetMs
	if snipeWindow < 400 {
		snipeWindow = 400
	}
	if msLeft > snipeWindow {
		return
	}

	// Identify candidate store ID.
	candID, ok := snap.StoresByName[a.StoreName]
	if !ok {
		return
	}

	// Count remaining unclosed stores (including current open round).
	remainingUnclosed := s.countRemainingUnclosedStores(snap)
	if remainingUnclosed < 1 {
		remainingUnclosed = 1
	}

	// Compute marginal gross value V_gross(candID | O_ours), empirical clearing ratio,
	// and continuation option value \Delta F(k, r) over remaining unclosed stores.
	ownedIDs := s.ownedStoreIDs(snap)
	vGross, estQtyCand := s.marginalStoreGrossValue(snap, ownedIDs, candID, a.ShelfCapacity)

	// Shade + O2 rival aggression / remaining cash + Anti-DNQ survival override.
	// Also activate Musical-Chairs Anti-DNQ immediately if total stores <= total teams!
	cashStats := s.opp.RivalCashStats(snap, s.priors, a.CurrentLeader)
	shade := clampFloat64(s.params.BaseAuctionShade+s.priors.AuctionShadeAdjust, 0.35, 0.92)
	if len(s.priors.RivalAggression) > 0 && cashStats.ActiveSolventRivals > 0 {
		aggDelta := clampFloat64(0.06*(cashStats.AvgActiveAggression-1.0), -0.06, 0.06)
		shade = clampFloat64(shade+aggDelta, 0.35, 0.92)
	}
	teams := snap.CompetitorCount()
	musicalChairs := teams > 0 && len(snap.WorldStores) <= teams
	antiDNQ := snap.WonStores == 0 && (remainingUnclosed <= s.params.AntiDNQWindow || musicalChairs)

	// Estimate empirical clearing ratio (winningBid / vGross) from closed rounds so far.
	remTeamSlots := s.opp.ActiveRivalSlotsRemaining(snap)
	isSurplus := remainingUnclosed > remTeamSlots
	clearRatio := s.empiricalClearRatio(snap, ownedIDs, teams, maxStores)
	// On a tight (non-surplus) map while we still have 0 stores, don't inflate deltaF
	// above competitive baseline so we secure store #1 reliably against whale snipers.
	effClearRatio := clearRatio
	if !isSurplus && snap.WonStores == 0 && effClearRatio < 0.70 {
		effClearRatio = 0.70
	}
	deltaF, candRank, totalRanked, skewRatio := s.continuationOptionValue(snap, ownedIDs, candID, vGross, slotsLeft, remainingUnclosed, effClearRatio)

	// Top-tier selectivity gate: when plenty of rounds remain and we are not in Anti-DNQ,
	// skip weak stores so we don't burn store slots on bottom-tier stores just because
	// CurrentHighBid == 0 (e.g. quiet/non-bidding rivals or surplus maps).
	// Guardrail: on tight (non-surplus) maps, only apply selectivity once we own >= 1 store
	// so we never risk DNQ while waiting for store #1, and relax it when <= slotsLeft+4 rounds remain
	// so we reliably close out store #2!
	selectivityWindow := slotsLeft + s.params.AntiDNQWindow
	if snap.WonStores >= 1 && selectivityWindow < slotsLeft+4 {
		selectivityWindow = slotsLeft + 4
	}
	if !antiDNQ && remainingUnclosed > selectivityWindow && totalRanked > slotsLeft && (isSurplus || snap.WonStores >= 1) {
		var maxAllowedRank int
		if clearRatio < 0.05 && isSurplus {
			// Virtually nobody is bidding on a surplus map: wait for the top (slotsLeft + 1) stores!
			maxAllowedRank = slotsLeft
		} else if isSurplus {
			// Surplus map: target top 35% of remaining unclosed stores.
			maxAllowedRank = max(slotsLeft, int(math.Ceil(0.35*float64(totalRanked)))-1)
		} else {
			// Tight competitive map (store #2+): target top 60% so we don't pass on an affordable
			// solid 2nd store and end up stuck with only 1 store.
			maxAllowedRank = max(slotsLeft, int(math.Ceil(0.60*float64(totalRanked)))-1)
		}
		if candRank > maxAllowedRank {
			slog.Debug("exact auction skipping weak store (selectivity gate)",
				"store", a.StoreName, "rank", candRank+1, "of", totalRanked,
				"maxAllowedRank", maxAllowedRank+1, "clearRatio", clearRatio, "isSurplus", isSurplus)
			return
		}
	}

	// Anti-snipe threat model: predicts whether lurking snipers will strike this outpost
	// in the final milliseconds (when ALREADY_LEADING + cooldown prevent us from reacting).
	antiSnipeAgg := s.params.AntiSnipeAggression
	if antiSnipeAgg == 0 {
		antiSnipeAgg = 1.0
	}
	snipeStats := s.opp.SnipeStats(snap, cashStats, isSurplus)
	snipeThreat := s.computeSnipeThreat(snap, candRank, totalRanked, cashStats, snipeStats, clearRatio, isSurplus, antiDNQ)

	// Crown-jewel anti-snipe shade boost: on contested Top-2 outposts with active snipers,
	// allow slightly higher disciplined valuation so we can genuinely outbid snipers while
	// remaining strictly profitable and preserving working capital.
	if antiSnipeAgg > 0 && !antiDNQ && snipeThreat > 0.25 {
		switch candRank {
		case 0:
			shade = clampFloat64(shade+0.08*snipeThreat*antiSnipeAgg, 0.35, 0.85)
		case 1:
			shade = clampFloat64(shade+0.05*snipeThreat*antiSnipeAgg, 0.35, 0.85)
		}
	}

	// Working-capital reserve for our existing stores + this candidate store.
	workCap := s.requiredWorkingCapital(snap, ownedIDs, candID, estQtyCand, antiDNQ)
	maxAfford := snap.Balance - workCap
	if maxAfford < 0 {
		maxAfford = 0
	}

	// Skew-aware multi-slot budget reservation: when buying Store #1 of 2+ with plenty of rounds
	// left, reserve budget for Store #2 so we don't blow 75-80% on an average outpost, while
	// unlocking up to 78% for true skewed #1 crown jewels (vGross >= 1.45x the #3 alternative).
	if !antiDNQ && !musicalChairs && slotsLeft >= 2 && remainingUnclosed >= slotsLeft+2 {
		scale := 3.0 / math.Max(1.0, s.params.WorkingCapTicks)
		estFullWorkCap := int64(math.Ceil(float64(workCap) * scale * float64(maxStores) / math.Max(1.0, float64(len(ownedIDs)+1))))
		maxCapFrac := int64(math.Floor(0.25 * float64(snap.Balance)))
		if estFullWorkCap > maxCapFrac {
			estFullWorkCap = maxCapFrac
		}
		totalAucBudget := snap.Balance - estFullWorkCap
		if totalAucBudget > minBid {
			slotShare := 0.52
			if candRank == 0 {
				if skewRatio >= 1.45 {
					slotShare = 0.78
				} else {
					slotShare = 0.66
				}
			} else if candRank == 1 {
				slotShare = 0.60
			}
			if slotsLeft > 2 {
				slotShare = clampFloat64(slotShare*2.0/float64(slotsLeft), 0.25, 0.70)
			}
			slotCap := max(minBid, int64(math.Floor(float64(totalAucBudget)*slotShare)))
			if maxAfford > slotCap {
				maxAfford = slotCap
			}
		}
	}

	// 2nd-store completion urgency: when we own >= 1 store and only a few unclosed stores remain,
	// stop waiting for option value and bid decisively to fill our remaining store slot(s).
	fillSlotUrgent := !antiDNQ && snap.WonStores >= 1 && slotsLeft >= 1 && remainingUnclosed <= slotsLeft+3 && vGross > float64(minBid)*2.0
	if antiDNQ {
		shade = 0.95
		deltaF = 0 // Do not wait when facing DNQ!
	} else if fillSlotUrgent {
		if shade < 0.85 {
			shade = 0.85
		}
		deltaF *= 0.25
	}

	// Never buy a tiny/negative-margin 2nd+ store if its working capital starves store 1.
	if snap.WonStores >= 1 && vGross <= float64(minBid)*1.2 {
		return
	}

	rawVal := shade*vGross - s.params.OptionValueWeight*deltaF
	if antiDNQ && rawVal < float64(minBid) && maxAfford >= minBid {
		rawVal = float64(minBid)
	}
	resVal := clampInt64Range(int64(math.Floor(rawVal)), 0, min(maxBid, maxAfford))
	// O2 remaining rival cash ceiling: never bid higher than the richest active rival can pay + 1.
	if cashStats.KnownAllRivals {
		var rivalCap int64
		if cashStats.MaxActiveRivalCash < minBid {
			rivalCap = max(minBid, a.CurrentHighBid+1)
		} else {
			rivalCap = max(minBid, cashStats.MaxActiveRivalCash+1)
		}
		if resVal > rivalCap {
			resVal = rivalCap
		}
	}
	if resVal < minBid || a.CurrentHighBid >= resVal {
		return
	}

	// Predictive Anti-Snipe bid sizing:
	// Because the server rejects self-outbidding (ALREADY_LEADING) and enforces bidCooldownMs,
	// we cannot wait for a last-millisecond sniper to bid first. Instead, we predict the incoming
	// sniper's strike from rank tier, online-learned contested clearing ratios, rival cash/aggression,
	// and time left, then place our bid strictly ABOVE the predicted snipe (capped at resVal).
	lastShot := msLeft <= cooldown+snipeMargin
	leaderAgg := cashStats.AvgActiveAggression
	if a.CurrentLeader != "" && a.CurrentLeader != snap.TeamName {
		if la, ok := s.priors.RivalAggression[a.CurrentLeader]; ok && la > 0 {
			leaderAgg = la
		}
	}
	var startBal int64
	if snap.AuctionSettings != nil {
		startBal = snap.AuctionSettings.StartingBalance
	}
	bid, predictedSnipe := s.predictAntiSnipeBid(
		a.CurrentHighBid, minBid, resVal, startBal, maxAfford, slotsLeft, candRank, vGross,
		cashStats, snipeStats, snipeThreat, antiSnipeAgg,
		leaderAgg, antiDNQ, lastShot,
	)
	if bid <= a.CurrentHighBid {
		return
	}

	if err := s.client.PlaceBid(ctx, a.RoundId, bid); err != nil {
		slog.Debug("exact auction bid rejected", "roundId", a.RoundId, "store", a.StoreName, "bid", bid, "err", err)
		return
	}
	s.lastBidSentAt = time.Now()
	slog.Info("exact auction bid placed",
		"roundId", a.RoundId,
		"store", a.StoreName,
		"bid", bid,
		"predSnipe", predictedSnipe,
		"snipeThreat", math.Round(snipeThreat*100)/100,
		"rank", candRank+1,
		"resVal", resVal,
		"vGross", int64(vGross),
		"deltaF", int64(deltaF),
		"msLeft", msLeft,
		"antiDNQ", antiDNQ,
	)
}

// computeSnipeThreat estimates the probability [0, 1] that a rival sniper will strike this
// outpost in the closing milliseconds based on store rank, remaining solvent rivals, and
// online-learned snipe frequency.
func (s *ExactStrategy) computeSnipeThreat(
	snap game.Snapshot,
	candRank, totalRanked int,
	cashStats RivalCashStats,
	snipeStats SnipeStats,
	clearRatio float64,
	isSurplus, antiDNQ bool,
) float64 {
	if cashStats.KnownAllRivals && cashStats.ActiveSolventRivals == 0 {
		return 0.0
	}
	// If multiple rounds on a surplus map have already closed near 0, nobody is sniping.
	if isSurplus && !antiDNQ && len(snap.ClosedAuctions) >= 2 && clearRatio < 0.05 && snipeStats.SnipeProbability < 0.35 {
		return 0.0
	}

	var rankRisk float64
	switch {
	case candRank == 0:
		rankRisk = 1.00 // #1 best remaining outpost: prime sniper target
	case candRank == 1:
		rankRisk = 0.90 // #2 outpost: targeted by Top-2 snipers
	case candRank == 2:
		rankRisk = 0.72
	case candRank == 3:
		rankRisk = 0.55
	case totalRanked > 0 && candRank < max(4, totalRanked/4):
		rankRisk = 0.35
	default:
		rankRisk = 0.10
	}

	threat := clampFloat64(rankRisk*snipeStats.SnipeProbability, 0.0, 1.0)
	if antiDNQ && threat < 0.85 {
		threat = 0.85
	}
	return threat
}

// predictAntiSnipeBid predicts what a last-millisecond sniper will bid on this outpost and
// returns a pre-emptive bid strictly above that predicted snipe (bounded by resVal).
func (s *ExactStrategy) predictAntiSnipeBid(
	currentHigh, minBid, resVal, startBal, maxAfford int64,
	slotsLeft, candRank int,
	vGross float64,
	cashStats RivalCashStats,
	snipeStats SnipeStats,
	snipeThreat, antiSnipeAgg, leaderAgg float64,
	antiDNQ, lastShot bool,
) (bid int64, predictedSnipe int64) {
	// Effective pre-emptive cap: resVal is already bounded by our skew-aware multi-slot cap
	// when slotsLeft >= 2 (via maxAfford). Avoid double-discounting skewed crown jewels.
	antiSnipeCap := resVal

	// Baseline clearing anchor: minimum of our antiSnipeCap, valuation-based clearing price,
	// budget-constrained rival clearing price (crucial on long-horizon maps where vGross >> StartingBalance),
	// and the richest solvent rival's remaining cash.
	snipeAnchor := math.Min(float64(antiSnipeCap), vGross*snipeStats.ExpectedTopClearRatio)
	if startBal > 0 {
		balAnchor := float64(startBal) * snipeStats.ExpectedBalFrac
		if candRank == 0 {
			balAnchor *= 1.15
		} else if candRank == 1 {
			balAnchor *= 1.06
		}
		if balAnchor < snipeAnchor {
			snipeAnchor = balAnchor
		}
	}
	if cashStats.KnownAllRivals && cashStats.MaxActiveRivalCash > 0 && float64(cashStats.MaxActiveRivalCash) < snipeAnchor {
		snipeAnchor = float64(cashStats.MaxActiveRivalCash)
	}
	if snipeAnchor < float64(minBid) {
		snipeAnchor = float64(minBid)
	}

	// Rival density scales pre-emptive shields: 0 rivals -> minBid; 1-2 rivals -> modest shield;
	// 6+ solvent rivals (e.g. 20-player match) -> full predictive anti-snipe wall.
	rivalDensity := 0.75
	if cashStats.KnownAllRivals {
		if cashStats.ActiveSolventRivals <= 0 {
			rivalDensity = 0.0
		} else {
			rivalDensity = clampFloat64(float64(cashStats.ActiveSolventRivals)/6.0, 0.25, 1.0)
		}
	}

	aggScale := 1.0
	if leaderAgg > 1.05 {
		aggScale = clampFloat64(1.0+0.25*(leaderAgg-1.0), 1.0, 1.35)
	} else if leaderAgg > 0 && leaderAgg < 0.85 {
		aggScale = clampFloat64(0.80+0.25*leaderAgg, 0.70, 1.0)
	}

	// Case 1: Silent round (CurrentHighBid < minBid) — classic sniper ambush trap!
	// Only unleash the pre-emptive anti-snipe wall on lastShot (when snipers cannot climb multiple
	// steps on top of us, and we cannot react if they strike after us). Before lastShot, open at
	// minBid so we never telegraph early to bid-climbing whales.
	if currentHigh < minBid {
		if !lastShot || antiSnipeAgg <= 0 || snipeThreat <= 0.15 || rivalDensity <= 0 {
			return minBid, 0
		}
		predFloat := snipeAnchor * (0.35 + 0.55*snipeThreat) * rivalDensity * aggScale * antiSnipeAgg
		if antiDNQ && lastShot {
			// Under Musical-Chairs / Anti-DNQ on our final shot, ensure we beat desperate rivals
			// (up to 75% of resVal, still strictly bounded by rivalCap inside resVal).
			dnqFloor := float64(resVal) * 0.75 * rivalDensity
			if dnqFloor > predFloat {
				predFloat = dnqFloor
			}
		}
		capSilent := antiSnipeCap
		if antiDNQ {
			capSilent = resVal
		}
		predictedSnipe = clampInt64Range(int64(math.Floor(predFloat)), minBid, capSilent)
		// Add a small anti-snipe clearance margin above the predicted strike so we win ties/slight overshoots.
		pad := max(int64(1), int64(math.Ceil(float64(predictedSnipe)*0.04)))
		if pad < 50 && capSilent-predictedSnipe >= 50 {
			pad = 50
		}
		bid = clampInt64Range(predictedSnipe+pad, minBid, capSilent)
		return bid, predictedSnipe
	}

	// Case 2: Contested round (CurrentHighBid >= minBid).
	gap := resVal - currentHigh
	if gap <= 0 {
		return currentHigh, currentHigh
	}

	// Baseline CEM-tuned progressive step (never undercut this floor!).
	frac := s.params.SnipeStepFrac * aggScale
	if lastShot {
		if antiDNQ {
			frac = 1.0
		} else if frac < 0.65 {
			frac = 0.65
		}
	} else if antiDNQ && frac < 0.45 {
		frac = 0.45
	}
	frac = clampFloat64(frac, 0.10, 1.0)
	stepBid := clampInt64Range(currentHigh+max(int64(1), int64(math.Floor(float64(gap)*frac))), minBid, resVal)

	if !lastShot || antiSnipeAgg <= 0 || snipeThreat <= 0.10 {
		return stepBid, currentHigh
	}

	// Predict the incoming buzzer snipe using our dual (valuation + budget) clearing anchor,
	// capped by antiSnipeCap when >=2 store slots remain so we don't starve Store #2.
	snipeCeiling := snipeAnchor * (1.0 + 0.10*snipeThreat) * aggScale
	if snipeCeiling > float64(antiSnipeCap) {
		snipeCeiling = float64(antiSnipeCap)
	}
	if antiDNQ || slotsLeft <= 1 {
		if snipeCeiling < float64(resVal) && float64(currentHigh) >= snipeCeiling {
			snipeCeiling = float64(resVal)
		}
	}

	densityFactor := 1.0
	if !lastShot {
		densityFactor = 0.55 + 0.45*rivalDensity
	}
	marketPred := snipeAnchor * (0.55 + 0.35*snipeThreat) * densityFactor * aggScale * antiSnipeAgg
	if marketPred > snipeCeiling {
		marketPred = snipeCeiling
	}

	// Model B: Buzzer sniper jumping over currentHigh on our final shot (top-2 stores get strongest shield).
	var gapPred float64
	if lastShot {
		jumpFrac := math.Max(snipeStats.ObservedJumpFrac, 0.65+0.25*snipeThreat) * aggScale * antiSnipeAgg
		if antiDNQ {
			jumpFrac = 1.0
		}
		jumpFrac = clampFloat64(jumpFrac, frac, 1.0)
		// On top-2 crown jewels with high snipe threat, defend up to antiSnipeCap (or resVal on final slot/antiDNQ).
		topCap := antiSnipeCap
		if antiDNQ || slotsLeft <= 1 {
			topCap = resVal
		}
		if candRank <= 1 && currentHigh < topCap {
			gapPred = float64(currentHigh) + float64(topCap-currentHigh)*jumpFrac
		} else {
			gapToCeiling := math.Max(0, snipeCeiling-float64(currentHigh))
			gapPred = float64(currentHigh) + gapToCeiling*jumpFrac
		}
	} else {
		jumpFrac := clampFloat64((0.14+0.22*snipeThreat*rivalDensity)*aggScale*antiSnipeAgg, 0.10, 0.60)
		gapToCeiling := math.Max(0, snipeCeiling-float64(currentHigh))
		gapPred = float64(currentHigh) + gapToCeiling*jumpFrac
	}

	predFloat := math.Max(marketPred, gapPred)
	maxCap := antiSnipeCap
	if currentHigh >= maxCap || antiDNQ || slotsLeft <= 1 {
		maxCap = resVal
	}
	predictedSnipe = clampInt64Range(int64(math.Floor(predFloat)), currentHigh+1, maxCap)

	// Add clearance margin (+3% or at least +1) strictly above predicted sniper bid.
	pad := max(int64(1), int64(math.Ceil(float64(predictedSnipe)*0.03)))
	antiSnipeBid := clampInt64Range(predictedSnipe+pad, currentHigh+1, maxCap)

	bid = max(stepBid, antiSnipeBid)
	return clampInt64Range(bid, max(minBid, currentHigh+1), resVal), predictedSnipe
}

func (s *ExactStrategy) ownedStoreIDs(snap game.Snapshot) []int64 {
	seen := make(map[int64]bool)
	for _, ms := range snap.MyStores {
		seen[ms.StoreId] = true
	}
	for id, ws := range snap.WorldStores {
		if ws.Owner == snap.TeamName {
			seen[id] = true
		}
	}
	out := make([]int64, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func (s *ExactStrategy) countRemainingUnclosedStores(snap game.Snapshot) int {
	closedNames := make(map[string]bool, len(snap.ClosedAuctions))
	for _, ca := range snap.ClosedAuctions {
		if ca != nil {
			closedNames[ca.StoreName] = true
		}
	}
	rem := 0
	for _, ws := range snap.WorldStores {
		if ws.Owner == "" && !closedNames[ws.Name] {
			rem++
		}
	}
	return rem
}

// portfolioProfitPerTick computes steady-state per-tick operating profit \Pi(A)
// for owning store set A, properly accounting for:
// - expected owned store count \hat{n}_z in each zone (updated dynamically as sequential rounds close)
// - self-cannibalization when A contains multiple stores in the same zone
// - shelf capacity caps per store
// - effective unit cost including Theorem 1 activation lag
func (s *ExactStrategy) portfolioProfitPerTick(snap game.Snapshot, storeIDs []int64, overrideID int64, overrideShelf int) (totalProfit float64, perStoreQty map[int64]float64) {
	perStoreQty = make(map[int64]float64, len(storeIDs))
	if len(storeIDs) == 0 {
		return 0, perStoreQty
	}

	gp := s.gameParams()
	avgCost := avgSupplierPrice(snap.Suppliers)
	minCost := float64(minSupplierPrice(snap.Suppliers))
	pRes := gp.DemandElasticityK * avgCost
	// Expected effective unit cost: slightly above minCost + activation lag tax.
	dMax := s.effectiveMaxDuration(gp)
	cEff := (0.6*minCost + 0.4*avgCost) * float64(dMax) / math.Max(1.0, float64(dMax-1))
	pStar := (pRes + cEff) / 2.0
	if pStar <= cEff {
		pStar = cEff + 1.0
	}
	if pStar >= pRes {
		return 0, perStoreQty
	}

	// Dynamic p_own for remaining unclosed stores.
	remSlots := s.opp.ActiveRivalSlotsRemaining(snap)
	remUnclosed := s.countRemainingUnclosedStores(snap)
	pOwn := 1.0
	if remUnclosed > 0 {
		pOwn = math.Min(1.0, float64(remSlots)/float64(remUnclosed))
	}

	closedNames := make(map[string]bool, len(snap.ClosedAuctions))
	for _, ca := range snap.ClosedAuctions {
		if ca != nil {
			closedNames[ca.StoreName] = true
		}
	}

	inA := make(map[int64]bool, len(storeIDs))
	for _, id := range storeIDs {
		inA[id] = true
	}

	// Precompute expected competitor count \hat{n}_z per zone.
	zoneExpectedOwned := make(map[int64]float64, len(snap.Zones))
	zoneOurCount := make(map[int64]int, len(snap.Zones))
	for zid, z := range snap.Zones {
		var nHat float64
		var ours int
		for _, st := range z.Stores {
			if inA[st.StoreId] {
				nHat += 1.0
				ours++
			} else if st.OwnerTeam != "" {
				nHat += 1.0
			} else if !closedNames[st.StoreName] {
				nHat += pOwn
			}
		}
		if nHat < 1.0 {
			nHat = 1.0
		}
		zoneExpectedOwned[zid] = nHat
		zoneOurCount[zid] = ours
	}

	// Sum per-store shelf-capped profit.
	for _, sid := range storeIDs {
		ws := snap.WorldStores[sid]
		shelfCap := float64(ws.ShelfCapacity)
		if sid == overrideID && overrideShelf > 0 {
			shelfCap = float64(overrideShelf)
		}
		var maxDemand float64
		monopolyBonus := 1.0
		inAnyZone := false
		allMonopoly := true
		for zid, z := range snap.Zones {
			hasStore := false
			for _, st := range z.Stores {
				if st.StoreId == sid {
					hasStore = true
					break
				}
			}
			if !hasStore {
				continue
			}
			inAnyZone = true
			nHat := zoneExpectedOwned[zid]
			if nHat > float64(zoneOurCount[zid])+0.05 {
				allMonopoly = false
			}
			customers := float64(z.Population) / nHat
			maxDemand += customers * gp.DemandPerCustomer
		}
		if inAnyZone && allMonopoly {
			// Monopoly zone eliminates price-comparison rating erosion!
			monopolyBonus = 1.08
		}
		if maxDemand <= 0 {
			continue
		}
		willingAtStar := maxDemand * math.Max(0, 1.0-pStar/pRes)
		qty := willingAtStar
		sellPrice := pStar
		if shelfCap > 0 && willingAtStar > shelfCap {
			// Shelf-constrained: raise price to market-clearing price p_clear(shelfCap)!
			qty = shelfCap
			sellPrice = math.Max(pStar, pRes*(1.0-shelfCap/maxDemand))
		}
		perStoreQty[sid] = qty
		totalProfit += qty * (sellPrice - cEff) * monopolyBonus
	}
	return totalProfit, perStoreQty
}

func (s *ExactStrategy) marginalStoreGrossValue(snap game.Snapshot, ownedIDs []int64, candID int64, candShelf int) (vGross float64, estQty float64) {
	baseProfit, _ := s.portfolioProfitPerTick(snap, ownedIDs, 0, 0)
	withCand := make([]int64, 0, len(ownedIDs)+1)
	withCand = append(withCand, ownedIDs...)
	withCand = append(withCand, candID)
	newProfit, qtys := s.portfolioProfitPerTick(snap, withCand, candID, candShelf)
	marginalPerTick := math.Max(0, newProfit-baseProfit)

	gp := s.gameParams()
	tEff := math.Max(1.0, float64(gp.PlayingTicks-2))
	return tEff * marginalPerTick, qtys[candID]
}

// empiricalClearRatio estimates the average (winningBid / V_gross) across closed
// rounds so far, smoothed with a map-scarcity prior so early rounds on surplus maps
// don't over-assume 70% competitive clearing.
func (s *ExactStrategy) empiricalClearRatio(snap game.Snapshot, ownedIDs []int64, teams, maxStores int) float64 {
	totalStores := len(snap.WorldStores)
	prior := 0.65
	if teams > 0 && maxStores > 0 && totalStores > teams*maxStores {
		// Surplus map prior: lower expected clearing ratio proportional to slot scarcity.
		prior = clampFloat64(0.65*float64(teams*maxStores)/float64(totalStores), 0.10, 0.65)
	}
	const priorWeight = 2.0
	sum := prior * priorWeight
	weight := priorWeight

	for _, ca := range snap.ClosedAuctions {
		if ca == nil {
			continue
		}
		sid, ok := snap.StoresByName[ca.StoreName]
		if !ok {
			continue
		}
		ws := snap.WorldStores[sid]
		v, _ := s.marginalStoreGrossValue(snap, ownedIDs, sid, ws.ShelfCapacity)
		if v <= 1.0 {
			continue
		}
		ratio := clampFloat64(float64(ca.CurrentHighBid)/v, 0.0, 0.90)
		if ca.CurrentHighBid > 0 {
			s.opp.RecordClosedRoundClearRatio(ca.RoundId, ca.CurrentHighBid, v)
		}
		sum += ratio
		weight += 1.0
	}
	return clampFloat64(sum/weight, 0.0, 0.90)
}

// continuationOptionValue estimates \Delta F(k, r) = F(k, r-1) - F(k-1, r-1),
// the expected surplus of saving a slot for better remaining unclosed stores,
// using the empirical clearing ratio clearRatio, and also returns candID's 0-based
// rank among all remaining unclosed stores plus skewRatio = candVGross / vThirdBest.
func (s *ExactStrategy) continuationOptionValue(
	snap game.Snapshot,
	ownedIDs []int64,
	candID int64,
	candVGross float64,
	slotsLeft, remainingUnclosed int,
	clearRatio float64,
) (deltaF float64, candRank int, totalRanked int, skewRatio float64) {
	closedNames := make(map[string]bool, len(snap.ClosedAuctions))
	for _, ca := range snap.ClosedAuctions {
		if ca != nil {
			closedNames[ca.StoreName] = true
		}
	}
	var futureVals []float64
	candRank = 0
	for id, ws := range snap.WorldStores {
		if id == candID || ws.Owner != "" || closedNames[ws.Name] {
			continue
		}
		v, _ := s.marginalStoreGrossValue(snap, ownedIDs, id, ws.ShelfCapacity)
		futureVals = append(futureVals, v)
		if v > candVGross {
			candRank++
		}
	}
	totalRanked = len(futureVals) + 1
	if slotsLeft <= 0 || remainingUnclosed <= slotsLeft || len(futureVals) < slotsLeft {
		return 0, candRank, totalRanked, 1.0
	}
	sort.Slice(futureVals, func(i, j int) bool { return futureVals[i] > futureVals[j] })

	if candRank == 0 && len(futureVals) >= 2 && futureVals[1] > 1.0 {
		skewRatio = candVGross / futureVals[1]
	} else {
		skewRatio = 1.0
	}

	kthVal := futureVals[slotsLeft-1]
	// Surplus retained on a future store is (1 - clearRatio) * V_gross (floored at 0.30).
	// When nobody is bidding (clearRatio ~ 0), surplus ~ 1.0 * kthVal, preventing cheap weak buys!
	surplusFrac := math.Max(0.30, 1.0-clearRatio)
	return surplusFrac * kthVal, candRank, totalRanked, skewRatio
}

func (s *ExactStrategy) requiredWorkingCapital(snap game.Snapshot, ownedIDs []int64, candID int64, candQty float64, antiDNQ bool) int64 {
	gp := s.gameParams()
	avgCost := avgSupplierPrice(snap.Suppliers)
	dMax := float64(s.effectiveMaxDuration(gp))
	ticks := math.Min(dMax, s.params.WorkingCapTicks)
	if ticks > 5.0 {
		// Cap initial working-capital window at 5 ticks so long-horizon games don't over-reserve cash.
		ticks = 5.0
	}
	if antiDNQ {
		ticks = math.Min(ticks, 1.5)
	}

	all := make([]int64, 0, len(ownedIDs)+1)
	all = append(all, ownedIDs...)
	all = append(all, candID)
	_, qtys := s.portfolioProfitPerTick(snap, all, candID, 0)

	var req float64
	for _, sid := range all {
		q := qtys[sid]
		if sid == candID && candQty > 0 {
			q = candQty
		}
		ws := snap.WorldStores[sid]
		if ws.ShelfCapacity > 0 && q > float64(ws.ShelfCapacity) {
			q = float64(ws.ShelfCapacity)
		}
		if q < 1 {
			q = 1
		}
		req += q * avgCost * ticks
	}

	res := int64(math.Ceil(req))
	// Anchor a sensible ceiling to StartingBalance (35% normal, 15% under antiDNQ) so high-volume
	// or high-wholesale maps never lock playbot out of buying a 2nd outpost while still preserving
	// a strong Tick-1 operating reserve against early bankruptcy.
	var baseBal int64
	if snap.AuctionSettings != nil && snap.AuctionSettings.StartingBalance > 0 {
		baseBal = snap.AuctionSettings.StartingBalance
	} else {
		baseBal = snap.Balance
	}
	if baseBal > 0 {
		maxFrac := 0.35
		if antiDNQ {
			maxFrac = 0.15
		}
		capWC := int64(math.Floor(float64(baseBal) * maxFrac))
		if capWC > 0 && res > capWC {
			res = capWC
		}
	}
	return res
}
