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

	// Check remaining time using synced server clock.
	serverNow := s.client.ServerNowMs()
	msLeft := a.EndsAtEpochMs - serverNow
	rtt := s.client.RTTMs()
	cooldown := s.client.BidCooldownMs()
	if cooldown <= 0 {
		cooldown = 500
	}

	// Too late for HTTP round trip to land before round closes.
	if msLeft < rtt+120 {
		return
	}

	// Hold fire until the final snipe window so we never telegraph our valuation early.
	snipeWindow := cooldown + rtt + 280 + s.priors.SnipeWindowOffsetMs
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
	deltaF, candRank, totalRanked := s.continuationOptionValue(snap, ownedIDs, candID, vGross, slotsLeft, remainingUnclosed, effClearRatio)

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

	// Working-capital reserve for our existing stores + this candidate store.
	workCap := s.requiredWorkingCapital(snap, ownedIDs, candID, estQtyCand, antiDNQ)
	maxAfford := snap.Balance - workCap
	if maxAfford < 0 {
		maxAfford = 0
	}

	// Multi-slot budget reservation: when we still have >= 2 store slots to fill and plenty
	// of unclosed stores remain (not musical chairs / antiDNQ), reserve auction budget for
	// our remaining slot(s) so we never blow 70-80% of our balance on store #1 and end up
	// unable to win store #2!
	if !antiDNQ && !musicalChairs && slotsLeft >= 2 && remainingUnclosed >= slotsLeft+2 {
		// Estimate 2-store working capital using the 3.0-tick multi-store reserve, capped at 25% of balance
		// so huge-shelf hubs don't over-shrink our Store #1 bid cap.
		scale := 3.0 / math.Max(1.0, s.params.WorkingCapTicks)
		estFullWorkCap := int64(math.Ceil(float64(workCap) * scale * float64(maxStores) / math.Max(1.0, float64(len(ownedIDs)+1))))
		maxCapFrac := int64(math.Floor(0.25 * float64(snap.Balance)))
		if estFullWorkCap > maxCapFrac {
			estFullWorkCap = maxCapFrac
		}
		totalAucBudget := snap.Balance - estFullWorkCap
		if totalAucBudget > minBid {
			slotShare := 0.46
			if candRank == 0 {
				slotShare = 0.56
			} else if candRank <= 2 {
				slotShare = 0.52
			}
			if slotsLeft > 2 {
				slotShare = clampFloat64(slotShare*2.0/float64(slotsLeft), 0.25, 0.60)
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

	// Bid step inside the snipe window:
	// - If this is our last possible bid before close (msLeft <= cooldown + rtt + 120),
	//   commit a decisive fraction of the remaining gap (or full resVal under antiDNQ!)
	//   so a late sniper cannot trivially edge us out while we leave reservation value unused.
	var bid int64
	if a.CurrentHighBid < minBid {
		bid = minBid
	} else {
		gap := resVal - a.CurrentHighBid
		frac := s.params.SnipeStepFrac
		if a.CurrentLeader != "" && a.CurrentLeader != snap.TeamName {
			if leaderAgg, ok := s.priors.RivalAggression[a.CurrentLeader]; ok && leaderAgg > 0 {
				if leaderAgg > 1.15 {
					frac = math.Min(1.0, frac*(1.0+0.25*(leaderAgg-1.0)))
				} else if leaderAgg < 0.75 {
					frac = math.Max(0.10, frac*0.80)
				}
			}
		}
		lastShot := msLeft <= cooldown+rtt+120
		if lastShot {
			if antiDNQ {
				frac = 1.0
			} else if frac < 0.65 {
				frac = 0.65
			}
		} else if antiDNQ && frac < 0.45 {
			frac = 0.45
		}
		step := max(int64(1), int64(math.Floor(float64(gap)*frac)))
		bid = clampInt64Range(a.CurrentHighBid+step, minBid, resVal)
	}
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
		"resVal", resVal,
		"vGross", int64(vGross),
		"deltaF", int64(deltaF),
		"msLeft", msLeft,
		"antiDNQ", antiDNQ,
	)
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
		sum += ratio
		weight += 1.0
	}
	return clampFloat64(sum/weight, 0.0, 0.90)
}

// continuationOptionValue estimates \Delta F(k, r) = F(k, r-1) - F(k-1, r-1),
// the expected surplus of saving a slot for better remaining unclosed stores,
// using the empirical clearing ratio clearRatio, and also returns candID's 0-based
// rank among all remaining unclosed stores (for the selectivity gate).
func (s *ExactStrategy) continuationOptionValue(
	snap game.Snapshot,
	ownedIDs []int64,
	candID int64,
	candVGross float64,
	slotsLeft, remainingUnclosed int,
	clearRatio float64,
) (deltaF float64, candRank int, totalRanked int) {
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
		return 0, candRank, totalRanked
	}
	sort.Slice(futureVals, func(i, j int) bool { return futureVals[i] > futureVals[j] })

	kthVal := futureVals[slotsLeft-1]
	// Surplus retained on a future store is (1 - clearRatio) * V_gross (floored at 0.30).
	// When nobody is bidding (clearRatio ~ 0), surplus ~ 1.0 * kthVal, preventing cheap weak buys!
	surplusFrac := math.Max(0.30, 1.0-clearRatio)
	return surplusFrac * kthVal, candRank, totalRanked
}

func (s *ExactStrategy) requiredWorkingCapital(snap game.Snapshot, ownedIDs []int64, candID int64, candQty float64, antiDNQ bool) int64 {
	gp := s.gameParams()
	avgCost := avgSupplierPrice(snap.Suppliers)
	dMax := float64(s.effectiveMaxDuration(gp))
	ticks := math.Min(dMax, s.params.WorkingCapTicks)
	if antiDNQ {
		ticks = math.Min(ticks, 1.5)
	} else if len(ownedIDs) >= 1 {
		// Winning a 2nd store is worth +1M-2M NW; with exact live balance tracking,
		// 3.0 ticks of working capital is enough to stock both stores on Tick 1 without
		// locking away bidding power needed to secure store #2.
		ticks = math.Min(ticks, 3.0)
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
	return int64(math.Ceil(req))
}
