// Package valuation computes expected operating profit, working-capital requirements,
// and maximum profitable bids for outposts using The Spice Rush simulation formulas.
package valuation

import (
	"fmt"
	"math"
	"sort"

	"github.com/hackathon/sapibot/internal/world"
)

// Params holds the game-economy parameters used to value outposts.
// Defaults match GameProperties.java and the local practice preset.
type Params struct {
	PlayingTicks                int     // Valuation planning horizon in ticks (default 50); also exact game end when KnownPlayingTicks is true
	KnownPlayingTicks           bool    // True only when PlayingTicks is the exact server playingTicks (enables end-of-game cutoff & clearance)
	DemandPerCustomer           float64 // Units wanted per customer at price 0 (default 1.5)
	DemandElasticityK           float64 // Reservation price multiplier k * avgWholesale (default 3.0)
	MaxContractDurationFraction float64 // Max contract length fraction of PlayingTicks (default 0.1)
	MarginDiscount              float64 // Realistic operating profit factor vs monopoly optimum (default 0.65)
	MaxBidProfitShare                float64 // Max fraction of RiskAdjustedProfit allowed as a bid (default 0.50 -> >=2x ROI)
	MaxBidBalanceFraction            float64 // Max fraction of balance for one store when >=2 slots remain (default 0.35)
	WorkingCapitalMultiplier         float64 // Contract-cycle cash cushion reserved per store (default 1.25)
	MaxWorkingCapitalBalanceFraction float64 // Cap total working-capital reserve as a fraction of StartingBalance (default 0.35)
	FirstDeliveryLagTicks            int     // Ticks lost before first delivery sells (default 2)
	MinTargetProfit             int64   // Minimum expected net profit to consider a bid profitable (default 1)
	MultiZoneBonus                   float64 // Strategic multiplier for >=2-zone outposts (default 1.0)
	LowCompetitionBonus              float64 // Strategic multiplier for outposts in 1-2 store zones (default 1.0)
	CrowdedZonePenalty               float64 // Strategic multiplier for outposts only in >=4-store zones (default 1.0)
	OwnZoneSynergy                   float64 // Strategic multiplier when we already own a peer in this outpost's zone (default 1.0)
	ShelfConstrainedBonus            float64 // Strategic multiplier for shelf-bottleneck scarcity outposts (default 1.0)
	HighCapacityBonus                float64 // Strategic multiplier for unconstrained high-capacity outposts (default 1.0)
}

// DefaultParams returns server-default economic parameters with disciplined ROI and cash caps.
func DefaultParams() Params {
	return Params{
		PlayingTicks:                50,
		DemandPerCustomer:           1.5,
		DemandElasticityK:           3.0,
		MaxContractDurationFraction: 0.1,
		MarginDiscount:              0.65,
		MaxBidProfitShare:                0.50,
		MaxBidBalanceFraction:            0.35,
		WorkingCapitalMultiplier:         1.25,
		MaxWorkingCapitalBalanceFraction: 0.35,
		FirstDeliveryLagTicks:            2,
		MinTargetProfit:             1,
		MultiZoneBonus:                   1.0,
		LowCompetitionBonus:              1.0,
		CrowdedZonePenalty:               1.0,
		OwnZoneSynergy:                   1.0,
		ShelfConstrainedBonus:            1.0,
		HighCapacityBonus:                1.0,
	}
}

