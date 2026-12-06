package strategy

import (
	"context"
	"log/slog"
	"math"

	"github.com/hackathon/playbot/internal/client"
	"github.com/hackathon/playbot/internal/game"
)

// handlePricing implements A2: Discrete Exact-Lookahead Best-Response Pricing J_t(p).
// For each owned store, scans every integer p in [1, ceil(P_res)] using exact server
// Math.round + Hamilton allocateStock + fulfillment/price rating formulas, maximizing:
//
//	J_t(p) = (p - c_opp) * Q_i(p) + V_{r,i}(t) * (clamp(r_i + \Delta r_i(p)) - r_i)
//
// Naturally handles:
// - Zero-stock shield (p = ceil(P_res), or 1_000_000 if publicStoreVisibility)
// - Market-clearing under scarce stock
// - Monopoly zones (V_r = 0 when we own all stores in zone)
// - Final-tick c_min floor (at ticksLeft <= 1, c_opp = c_min and V_r = 0 — never dumps!)
func (s *ExactStrategy) handlePricing(ctx context.Context, snap game.Snapshot) {
	gp := s.gameParams()
	T := s.effectivePlayingTicks(snap.Tick)
	ticksLeft := max(int64(0), T-snap.Tick) // At tick T-1, ticksLeft == 1 (pricing for final tick T)

	avgCost := avgSupplierPrice(snap.Suppliers)
	cMin := float64(minSupplierPrice(snap.Suppliers))
	pRes := gp.DemandElasticityK * avgCost
	maxP := int64(math.Ceil(pRes))
	if maxP < 2 {
		maxP = 2
	}

	sku := s.primarySKU(snap.Suppliers)
	clear(s.mpcOrderQty)
	clear(s.mpcOrderValid)

	for _, ms := range snap.MyStores {
		// Exact stock available for shopping on tick t+1:
		// step 2 (deliveries) happens before step 5 (shopping) on tick t+1.
		activeDeliv := s.activeDeliveryAt(snap.Contracts, ms.StoreId, snap.Tick+1)
		stockNext := ms.UsedShelfSpace + activeDeliv
		if ms.ShelfCapacity > 0 && stockNext > ms.ShelfCapacity {
			stockNext = ms.ShelfCapacity
		}

		zones := buildStoreZoneContexts(snap, ms.StoreId, ms.Rating, gp, s.opp)

		// M3 Rolling-Horizon MPC (H = min(8, L) ticks): jointly optimizes (p_t, q_t)
		// across the next 8 ticks when ticksLeft >= 2.
		if ticksLeft >= 2 && len(zones) > 0 {
			cOpp := s.replacementUnitCost(snap, ms.StoreId)
			if plan := s.solveStoreMPC(snap, ms, zones, ticksLeft, pRes, cMin, cOpp, gp); plan.Valid {
				s.setPriceIfChanged(ctx, ms.StoreId, sku, plan.BestPrice)
				s.predDemanded[ms.StoreId] = plan.PredDemanded
				s.predSold[ms.StoreId] = plan.PredSold
				s.mpcOrderQty[ms.StoreId] = plan.BestOrderQty
				s.mpcOrderValid[ms.StoreId] = true
				continue
			}
		}

		// Zero-stock shield: 0 willing demand => 0 stockout rating penalty!
		if stockNext <= 0 {
			shield := maxP
			if snap.PublicStoreVisible {
				shield = 1_000_000
			}
			s.setPriceIfChanged(ctx, ms.StoreId, sku, shield)
			s.predDemanded[ms.StoreId] = 0
			s.predSold[ms.StoreId] = 0
			continue
		}

		if len(zones) == 0 {
			continue
		}

		// Opportunity cost of selling 1 unit on tick t+1.
		cOpp := s.replacementUnitCost(snap, ms.StoreId)
		vRating := s.shadowValueOfRating(snap, ms, zones, ticksLeft, pRes, cOpp, gp)
		if ticksLeft <= 1 {
			// Final tick theorem: unsold stock is scored at cMin, and rating has 0 future value!
			cOpp = cMin
			vRating = 0
		}

		bestP := maxP
		bestObj := -1e18
		bestDemanded := 0
		bestSold := 0

		// Anti-price-war profitability floor: never let a kamikaze undercutter drag us below
		// marginal cost (unless we are on the final tick where floor is cMin+1).
		minP := int64(math.Ceil(cMin)) + 1
		if ticksLeft > 1 && vRating > 0 {
			pStar := (pRes + cOpp) / 2.0
			if pStar > cOpp+2 {
				warFloor := int64(math.Floor(cOpp + 0.25*(pStar-cOpp)))
				if warFloor > minP {
					minP = warFloor
				}
			}
		}
		if minP >= maxP {
			minP = 1
		}

		for p := minP; p <= maxP; p++ {
			demanded, sold, deltaR, _ := SimulateStoreTickExact(zones, stockNext, p, pRes, gp)
			newR := clampFloat64(ms.Rating+deltaR, defaultMinRating, defaultMaxRating)
			obj := (float64(p)-cOpp)*float64(sold) + vRating*(newR-ms.Rating)
			if obj > bestObj {
				bestObj = obj
				bestP = p
				bestDemanded = demanded
				bestSold = sold
			}
		}

		s.setPriceIfChanged(ctx, ms.StoreId, sku, bestP)
		s.predDemanded[ms.StoreId] = bestDemanded
		s.predSold[ms.StoreId] = bestSold
	}
}

