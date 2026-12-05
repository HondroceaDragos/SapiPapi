package strategy

import (
	"math"

	"github.com/hackathon/playbot/internal/client"
	"github.com/hackathon/playbot/internal/game"
)

// OpponentTracker implements O1 (Algebraic Zone-Price Inversion from newRating),
// O2 (Rival Auction Budget/Slot & Stockout Tracker), and ML2 (Online Supplier
// Clearing-Price Bandit).
type OpponentTracker struct {
	// O1: Inferred rival average price per zoneId.
	zoneAvgPrice map[int64]float64

	// O2: Rival store ratings & stockout flags.
	prevRivalRating map[int64]float64
	rivalStockedOut map[int64]bool
	rivalSpent      map[string]int64
	rivalStores     map[string]int
	processedRounds map[int64]bool

	// Anti-snipe telemetry: online detection of late-round snipe jumps and contested clearing ratios.
	roundEarlyHigh       map[int64]int64 // roundId -> highest bid observed while msLeft > 1500ms
	roundHadLateJump     map[int64]bool  // roundId -> true if high bid jumped inside final 1500ms
	snipeObservedCount   int             // closed contested rounds that experienced a late snipe jump
	contestedRoundCount  int             // closed rounds with winning bid > 0
	snipeJumpFracEMA     float64         // EMA of (winningBid - earlyHigh) / winningBid on sniped rounds
	contestedRatioRounds map[int64]bool  // roundIds already folded into contestedClearRatioEMA
	contestedClearEMA    float64         // EMA of winningBid / vGross on contested rounds
	contestedClearCount  int
	contestedBalFracEMA  float64 // EMA of winningBid / StartingBalance on contested rounds
	contestedBalCount    int

	// ML2: Online per-supplier clearing price tracker.
	clearingPrice   map[int64]int64
	instantStreak   map[int64]int
	prevSupUsed     map[int64]int
	prevContractMap map[int64]client.ContractState

	// Rolling per-store demand error tracking (for A4 Newsvendor safety buffer).
	demandVarEMA map[int64]float64
}

func NewOpponentTracker() *OpponentTracker {
	return &OpponentTracker{
		zoneAvgPrice:    make(map[int64]float64),
		prevRivalRating: make(map[int64]float64),
		rivalStockedOut: make(map[int64]bool),
		rivalSpent:           make(map[string]int64),
		rivalStores:          make(map[string]int),
		processedRounds:      make(map[int64]bool),
		roundEarlyHigh:       make(map[int64]int64),
		roundHadLateJump:     make(map[int64]bool),
		snipeJumpFracEMA:     0.35,
		contestedRatioRounds: make(map[int64]bool),
		clearingPrice:        make(map[int64]int64),
		instantStreak:   make(map[int64]int),
		prevSupUsed:     make(map[int64]int),
		prevContractMap: make(map[int64]client.ContractState),
		demandVarEMA:    make(map[int64]float64),
	}
}

func (o *OpponentTracker) Reset() {
	o.zoneAvgPrice = make(map[int64]float64)
	o.prevRivalRating = make(map[int64]float64)
	o.rivalStockedOut = make(map[int64]bool)
	o.rivalSpent = make(map[string]int64)
	o.rivalStores = make(map[string]int)
	o.processedRounds = make(map[int64]bool)
	o.roundEarlyHigh = make(map[int64]int64)
	o.roundHadLateJump = make(map[int64]bool)
	o.snipeObservedCount = 0
	o.contestedRoundCount = 0
	o.snipeJumpFracEMA = 0.35
	o.contestedRatioRounds = make(map[int64]bool)
	o.contestedClearEMA = 0
	o.contestedClearCount = 0
	o.contestedBalFracEMA = 0
	o.contestedBalCount = 0
	o.clearingPrice = make(map[int64]int64)
	o.instantStreak = make(map[int64]int)
	o.prevSupUsed = make(map[int64]int)
	o.prevContractMap = make(map[int64]client.ContractState)
	o.demandVarEMA = make(map[int64]float64)
}