// Normalized returns a copy of Params with invalid/zero fields clamped to safe defaults.
func (p Params) Normalized() Params {
	def := DefaultParams()
	if p.PlayingTicks <= 0 {
		p.PlayingTicks = def.PlayingTicks
	}
	if p.DemandPerCustomer <= 0 {
		p.DemandPerCustomer = def.DemandPerCustomer
	}
	if p.DemandElasticityK <= 0 {
		p.DemandElasticityK = def.DemandElasticityK
	}
	if p.MaxContractDurationFraction <= 0 || p.MaxContractDurationFraction > 1 {
		p.MaxContractDurationFraction = def.MaxContractDurationFraction
	}
	if p.MarginDiscount <= 0 || p.MarginDiscount > 1 {
		p.MarginDiscount = def.MarginDiscount
	}
	if p.MaxBidProfitShare <= 0 || p.MaxBidProfitShare > 1 {
		p.MaxBidProfitShare = def.MaxBidProfitShare
	}
	if p.MaxBidBalanceFraction <= 0 || p.MaxBidBalanceFraction > 1 {
		p.MaxBidBalanceFraction = def.MaxBidBalanceFraction
	}
	if p.WorkingCapitalMultiplier <= 0 {
		p.WorkingCapitalMultiplier = def.WorkingCapitalMultiplier
	}
	if p.MaxWorkingCapitalBalanceFraction <= 0 || p.MaxWorkingCapitalBalanceFraction > 0.80 {
		p.MaxWorkingCapitalBalanceFraction = def.MaxWorkingCapitalBalanceFraction
	}
	if p.FirstDeliveryLagTicks < 0 {
		p.FirstDeliveryLagTicks = def.FirstDeliveryLagTicks
	}
	if p.MinTargetProfit < 0 {
		p.MinTargetProfit = 0
	}
	if p.MultiZoneBonus <= 0 {
		p.MultiZoneBonus = 1.0
	}
	if p.LowCompetitionBonus <= 0 {
		p.LowCompetitionBonus = 1.0
	}
	if p.CrowdedZonePenalty <= 0 {
		p.CrowdedZonePenalty = 1.0
	}
	if p.OwnZoneSynergy <= 0 {
		p.OwnZoneSynergy = 1.0
	}
	if p.ShelfConstrainedBonus <= 0 {
		p.ShelfConstrainedBonus = 1.0
	}
	if p.HighCapacityBonus <= 0 {
		p.HighCapacityBonus = 1.0
	}
	return p
}

// MaxContractDuration returns the server's max contract duration cap in ticks:
// max(1, min(playingTicks, floor(playingTicks * maxContractDurationFraction))).
func (p Params) MaxContractDuration() int {
	p = p.Normalized()
	capTicks := int(math.Floor(float64(p.PlayingTicks) * p.MaxContractDurationFraction))
	if capTicks > p.PlayingTicks {
		capTicks = p.PlayingTicks
	}
	if capTicks < 1 {
		capTicks = 1
	}
	return capTicks
}

// OutpostValuation summarizes the expected economics of owning and operating one outpost.
type OutpostValuation struct {
	OutpostID            int64
	OutpostName          string
	Owner                string
	Zones                []string
	ZonesEstimated       bool // true when zones are not yet revealed and demand is estimated from map population + shelf capacity
	ShelfCapacity        int
	ExpectedCustomers    float64
	MaxDemandPerTick     float64
	ReservationPrice     float64
	WholesaleUnitCost    float64
	EffectiveUnitCost    float64
	ContractDuration     int
	OptimalPrice         int64
	ExpectedUnitsPerTick float64
	ShelfConstrained     bool
	ProfitPerTick        float64
	SellingTicks         int
	GrossLifetimeProfit  float64
	RiskAdjustedProfit   float64
	WorkingCapitalNeeded int64
	BreakEvenBid         int64
	MaxProfitableBid     int64
}

// BidEvaluation answers whether buying an outpost at ProposedBid is profitable and affordable.
type BidEvaluation struct {
	OutpostName            string
	ProposedBid            int64
	Profitable             bool
	RecommendedMaxBid      int64
	ExpectedNetProfit      int64 // RiskAdjustedProfit - ProposedBid
	RequiredWorkingCapital int64 // Working capital needed across already-owned stores + this outpost
	RemainingCashAfterBid  int64
	Reason                 string
	Valuation              OutpostValuation
}

// Estimator computes outpost valuations and bid profitability against a world.Snapshot.
type Estimator struct {
	params Params
}

// NewEstimator creates an Estimator with the given economic parameters.
func NewEstimator(params Params) *Estimator {
	return &Estimator{params: params.Normalized()}
}

// Params returns the normalized parameters used by this Estimator.
func (e *Estimator) Params() Params { return e.params }