// setInitialAuctionPrices sets a safe optimal price right after winning a store in AUCTION
// (or before Tick 1 shopping). Note: at Tick 1 we have 0 stock, so setting the zero-stock
// shield price guarantees 0 stockout penalty on Tick 1!
func (s *ExactStrategy) ensureInitialAuctionPrices(ctx context.Context, snap game.Snapshot) {
	gp := s.gameParams()
	avgCost := avgSupplierPrice(snap.Suppliers)
	pRes := gp.DemandElasticityK * avgCost
	shield := int64(math.Ceil(pRes))
	if snap.PublicStoreVisible {
		shield = 1_000_000
	}
	sku := s.primarySKU(snap.Suppliers)
	for id, ws := range snap.WorldStores {
		if ws.Owner == snap.TeamName {
			if _, ok := s.lastPrice[id]; !ok {
				s.setPriceIfChanged(ctx, id, sku, shield)
			}
		}
	}
}

// shadowValueOfRating computes V_{r,i}(t): exact marginal Net Worth value of +1.0 rating
// on store i over remaining ticks, accounting for self-cannibalization, shelf caps, and monopoly zones.
func (s *ExactStrategy) shadowValueOfRating(
	snap game.Snapshot,
	ms client.StoreState,
	zones []zoneContext,
	ticksLeft int64,
	pRes float64,
	cEff float64,
	gp GameParams,
) float64 {
	if ticksLeft <= 1 || ms.Rating >= defaultMaxRating-1e-6 {
		return 0
	}
	pStar := (pRes + cEff) / 2.0
	if pStar <= cEff || pStar >= pRes {
		return 0
	}

	// Check if store is already shelf-capped at pStar (extra customers can't be served!).
	var totalWillingAtStar float64
	for _, z := range zones {
		totalWillingAtStar += float64(z.DemandPool) * math.Max(0, 1.0-pStar/pRes)
	}
	if ms.ShelfCapacity > 0 && totalWillingAtStar >= float64(ms.ShelfCapacity)*0.98 {
		return 0
	}

	tauEff := math.Min(float64(ticksLeft-1), s.params.RatingShadowHorizon)
	if tauEff <= 0 {
		return 0
	}

	var perTickGain float64
	for _, z := range zones {
		// Never discount to farm rating in a zone we monopolize (R_{-i,z} == 0)!
		if z.IsMonopoly || z.RivalRating <= 1e-9 || z.TotalRating <= 1e-9 {
			continue
		}
		// \partial C_{Ours,z} / \partial r_i = Pop_z * R_{-i,z} / R_z^2
		dCustomers := float64(z.Population) * z.RivalRating / (z.TotalRating * z.TotalRating)
		dDemand := dCustomers * gp.DemandPerCustomer * (1.0 - pStar/pRes)
		perTickGain += dDemand * (pStar - cEff)
	}
	return s.params.RatingShadowScale * tauEff * perTickGain
}

// replacementUnitCost estimates the marginal wholesale unit cost of replacing 1 unit of stock.
func (s *ExactStrategy) replacementUnitCost(snap game.Snapshot, storeId int64) float64 {
	gp := s.gameParams()
	dMax := s.effectiveMaxDuration(gp)
	lagMult := float64(dMax) / math.Max(1.0, float64(dMax-1))

	// Prefer weighted average cost of active contracts for this store if any.
	var num, den float64
	for _, c := range snap.Contracts {
		if c.StoreId == storeId && c.Status == "ACTIVE" {
			num += float64(c.OfferedPrice) * float64(c.QuantityPerTick)
			den += float64(c.QuantityPerTick)
		}
	}
	if den > 0 {
		return (num / den) * lagMult
	}

	// Otherwise cheapest supplier with free capacity, or cheapest clearing price.
	best := math.Inf(1)
	for _, sup := range snap.Suppliers {
		cp := float64(s.opp.ClearingPrice(sup, sup.PricePerUnit*3))
		if cp < best {
			best = cp
		}
	}
	if math.IsInf(best, 1) {
		return float64(minSupplierPrice(snap.Suppliers)) * lagMult
	}
	return best * lagMult
}

func (s *ExactStrategy) activeDeliveryAt(contracts []client.ContractState, storeId int64, targetTick int64) int {
	total := 0
	for _, c := range contracts {
		if c.StoreId != storeId || c.Status != "ACTIVE" {
			continue
		}
		// Active contracts deliver on tick <= endTick (processDeliveries runs before expireContracts).
		if targetTick <= c.EndTick {
			total += c.QuantityPerTick
		}
	}
	return total
}

func (s *ExactStrategy) setPriceIfChanged(ctx context.Context, storeId int64, sku skuKey, price int64) {
	if prev, ok := s.lastPrice[storeId]; ok && prev == price {
		return
	}
	err := s.client.SetPricing(ctx, storeId, client.PricingRequest{
		ProductCategory: sku.Category,
		QualityTier:     sku.Tier,
		Price:           price,
	})
	if err != nil {
		slog.Debug("exact set pricing failed", "storeId", storeId, "price", price, "err", err)
		return
	}
	s.lastPrice[storeId] = price
}