// ObserveOpenAuction records pre-snipe vs late-window high bids on the active round
// so we learn online whether rivals are sniping in the final 1.5s and how aggressively they jump.
func (o *OpponentTracker) ObserveOpenAuction(a *client.AuctionEvent, msLeft int64) {
	if a == nil || a.Status == "CLOSED" {
		return
	}
	const lateWindowMs = int64(1500)
	if msLeft > lateWindowMs {
		if prev, seen := o.roundEarlyHigh[a.RoundId]; !seen || a.CurrentHighBid > prev {
			o.roundEarlyHigh[a.RoundId] = a.CurrentHighBid
		}
	} else if a.CurrentHighBid > o.roundEarlyHigh[a.RoundId] {
		o.roundHadLateJump[a.RoundId] = true
	}
}

// UpdateAuctions updates rival cash spent, store counts, and late-snipe jump telemetry from closed rounds.
func (o *OpponentTracker) UpdateAuctions(snap game.Snapshot) {
	for rid, a := range snap.ClosedAuctions {
		if o.processedRounds[rid] || a == nil {
			continue
		}
		o.processedRounds[rid] = true
		if a.CurrentLeader != "" && (a.WinOutcome == "HIGH_BIDDER" || a.WinOutcome == "FALLBACK" || a.CurrentHighBid > 0) {
			o.rivalSpent[a.CurrentLeader] += a.CurrentHighBid
			o.rivalStores[a.CurrentLeader]++
			if a.CurrentHighBid > 0 {
				o.contestedRoundCount++
				if snap.AuctionSettings != nil && snap.AuctionSettings.StartingBalance > 0 {
					bf := float64(a.CurrentHighBid) / float64(snap.AuctionSettings.StartingBalance)
					if bf < 0.01 {
						bf = 0.01
					} else if bf > 0.90 {
						bf = 0.90
					}
					if o.contestedBalCount == 0 {
						o.contestedBalFracEMA = bf
					} else {
						alpha := 0.35
						if bf > o.contestedBalFracEMA {
							alpha = 0.45
						}
						o.contestedBalFracEMA = (1.0-alpha)*o.contestedBalFracEMA + alpha*bf
					}
					o.contestedBalCount++
				}
				earlyHigh, sawEarly := o.roundEarlyHigh[rid]
				sniped := o.roundHadLateJump[rid] || (sawEarly && a.CurrentHighBid > earlyHigh)
				if sniped {
					o.snipeObservedCount++
					jumpFrac := float64(a.CurrentHighBid-earlyHigh) / float64(a.CurrentHighBid)
					if jumpFrac < 0.05 {
						jumpFrac = 0.05
					} else if jumpFrac > 1.0 {
						jumpFrac = 1.0
					}
					const alpha = 0.35
					o.snipeJumpFracEMA = (1.0-alpha)*o.snipeJumpFracEMA + alpha*jumpFrac
				}
			}
		}
	}
}

// RecordClosedRoundClearRatio records winningBid / vGross for a closed contested round so our
// anti-snipe predictor learns the true contested market clearing level (undiluted by NO_BIDS).
func (o *OpponentTracker) RecordClosedRoundClearRatio(roundID int64, winningBid int64, vGross float64) {
	if o.contestedRatioRounds[roundID] || winningBid <= 0 || vGross <= 1.0 {
		return
	}
	o.contestedRatioRounds[roundID] = true
	ratio := float64(winningBid) / vGross
	if ratio < 0.0 {
		ratio = 0.0
	} else if ratio > 0.95 {
		ratio = 0.95
	}
	if o.contestedClearCount == 0 {
		o.contestedClearEMA = ratio
	} else {
		// Weight upward slightly faster when rivals snipe aggressively so we adapt within 1-2 rounds.
		alpha := 0.35
		if ratio > o.contestedClearEMA {
			alpha = 0.45
		}
		o.contestedClearEMA = (1.0-alpha)*o.contestedClearEMA + alpha*ratio
	}
	o.contestedClearCount++
}

// SnipeStats summarizes online-learned late-snipe probability, jump magnitude, and contested clearing level.
type SnipeStats struct {
	SnipeProbability      float64
	ExpectedTopClearRatio float64
	ExpectedBalFrac       float64
	ObservedJumpFrac      float64
}