// EstimateWholesaleCost estimates the marginal supplier pricePerUnit required to serve
// aggregate equilibrium market demand across the map.
func (e *Estimator) EstimateWholesaleCost(snap world.Snapshot) float64 {
	if len(snap.Supply.Suppliers) == 0 {
		return 0
	}

	totalPop := 0
	for _, z := range snap.ZonesByName {
		totalPop += z.Population
	}
	// At unconstrained optimal pricing, equilibrium volume is roughly 35% of max demand.
	estMarketDemand := float64(totalPop) * e.params.DemandPerCustomer * 0.35
	if estMarketDemand <= 0 {
		return float64(snap.Supply.MinPrice)
	}

	// Suppliers in snap.Supply.Suppliers are sorted by PricePerUnit ascending.
	cumCap := 0.0
	for _, sup := range snap.Supply.Suppliers {
		cumCap += float64(sup.CapacityPerTick)
		if cumCap >= estMarketDemand {
			return float64(sup.PricePerUnit)
		}
	}
	// Supply is tighter than aggregate demand: expect competition near the highest listed price.
	return float64(snap.Supply.MaxPrice)
}

// ValueOutpost calculates the expected lifetime profit and recommended bid ceiling for one outpost.
func (e *Estimator) ValueOutpost(snap world.Snapshot, outpostName string) (OutpostValuation, bool) {
	outpost, ok := snap.OutpostsByName[outpostName]
	if !ok {
		return OutpostValuation{}, false
	}

	val := e.valueOutpostCore(snap, outpost)

	// Factor in current cash balance, remaining slots, and working capital already committed to owned outposts.
	existingWC := e.existingWorkingCapital(snap, outpost.Name)
	val.MaxProfitableBid = e.computeMaxBid(snap, val, snap.Balance, existingWC)
	return val, true
}

// RankOutposts values every outpost in the snapshot and returns them sorted from most to least profitable.
func (e *Estimator) RankOutposts(snap world.Snapshot) []OutpostValuation {
	existingWC := e.existingWorkingCapital(snap, "")
	results := make([]OutpostValuation, 0, len(snap.OutpostsByName))
	for _, outpost := range snap.OutpostsByName {
		val := e.valueOutpostCore(snap, outpost)
		wcWithoutSelf := existingWC
		if outpost.Owner == snap.TeamName {
			wcWithoutSelf -= val.WorkingCapitalNeeded
			if wcWithoutSelf < 0 {
				wcWithoutSelf = 0
			}
		}
		val.MaxProfitableBid = e.computeMaxBid(snap, val, snap.Balance, wcWithoutSelf)
		results = append(results, val)
	}

	sort.Slice(results, func(i, j int) bool {
		if results[i].RiskAdjustedProfit != results[j].RiskAdjustedProfit {
			return results[i].RiskAdjustedProfit > results[j].RiskAdjustedProfit
		}
		if results[i].GrossLifetimeProfit != results[j].GrossLifetimeProfit {
			return results[i].GrossLifetimeProfit > results[j].GrossLifetimeProfit
		}
		return results[i].OutpostName < results[j].OutpostName
	})
	return results
}

