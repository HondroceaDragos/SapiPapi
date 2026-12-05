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
		rivalSpent:      make(map[string]int64),
		rivalStores:     make(map[string]int),
		processedRounds: make(map[int64]bool),
		clearingPrice:   make(map[int64]int64),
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
	o.clearingPrice = make(map[int64]int64)
	o.instantStreak = make(map[int64]int)
	o.prevSupUsed = make(map[int64]int)
	o.prevContractMap = make(map[int64]client.ContractState)
	o.demandVarEMA = make(map[int64]float64)
}

// UpdateAuctions updates rival cash spent & store counts from closed sequential rounds.
func (o *OpponentTracker) UpdateAuctions(snap game.Snapshot) {
	for rid, a := range snap.ClosedAuctions {
		if o.processedRounds[rid] || a == nil {
			continue
		}
		o.processedRounds[rid] = true
		if a.CurrentLeader != "" && (a.WinOutcome == "HIGH_BIDDER" || a.WinOutcome == "FALLBACK" || a.CurrentHighBid > 0) {
			o.rivalSpent[a.CurrentLeader] += a.CurrentHighBid
			o.rivalStores[a.CurrentLeader]++
		}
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
	// If supplier has plenty of free capacity (> 30% free), we don't need a queue premium.
	free := sup.CapacityPerTick - sup.UsedCapacity
	if sup.CapacityPerTick > 0 && float64(free)/float64(sup.CapacityPerTick) > 0.30 {
		return sup.PricePerUnit
	}
	if maxProfitable > sup.PricePerUnit && cp > maxProfitable {
		cp = maxProfitable
	}
	return cp
}