// SnipeStats computes current sniper threat metrics blending a competition prior with live auction telemetry.
func (o *OpponentTracker) SnipeStats(snap game.Snapshot, cashStats RivalCashStats, isSurplus bool) SnipeStats {
	priorProb := 0.85
	priorClear := 0.56
	maxStores := 2
	if snap.AuctionSettings != nil && snap.AuctionSettings.MaxStoresPerTeam > 0 {
		maxStores = snap.AuctionSettings.MaxStoresPerTeam
	}
	priorBalFrac := clampFloat64(0.75/float64(maxStores), 0.22, 0.45)
	if isSurplus {
		priorProb = 0.55
		priorClear = 0.38
		priorBalFrac *= 0.72
	}

	prob := priorProb
	if cashStats.KnownAllRivals && cashStats.ActiveSolventRivals == 0 {
		prob = 0.0
	} else if o.contestedRoundCount > 0 {
		const priorW = 2.0
		prob = (priorProb*priorW + float64(o.snipeObservedCount)) / (priorW + float64(o.contestedRoundCount))
	}

	topClear := priorClear
	if o.contestedClearCount > 0 {
		const priorW = 1.5
		w := math.Min(4.0, float64(o.contestedClearCount))
		topClear = (priorClear*priorW + o.contestedClearEMA*w) / (priorW + w)
	}
	balFrac := priorBalFrac
	if o.contestedBalCount > 0 {
		const priorW = 1.5
		w := math.Min(4.0, float64(o.contestedBalCount))
		balFrac = (priorBalFrac*priorW + o.contestedBalFracEMA*w) / (priorW + w)
	}

	if cashStats.AvgActiveAggression > 0 {
		aggMult := 0.85 + 0.15*clampFloat64(cashStats.AvgActiveAggression, 0.4, 2.0)
		topClear *= aggMult
		balFrac *= aggMult
	}
	topClear = clampFloat64(topClear, 0.12, 0.88)
	balFrac = clampFloat64(balFrac, 0.08, 0.82)

	return SnipeStats{
		SnipeProbability:      clampFloat64(prob, 0.0, 1.0),
		ExpectedTopClearRatio: topClear,
		ExpectedBalFrac:       balFrac,
		ObservedJumpFrac:      clampFloat64(o.snipeJumpFracEMA, 0.15, 0.85),
	}
}

// RivalCashStats summarizes remaining auction buying power and cross-round aggression
// across competing teams that still have open store slots (< MaxStoresPerTeam).
type RivalCashStats struct {
	KnownAllRivals       bool
	ActiveSolventRivals  int
	MaxActiveRivalCash   int64
	TotalActiveRivalCash int64
	AvgActiveAggression  float64
	LeaderRemainingCash  int64
}

// RivalRemainingCash returns StartingBalance - rivalSpent[team] (floored at 0).
func (o *OpponentTracker) RivalRemainingCash(snap game.Snapshot, team string) (int64, bool) {
	if snap.AuctionSettings == nil || snap.AuctionSettings.StartingBalance <= 0 || team == "" {
		return 0, false
	}
	rem := snap.AuctionSettings.StartingBalance - o.rivalSpent[team]
	if rem < 0 {
		rem = 0
	}
	return rem, true
}