// EvaluateBid determines whether buying outpostName at proposedBid is profitable and financially viable.
func (e *Estimator) EvaluateBid(snap world.Snapshot, outpostName string, proposedBid int64) BidEvaluation {
	val, ok := e.ValueOutpost(snap, outpostName)
	if !ok {
		return BidEvaluation{
			OutpostName: outpostName,
			ProposedBid: proposedBid,
			Profitable:  false,
			Reason:      fmt.Sprintf("outpost %q not found in map", outpostName),
		}
	}

	existingWC := e.existingWorkingCapital(snap, outpostName)
	requiredWC := e.requiredWorkingCapital(snap, existingWC, val.WorkingCapitalNeeded)
	remainingCash := snap.Balance - proposedBid
	netProfit := int64(math.Floor(val.RiskAdjustedProfit)) - proposedBid
	maxBid := val.MaxProfitableBid

	eval := BidEvaluation{
		OutpostName:            outpostName,
		ProposedBid:            proposedBid,
		RecommendedMaxBid:      maxBid,
		ExpectedNetProfit:      netProfit,
		RequiredWorkingCapital: requiredWC,
		RemainingCashAfterBid:  remainingCash,
		Valuation:              val,
	}

	if val.Owner != "" && val.Owner != snap.TeamName {
		eval.Reason = fmt.Sprintf("already owned by %s", val.Owner)
		return eval
	}

	maxStores := snap.AuctionSettings.MaxStoresPerTeam
	if maxStores > 0 && snap.OwnedCount() >= maxStores {
		eval.Reason = fmt.Sprintf("store ownership limit reached (%d/%d)", snap.OwnedCount(), maxStores)
		return eval
	}

	minBid := snap.AuctionSettings.MinBid
	if minBid <= 0 {
		minBid = 1
	}
	if proposedBid < minBid {
		eval.Reason = fmt.Sprintf("proposed bid %d is below minBid %d", proposedBid, minBid)
		return eval
	}
	if snap.AuctionSettings.MaxBid > 0 && proposedBid > snap.AuctionSettings.MaxBid {
		eval.Reason = fmt.Sprintf("proposed bid %d exceeds maxBid %d", proposedBid, snap.AuctionSettings.MaxBid)
		return eval
	}
	if proposedBid > snap.Balance {
		eval.Reason = fmt.Sprintf("insufficient cash: balance %d < bid %d", snap.Balance, proposedBid)
		return eval
	}
	if val.RiskAdjustedProfit <= 0 {
		eval.Reason = "no positive operating profit (missing zones, capacity, or margin)"
		return eval
	}
	if remainingCash < requiredWC {
		eval.Reason = fmt.Sprintf("insufficient working capital after bid: cash left %d < required reserve %d (max bid %d)",
			remainingCash, requiredWC, maxBid)
		return eval
	}
	if proposedBid > maxBid {
		eval.Reason = fmt.Sprintf("exceeds disciplined max bid %d (bid %d, risk-adj profit %.0f, est net %d)",
			maxBid, proposedBid, val.RiskAdjustedProfit, netProfit)
		return eval
	}
	if netProfit < e.params.MinTargetProfit {
		eval.Reason = fmt.Sprintf("unprofitable: bid %d leaves est net %d (risk-adj profit %.0f, max bid %d)",
			proposedBid, netProfit, val.RiskAdjustedProfit, maxBid)
		return eval
	}

	eval.Profitable = true
	eval.Reason = fmt.Sprintf("profitable: est net +%d (risk-adj profit %.0f, max bid %d, reserve %d)",
		netProfit, val.RiskAdjustedProfit, maxBid, requiredWC)
	return eval
}

func (e *Estimator) valueOutpostCore(snap world.Snapshot, outpost world.Outpost) OutpostValuation {
	duration := e.params.MaxContractDuration()
	reservationPrice := e.params.DemandElasticityK * snap.Supply.AvgWholesale
	wholesaleCost := e.EstimateWholesaleCost(snap)

	var effectiveCost float64
	if duration >= 2 {
		// Contracts prepay duration ticks and deliver on duration-1 ticks due to 1-tick activation lag.
		effectiveCost = wholesaleCost * float64(duration) / float64(duration-1)
	}

	sellingTicks := e.params.PlayingTicks - e.params.FirstDeliveryLagTicks
	if sellingTicks < 0 {
		sellingTicks = 0
	}

	val := OutpostValuation{
		OutpostID:         outpost.ID,
		OutpostName:       outpost.Name,
		Owner:             outpost.Owner,
		Zones:             append([]string(nil), outpost.Zones...),
		ShelfCapacity:     outpost.ShelfCapacity,
		ReservationPrice:  reservationPrice,
		WholesaleUnitCost: wholesaleCost,
		EffectiveUnitCost: effectiveCost,
		ContractDuration:  duration,
		SellingTicks:      sellingTicks,
	}

	if reservationPrice <= 0 || duration < 2 || effectiveCost >= reservationPrice {
		return val
	}

	var customers float64
	if len(outpost.Zones) > 0 {
		customers = e.expectedCustomers(snap, outpost)
	} else {
		val.ZonesEstimated = true
		customers = e.estimatedCustomersWithoutZones(snap, outpost)
	}
	maxDemand := customers * e.params.DemandPerCustomer
	val.ExpectedCustomers = customers
	val.MaxDemandPerTick = maxDemand
	if maxDemand <= 0 {
		return val
	}

	// Unconstrained profit-maximizing price: p* = (R + c_eff) / 2.
	pStar := (reservationPrice + effectiveCost) / 2.0
	qStar := maxDemand * math.Max(0, 1.0-pStar/reservationPrice)

	priceFloat := pStar
	unitsPerTick := qStar

	// If shelf capacity is known and binds below Q*, raise price so willing demand equals ShelfCapacity.
	if outpost.ShelfCapacity > 0 && qStar > float64(outpost.ShelfCapacity) {
		val.ShelfConstrained = true
		unitsPerTick = float64(outpost.ShelfCapacity)
		priceFloat = reservationPrice * (1.0 - unitsPerTick/maxDemand)
	}

	optPrice := int64(math.Round(priceFloat))
	if optPrice < 1 {
		optPrice = 1
	}
	if float64(optPrice) >= reservationPrice {
		optPrice = int64(math.Floor(reservationPrice)) - 1
	}
	if optPrice < 1 {
		return val
	}

	// Recompute exact willing demand & profit at the rounded integer selling price.
	willingAtPrice := maxDemand * math.Max(0, 1.0-float64(optPrice)/reservationPrice)
	if outpost.ShelfCapacity > 0 && willingAtPrice > float64(outpost.ShelfCapacity) {
		willingAtPrice = float64(outpost.ShelfCapacity)
	}

	marginPerUnit := float64(optPrice) - effectiveCost
	if marginPerUnit <= 0 || willingAtPrice <= 0 {
		return val
	}

	profitPerTick := willingAtPrice * marginPerUnit
	grossLifetime := profitPerTick * float64(sellingTicks)
	riskAdjusted := grossLifetime * e.params.MarginDiscount * e.strategicPreferenceMultiplier(snap, outpost, val.ShelfConstrained)

	// Working capital to prepay one initial contract cycle at wholesaleCost before sales revenue arrives.
	// When exact playingTicks is unknown, cap the cycle length at the standard 5-tick contract window
	// so longer valuation horizons (e.g. longterm's 75 ticks) don't over-reserve cash.
	wcDuration := duration
	if !e.params.KnownPlayingTicks && wcDuration > 5 {
		wcDuration = 5
	}
	wc := int64(math.Ceil(wholesaleCost * willingAtPrice * float64(wcDuration) * e.params.WorkingCapitalMultiplier))
	if wc < 0 {
		wc = 0
	}

	val.OptimalPrice = optPrice
	val.ExpectedUnitsPerTick = willingAtPrice
	val.ProfitPerTick = profitPerTick
	val.GrossLifetimeProfit = grossLifetime
	val.RiskAdjustedProfit = riskAdjusted
	val.WorkingCapitalNeeded = wc
	val.BreakEvenBid = int64(math.Floor(grossLifetime))
	return val
}