// RivalCashStats computes remaining cash and aggression metrics across all known
// active rivals (teams other than ours with fewer than MaxStoresPerTeam stores).
func (o *OpponentTracker) RivalCashStats(snap game.Snapshot, priors OpponentPriors, currentLeader string) RivalCashStats {
	stats := RivalCashStats{
		AvgActiveAggression: 1.0,
		LeaderRemainingCash: -1,
	}
	if snap.AuctionSettings == nil || snap.AuctionSettings.StartingBalance <= 0 {
		return stats
	}
	startBal := snap.AuctionSettings.StartingBalance
	maxStores := snap.AuctionSettings.MaxStoresPerTeam
	if maxStores <= 0 {
		maxStores = 2
	}
	minBid := snap.AuctionSettings.MinBid
	if minBid <= 0 {
		minBid = 1
	}

	knownRivals := make(map[string]bool)
	for team := range snap.TeamDisplayNames {
		if team != "" && team != snap.TeamName {
			knownRivals[team] = true
		}
	}
	for _, e := range snap.Leaderboard {
		if e.TeamName != "" && e.TeamName != snap.TeamName {
			knownRivals[e.TeamName] = true
		}
	}
	stats.KnownAllRivals = len(knownRivals) > 0

	// Merge any rivals seen in closed auctions or world stores.
	worldStoreCount := make(map[string]int)
	for _, ws := range snap.WorldStores {
		if ws.Owner != "" && ws.Owner != snap.TeamName {
			knownRivals[ws.Owner] = true
			worldStoreCount[ws.Owner]++
		}
	}
	for team := range o.rivalSpent {
		if team != "" && team != snap.TeamName {
			knownRivals[team] = true
		}
	}
	for team := range o.rivalStores {
		if team != "" && team != snap.TeamName {
			knownRivals[team] = true
		}
	}

	var aggSum float64
	for team := range knownRivals {
		remCash := startBal - o.rivalSpent[team]
		if remCash < 0 {
			remCash = 0
		}
		if team == currentLeader {
			stats.LeaderRemainingCash = remCash
		}
		owned := max(o.rivalStores[team], worldStoreCount[team])
		if owned >= maxStores {
			continue
		}
		if remCash >= minBid {
			stats.ActiveSolventRivals++
			stats.TotalActiveRivalCash += remCash
			if remCash > stats.MaxActiveRivalCash {
				stats.MaxActiveRivalCash = remCash
			}
			agg := 1.0
			if v, ok := priors.RivalAggression[team]; ok && v > 0 {
				agg = v
			}
			aggSum += agg
		}
	}
	if stats.ActiveSolventRivals > 0 {
		stats.AvgActiveAggression = aggSum / float64(stats.ActiveSolventRivals)
	}
	return stats
}

// ActiveRivalSlotsRemaining estimates how many total store slots competing teams still have left,
// excluding rivals that are already capped out or lack enough remaining cash for minBid.
func (o *OpponentTracker) ActiveRivalSlotsRemaining(snap game.Snapshot) int {
	maxStores := 2
	minBid := int64(1)
	var startBal int64
	if snap.AuctionSettings != nil {
		if snap.AuctionSettings.MaxStoresPerTeam > 0 {
			maxStores = snap.AuctionSettings.MaxStoresPerTeam
		}
		if snap.AuctionSettings.MinBid > 0 {
			minBid = snap.AuctionSettings.MinBid
		}
		startBal = snap.AuctionSettings.StartingBalance
	}

	// If we know the exact roster and starting balance, sum remaining affordable slots per team.
	knownTeams := make(map[string]bool)
	for team := range snap.TeamDisplayNames {
		if team != "" {
			knownTeams[team] = true
		}
	}
	for _, e := range snap.Leaderboard {
		if e.TeamName != "" {
			knownTeams[e.TeamName] = true
		}
	}
	if len(knownTeams) > 1 && startBal > 0 {
		worldStoreCount := make(map[string]int)
		for _, ws := range snap.WorldStores {
			if ws.Owner != "" {
				worldStoreCount[ws.Owner]++
			}
		}
		remSlots := 0
		for team := range knownTeams {
			owned := max(o.rivalStores[team], worldStoreCount[team])
			if team == snap.TeamName {
				owned = max(owned, snap.WonStores)
			}
			left := maxStores - owned
			if left <= 0 {
				continue
			}
			if team != snap.TeamName && startBal-o.rivalSpent[team] < minBid {
				continue
			}
			remSlots += left
		}
		return remSlots
	}

	teams := snap.CompetitorCount()
	if teams <= 0 {
		teams = 20
	}
	totalSlots := teams * maxStores
	usedSlots := 0
	for _, ws := range snap.WorldStores {
		if ws.Owner != "" {
			usedSlots++
		}
	}
	rem := totalSlots - usedSlots
	if rem < 0 {
		return 0
	}
	return rem
}

// InferredZonePrice returns the current O1 inferred rival price for zoneId (0 if none yet).
func (o *OpponentTracker) InferredZonePrice(zoneId int64) float64 {
	return o.zoneAvgPrice[zoneId]
}

// IsRivalStockedOut returns true if rival storeId exhibited a stockout rating drop last tick.
func (o *OpponentTracker) IsRivalStockedOut(storeId int64) bool {
	return o.rivalStockedOut[storeId]
}

// DemandStdDev returns the smoothed demand prediction std dev for storeId (A4).
func (o *OpponentTracker) DemandStdDev(storeId int64) float64 {
	v := o.demandVarEMA[storeId]
	if v <= 0 {
		return 0
	}
	return math.Sqrt(v)
}