func (e *Estimator) expectedCustomers(snap world.Snapshot, outpost world.Outpost) float64 {
	// Check whether we know the full store-zone graph (from GET /game/map or zone-stats)
	// or only partial links discovered incrementally from AuctionEvents.
	fullGraph := hasFullZoneGraph(snap)
	fallbackStoresPerZone := 1.0
	if len(snap.ZonesByName) > 0 && len(snap.OutpostsByName) > 0 {
		// Multi-zone outposts appear in multiple zones, so real per-zone store counts exceed
		// totalStores / totalZones by ~20% on typical maps.
		rawRatio := float64(len(snap.OutpostsByName)) / float64(len(snap.ZonesByName))
		if len(snap.ZonesByName) >= 2 && len(snap.OutpostsByName) > len(snap.ZonesByName) {
			fallbackStoresPerZone = math.Min(float64(len(snap.OutpostsByName)), rawRatio*1.2)
		} else {
			fallbackStoresPerZone = math.Max(1.0, rawRatio)
		}
	}

	// Compute mean zone population so high-value zones assume stronger rival demand.
	avgZonePop := 0.0
	if len(snap.ZonesByName) > 0 {
		for _, z := range snap.ZonesByName {
			avgZonePop += float64(z.Population)
		}
		avgZonePop /= float64(len(snap.ZonesByName))
	}

	// Expected fraction of other unclosed stores across the map that will end up owned,
	// using live remaining rival slots as competitors fill their store caps.
	baseOccupancy := remainingOccupancyRatio(snap, outpost.Name)
	activeRivals := snap.ActiveCompetitorCount()

	totalCustomers := 0.0
	for _, zoneName := range outpost.Zones {
		zone, ok := snap.ZonesByName[zoneName]
		if !ok || zone.Population <= 0 {
			continue
		}

		// Prime zones (above-average population) attract rivals first, so don't assume
		// low map-wide occupancy will leave prime-zone competitors unowned.
		zoneOccupancy := baseOccupancy
		if activeRivals > 0 && avgZonePop > 0 && float64(zone.Population) >= avgZonePop && zoneOccupancy < 0.85 {
			zoneOccupancy = 0.85
		}

		expectedCompetitors := 1.0 // this outpost itself
		if fullGraph {
			for _, peerName := range zone.StoreNames {
				if peerName == outpost.Name {
					continue
				}
				peer, exists := snap.OutpostsByName[peerName]
				if !exists {
					expectedCompetitors += zoneOccupancy
					continue
				}
				if peer.Owner != "" {
					expectedCompetitors += 1.0
				} else if peer.AuctionClosed {
					// Closed with NO_BIDS / NO_WINNER: permanently unowned, attracts 0 customers.
					continue
				} else {
					expectedCompetitors += zoneOccupancy
				}
			}
		} else {
			knownPeers := float64(len(zone.StoreNames))
			estTotalInZone := math.Max(knownPeers, fallbackStoresPerZone)
			expectedCompetitors = 1.0 + math.Max(0, estTotalInZone-1.0)*zoneOccupancy
		}

		if expectedCompetitors < 1.0 {
			expectedCompetitors = 1.0
		}
		totalCustomers += float64(zone.Population) / expectedCompetitors
	}

	return totalCustomers
}

// estimatedCustomersWithoutZones computes a map-derived customer proxy for an outpost whose
// zone memberships are not yet revealed (e.g. before its auction round opens on a map without
// renderer geometry). It maps the outpost's shelf capacity percentile onto the actual map's
// zone population distribution and adjusts for expected store occupancy.
func (e *Estimator) estimatedCustomersWithoutZones(snap world.Snapshot, outpost world.Outpost) float64 {
	numZones := len(snap.ZonesByName)
	numStores := len(snap.OutpostsByName)
	if numZones == 0 || numStores == 0 {
		return 0
	}

	zonePops := make([]float64, 0, numZones)
	totalPop := 0.0
	for _, z := range snap.ZonesByName {
		if z.Population > 0 {
			zonePops = append(zonePops, float64(z.Population))
			totalPop += float64(z.Population)
		}
	}
	if len(zonePops) == 0 || totalPop <= 0 {
		return 0
	}
	sort.Float64s(zonePops)

	rawRatio := float64(numStores) / float64(numZones)
	avgStoresPerZone := math.Max(1.0, rawRatio)
	if numZones >= 2 && numStores > numZones {
		avgStoresPerZone = math.Min(float64(numStores), rawRatio*1.2)
	}
	avgZonePop := totalPop / float64(len(zonePops))

	// Interpolate expected zone population from the outpost's relative shelf capacity
	// within the map's [minCap, maxCap] range (map generators scale shelfCapacity with zone size).
	estZonePop := avgZonePop
	if outpost.ShelfCapacity > 0 {
		minCap, maxCap := outpost.ShelfCapacity, outpost.ShelfCapacity
		for _, o := range snap.OutpostsByName {
			if o.ShelfCapacity <= 0 {
				continue
			}
			if o.ShelfCapacity < minCap {
				minCap = o.ShelfCapacity
			}
			if o.ShelfCapacity > maxCap {
				maxCap = o.ShelfCapacity
			}
		}
		if maxCap > minCap {
			frac := float64(outpost.ShelfCapacity-minCap) / float64(maxCap-minCap)
			idxFloat := frac * float64(len(zonePops)-1)
			lo := int(math.Floor(idxFloat))
			hi := int(math.Ceil(idxFloat))
			w := idxFloat - float64(lo)
			estZonePop = zonePops[lo]*(1-w) + zonePops[hi]*w
		}
	}

	occupancyRatio := remainingOccupancyRatio(snap, outpost.Name)
	if snap.ActiveCompetitorCount() > 0 && estZonePop >= avgZonePop && occupancyRatio < 0.85 {
		occupancyRatio = 0.85
	}
	expectedCompetitors := 1.0 + math.Max(0, avgStoresPerZone-1.0)*occupancyRatio

	return estZonePop / expectedCompetitors
}

// remainingOccupancyRatio estimates the fraction of other still-unclosed outposts on the map
// that will end up owned, accounting for rivals who have already filled their store caps.
func remainingOccupancyRatio(snap world.Snapshot, targetOutpost string) float64 {
	if snap.ParticipantCount <= 0 || snap.AuctionSettings.MaxStoresPerTeam <= 0 || len(snap.OutpostsByName) == 0 {
		return 1.0
	}

	unclosedOthers := 0
	for name, o := range snap.OutpostsByName {
		if name == targetOutpost {
			continue
		}
		if !o.AuctionClosed && o.Owner == "" {
			unclosedOthers++
		}
	}
	if unclosedOthers == 0 {
		return 0
	}

	ourSlotsLeft := snap.AuctionSettings.MaxStoresPerTeam - snap.OwnedCount()
	if ourSlotsLeft < 0 {
		ourSlotsLeft = 0
	}
	// Reserve 1 of our slots for targetOutpost itself; remaining slots compete for unclosedOthers.
	otherSlots := snap.RemainingRivalSlots()
	if ourSlotsLeft > 1 {
		otherSlots += ourSlotsLeft - 1
	}
	if otherSlots <= 0 {
		return 0
	}
	ratio := float64(otherSlots) / float64(unclosedOthers)
	if ratio > 1.0 {
		return 1.0
	}
	return ratio
}

func (e *Estimator) existingWorkingCapital(snap world.Snapshot, excludeOutpost string) int64 {
	var total int64
	for _, owned := range snap.OwnedOutposts() {
		if owned.Name == excludeOutpost {
			continue
		}
		val := e.valueOutpostCore(snap, owned)
		total += val.WorkingCapitalNeeded
	}
	return total
}

// requiredWorkingCapital returns the total cash reserve to protect after buying a candidate store.
// It preserves full initial-cycle funding for owned + candidate stores, capped at
// MaxWorkingCapitalBalanceFraction of StartingBalance so high-volume/high-wholesale maps never lock
// a team out of buying a 2nd outpost while still guaranteeing substantial Tick-0 cash against bankruptcy.
func (e *Estimator) requiredWorkingCapital(snap world.Snapshot, existingWC, candidateWC int64) int64 {
	raw := existingWC + candidateWC
	if raw <= 0 {
		return 0
	}
	baseBalance := snap.AuctionSettings.StartingBalance
	if baseBalance <= 0 {
		baseBalance = snap.Balance
	}
	if baseBalance <= 0 {
		return raw
	}
	capWC := int64(math.Floor(float64(baseBalance) * e.params.MaxWorkingCapitalBalanceFraction))
	if capWC > 0 && raw > capWC {
		return capWC
	}
	return raw
}