// RecordDemandError updates rolling squared demand error for storeId.
func (o *OpponentTracker) RecordDemandError(storeId int64, predicted, actual float64) {
	errSq := (actual - predicted) * (actual - predicted)
	prev, ok := o.demandVarEMA[storeId]
	if !ok {
		o.demandVarEMA[storeId] = errSq
	} else {
		o.demandVarEMA[storeId] = 0.7*prev + 0.3*errSq
	}
}

// UpdateRivalStockouts inspects zone-stats rating deltas to detect rival stockouts (O2).
// A full stockout drops rating by -0.040; partial stockout below 0.30 drops by <= -0.025.
func (o *OpponentTracker) UpdateRivalStockouts(snap game.Snapshot) {
	for _, z := range snap.Zones {
		for _, st := range z.Stores {
			if st.OwnerTeam == "" || st.OwnerTeam == snap.TeamName {
				continue
			}
			if prev, ok := o.prevRivalRating[st.StoreId]; ok {
				delta := st.Rating - prev
				o.rivalStockedOut[st.StoreId] = delta <= -0.022
			}
			o.prevRivalRating[st.StoreId] = st.Rating
		}
	}
}

// InvertZonePricesFromRating runs O1 algebraic inversion for each of our stores:
// given previous price p, exact fulfillment delta, and observed rating change,
// recovers \hat{\bar{p}}_z = p / (1 - \Delta r_price / \gamma).
func (o *OpponentTracker) InvertZonePricesFromRating(
	snap game.Snapshot,
	lastPriceByStore map[int64]int64,
	prevDemandedByStore map[int64]int,
	prevSoldByStore map[int64]int,
	gp GameParams,
) {
	if gp.RatingDeltaScale <= 0 {
		return
	}
	avgCost := avgSupplierPrice(snap.Suppliers)
	minCost := float64(minSupplierPrice(snap.Suppliers))
	pRes := gp.DemandElasticityK * avgCost

	for _, ms := range snap.MyStores {
		prevSt, ok := snap.PrevMyStores[ms.StoreId]
		if !ok {
			continue
		}
		// Skip if rating is clamped at bounds (exact inversion invalid when clamped).
		if ms.Rating <= defaultMinRating+1e-6 || ms.Rating >= defaultMaxRating-1e-6 {
			continue
		}
		p, hasP := lastPriceByStore[ms.StoreId]
		if !hasP || p <= 0 || float64(p) >= pRes {
			continue
		}
		sold := prevSoldByStore[ms.StoreId]
		demanded := prevDemandedByStore[ms.StoreId]
		if sold <= 0 || demanded <= 0 {
			continue
		}

		obsDelta := ms.Rating - prevSt.Rating
		fulDelta := ComputeFulfillmentDelta(demanded, sold, gp)
		priceDelta := obsDelta - fulDelta

		// Collect contested zones for this store.
		var contestedZones []int64
		for _, z := range snap.Zones {
			inZone := false
			hasRival := false
			for _, st := range z.Stores {
				if st.StoreId == ms.StoreId {
					inZone = true
				} else if st.OwnerTeam != "" && st.OwnerTeam != snap.TeamName {
					hasRival = true
				}
			}
			if inZone && hasRival {
				contestedZones = append(contestedZones, z.ZoneId)
			}
		}
		if len(contestedZones) == 0 {
			continue
		}

		// Solve \bar{p} = p / (1 - priceDelta / gamma)
		denom := 1.0 - priceDelta/gp.RatingDeltaScale
		if denom <= 0.15 || denom > 3.0 {
			continue
		}
		inferred := clampFloat64(float64(p)/denom, minCost, pRes*0.98)

		// Update EMA for each contested zone served by this store.
		// Single-zone stores get high confidence (alpha=0.55); multi-zone get gentler alpha=0.25.
		alpha := 0.55
		if len(contestedZones) > 1 {
			alpha = 0.25
		}
		for _, zid := range contestedZones {
			if prev, exists := o.zoneAvgPrice[zid]; exists && prev > 0 {
				o.zoneAvgPrice[zid] = (1.0-alpha)*prev + alpha*inferred
			} else {
				o.zoneAvgPrice[zid] = inferred
			}
		}
	}
}