func (e *Estimator) computeMaxBid(snap world.Snapshot, val OutpostValuation, balance, existingWC int64) int64 {
	// 1. ROI cap: never bid more than MaxBidProfitShare of realistic operating profit
	//    (default 50% -> guarantees strong positive net-worth gain per store won).
	roiCap := int64(math.Floor(val.RiskAdjustedProfit * e.params.MaxBidProfitShare))
	netCap := int64(math.Floor(val.RiskAdjustedProfit)) - e.params.MinTargetProfit
	profitCap := roiCap
	if netCap < profitCap {
		profitCap = netCap
	}
	if profitCap <= 0 {
		return 0
	}
	if balance <= 0 {
		return profitCap
	}

	// 2. Working-capital cap: always preserve enough cash for initial contract cycles.
	requiredWC := e.requiredWorkingCapital(snap, existingWC, val.WorkingCapitalNeeded)
	cashCap := balance - requiredWC
	if cashCap <= 0 {
		return 0
	}

	// 3. Per-slot balance cap: never blow most of the team's starting cash on a single outpost
	//    (prevents winner's curse and leaves budget for remaining store slots).
	slotsLeft := snap.AuctionSettings.MaxStoresPerTeam - snap.OwnedCount()
	balFrac := e.params.MaxBidBalanceFraction
	if slotsLeft <= 1 {
		// Allow slightly more flexibility on our final store slot (up to balFrac + 0.10, capped at 0.55).
		balFrac = math.Min(0.55, balFrac+0.10)
	}
	balanceCap := int64(math.Floor(float64(balance) * balFrac))

	maxBid := profitCap
	if cashCap < maxBid {
		maxBid = cashCap
	}
	if balanceCap < maxBid {
		maxBid = balanceCap
	}
	if snap.AuctionSettings.MaxBid > 0 && snap.AuctionSettings.MaxBid < maxBid {
		maxBid = snap.AuctionSettings.MaxBid
	}
	if maxBid < 0 {
		return 0
	}
	return maxBid
}

func (e *Estimator) strategicPreferenceMultiplier(snap world.Snapshot, outpost world.Outpost, shelfConstrained bool) float64 {
	mult := 1.0
	if shelfConstrained && e.params.ShelfConstrainedBonus != 1.0 {
		mult *= e.params.ShelfConstrainedBonus
	} else if !shelfConstrained && outpost.ShelfCapacity > 0 && e.params.HighCapacityBonus != 1.0 {
		mult *= e.params.HighCapacityBonus
	}
	if len(outpost.Zones) >= 2 && e.params.MultiZoneBonus != 1.0 {
		mult *= e.params.MultiZoneBonus
	}
	if len(outpost.Zones) == 0 {
		return mult
	}

	hasLowCompZone := false
	allCrowded := true
	sharesOwnZone := false
	for _, zName := range outpost.Zones {
		z, ok := snap.ZonesByName[zName]
		if !ok {
			allCrowded = false
			continue
		}
		activeStoresInZone := 0
		for _, peerName := range z.StoreNames {
			peer, exists := snap.OutpostsByName[peerName]
			if !exists {
				activeStoresInZone++
				continue
			}
			if peer.Owner == snap.TeamName && peerName != outpost.Name && snap.TeamName != "" {
				sharesOwnZone = true
			}
			if peer.Owner != "" || !peer.AuctionClosed {
				activeStoresInZone++
			}
		}
		if activeStoresInZone > 0 && activeStoresInZone <= 2 {
			hasLowCompZone = true
		}
		if activeStoresInZone < 4 {
			allCrowded = false
		}
	}

	if sharesOwnZone && e.params.OwnZoneSynergy != 1.0 {
		mult *= e.params.OwnZoneSynergy
	}
	if hasLowCompZone && e.params.LowCompetitionBonus != 1.0 {
		mult *= e.params.LowCompetitionBonus
	} else if allCrowded && e.params.CrowdedZonePenalty != 1.0 {
		mult *= e.params.CrowdedZonePenalty
	}
	return mult
}

func hasFullZoneGraph(snap world.Snapshot) bool {
	if len(snap.ZonesByName) == 0 || len(snap.OutpostsByName) == 0 {
		return false
	}
	linkedOutposts := 0
	for _, o := range snap.OutpostsByName {
		if len(o.Zones) > 0 {
			linkedOutposts++
		}
	}
	return linkedOutposts == len(snap.OutpostsByName)
}