// UpdateSupplierClearingPrices updates ML2 online per-supplier clearing price estimates
// based on whether our contracts activated in 1 tick or stayed stuck in QUEUED.
func (o *OpponentTracker) UpdateSupplierClearingPrices(snap game.Snapshot, params ExactParams, priors OpponentPriors) {
	supById := make(map[int64]client.Supplier, len(snap.Suppliers))
	for _, s := range snap.Suppliers {
		supById[s.Id] = s
		if _, ok := o.clearingPrice[s.Id]; !ok {
			o.clearingPrice[s.Id] = s.PricePerUnit + priors.InitialQueuePremium
		}
	}

	for _, c := range snap.Contracts {
		sup, ok := supById[c.SupplierId]
		if !ok {
			continue
		}
		subTick := c.EndTick - int64(c.DurationTicks)
		prev, hadPrev := o.prevContractMap[c.ContractId]

		if c.Status == "ACTIVE" && c.StartTick != nil && (!hadPrev || prev.Status == "QUEUED") {
			waitTicks := *c.StartTick - subTick
			if waitTicks <= 1 {
				// Instant activation!
				o.instantStreak[c.SupplierId]++
				if c.OfferedPrice < o.clearingPrice[c.SupplierId] {
					o.clearingPrice[c.SupplierId] = c.OfferedPrice
				} else if o.instantStreak[c.SupplierId] >= params.QueueDecayTicks {
					if o.clearingPrice[c.SupplierId] > sup.PricePerUnit {
						o.clearingPrice[c.SupplierId]--
					}
					o.instantStreak[c.SupplierId] = 0
				}
			} else {
				// Delayed activation: we know offeredPrice eventually cleared.
				o.instantStreak[c.SupplierId] = 0
				if c.OfferedPrice > o.clearingPrice[c.SupplierId] {
					o.clearingPrice[c.SupplierId] = c.OfferedPrice
				}
			}
		} else if c.Status == "QUEUED" && snap.Tick > subTick {
			// Failed to activate on tick subTick+1!
			o.instantStreak[c.SupplierId] = 0
			// If supplier is full or had turnover, bump clearing price estimate above our rejected offer.
			bump := max(int64(1), params.QueueBumpStep)
			if c.OfferedPrice+bump > o.clearingPrice[c.SupplierId] {
				o.clearingPrice[c.SupplierId] = c.OfferedPrice + bump
			}
		}
	}

	// Update prev maps.
	nextMap := make(map[int64]client.ContractState, len(snap.Contracts))
	for _, c := range snap.Contracts {
		nextMap[c.ContractId] = c
	}
	o.prevContractMap = nextMap
	for _, s := range snap.Suppliers {
		o.prevSupUsed[s.Id] = s.UsedCapacity
	}
}

// RecordQueueCancelSignal records that a queued contract was cancelled due to being stuck/outbid.
func (o *OpponentTracker) RecordQueueCancelSignal(supId, offeredPrice int64, bumpStep int64) {
	o.instantStreak[supId] = 0
	if bumpStep < 1 {
		bumpStep = 1
	}
	if offeredPrice+bumpStep > o.clearingPrice[supId] {
		o.clearingPrice[supId] = offeredPrice + bumpStep
	}
}

// ClearingPrice returns the current estimated minimum winning offer price for sup.
func (o *OpponentTracker) ClearingPrice(sup client.Supplier, maxProfitable int64) int64 {
	cp, ok := o.clearingPrice[sup.Id]
	if !ok || cp < sup.PricePerUnit {
		cp = sup.PricePerUnit
	}
	// If supplier has plenty of genuinely unqueued free capacity (> 30% free), we don't need a queue premium.
	free := sup.CapacityPerTick - sup.UsedCapacity
	if sup.QueuedQuantity != nil && *sup.QueuedQuantity > 0 {
		free -= int(*sup.QueuedQuantity)
	}
	if sup.CapacityPerTick > 0 && float64(free)/float64(sup.CapacityPerTick) > 0.30 {
		return sup.PricePerUnit
	}
	if maxProfitable > sup.PricePerUnit && cp > maxProfitable {
		cp = maxProfitable
	}
	return cp
}
