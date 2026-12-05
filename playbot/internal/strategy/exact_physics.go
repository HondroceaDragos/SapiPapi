package strategy

import (
	"math"
	"sort"

	"github.com/hackathon/playbot/internal/client"
	"github.com/hackathon/playbot/internal/game"
)

const (
	defaultMinRating     = 1.0
	defaultMaxRating     = 5.0
	defaultInitialRating = 3.0
)

// javaRound matches Java's Math.round(double) = (long) Math.floor(x + 0.5).
func javaRound(x float64) int {
	return int(math.Floor(x + 0.5))
}

func clampFloat64(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clampInt64Range(v, lo, hi int64) int64 {
	if hi < lo {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// AllocateStock matches SimulationEngine.allocateStock(int stock, int[] demand):
// proportional whole-unit shares; leftover units go to largest remainders,
// ties broken by lowest index (zones must be pre-sorted by zoneId ASC).
func AllocateStock(stock int, demand []int) []int {
	n := len(demand)
	allocated := make([]int, n)
	var totalDemand int64
	for _, q := range demand {
		totalDemand += int64(q)
	}
	if totalDemand == 0 || stock <= 0 {
		return allocated
	}
	available := stock
	if int64(available) > totalDemand {
		available = int(totalDemand)
	}
	leftover := available
	remainders := make([]int64, n)
	indices := make([]int, n)
	for i := 0; i < n; i++ {
		num := int64(available) * int64(demand[i])
		allocated[i] = int(num / totalDemand)
		leftover -= allocated[i]
		remainders[i] = num % totalDemand
		indices[i] = i
	}
	sort.Slice(indices, func(a, b int) bool {
		ia, ib := indices[a], indices[b]
		if remainders[ia] != remainders[ib] {
			return remainders[ia] > remainders[ib]
		}
		return ia < ib
	})
	for i := 0; i < leftover; i++ {
		allocated[indices[i]]++
	}
	return allocated
}

// ComputeFulfillmentDelta matches SimulationEngine.computeFulfillmentDelta.
func ComputeFulfillmentDelta(demanded, sold int, gp GameParams) float64 {
	if demanded <= 0 {
		return 0
	}
	fulfilled := float64(sold) / float64(demanded)
	if fulfilled >= gp.FulfillmentTarget {
		return (fulfilled - gp.FulfillmentTarget) * gp.FulfillmentRewardScale
	}
	return -(gp.FulfillmentTarget - fulfilled) * gp.StockoutPenaltyScale
}

// ContractRefund matches ContractRefundCalculator.calculate exactly (integer arithmetic).
func ContractRefund(offeredPrice int64, qty, durationTicks int, startTick *int64, endTick, currentTick int64, penaltyPercent int) int64 {
	if startTick == nullTickPtr && currentTick >= endTick {
		return 0
	}
	costPerTick := offeredPrice * int64(qty)
	originalCost := costPerTick * int64(durationTicks)
	remainingTicks := int64(durationTicks)
	if startTick != nil {
		elapsed := currentTick - *startTick
		remainingTicks = int64(durationTicks) - elapsed
		if remainingTicks < 0 {
			remainingTicks = 0
		}
	}
	remainingCost := costPerTick * remainingTicks
	penalty := (remainingCost/100)*int64(penaltyPercent) + ((remainingCost%100)*int64(penaltyPercent))/100
	refund := remainingCost - penalty
	if refund < 0 {
		return 0
	}
	if refund > originalCost {
		return originalCost
	}
	return refund
}

var nullTickPtr *int64 = nil

// zoneContext holds precomputed per-zone demand inputs for a store at the current tick.
type zoneContext struct {
	ZoneId           int64
	ZoneName         string
	Population       int
	DemandPool       int     // M_{i,z} = round(C_{i,z} * demandPerCustomer)
	TotalRating      float64 // R_z
	RivalRating      float64 // R_{-i,z} (excluding all our stores in zone)
	HasActiveRival   bool    // at least 1 non-stocked-out rival store in zone
	InferredAvgPrice float64 // \hat{\bar{p}}_z (0 if unknown or monopoly)
	IsMonopoly       bool    // we own all owned stores in this zone
}

// buildStoreZoneContexts gathers exact zone demand pools sorted by zoneId ASC
// (matching SimulationEngine.java line 412).
func buildStoreZoneContexts(snap game.Snapshot, storeId int64, rating float64, gp GameParams, opp *OpponentTracker) []zoneContext {
	var out []zoneContext
	for _, z := range snap.Zones {
		var ownedCount int
		var totalRating, rivalRating float64
		inZone := false
		hasActiveRival := false
		for _, st := range z.Stores {
			if st.StoreId == storeId {
				inZone = true
			}
			if st.OwnerTeam != "" {
				ownedCount++
				r := st.Rating
				if st.StoreId == storeId {
					r = rating
				}
				totalRating += r
				if st.OwnerTeam != snap.TeamName {
					rivalRating += r
					if opp == nil || !opp.IsRivalStockedOut(st.StoreId) {
						hasActiveRival = true
					}
				}
			}
		}
		if !inZone {
			continue
		}
		var customers int
		if totalRating > 0 {
			customers = javaRound(float64(z.Population) * rating / totalRating)
		} else if ownedCount > 0 {
			customers = z.Population / ownedCount
		}
		pool := javaRound(float64(customers) * gp.DemandPerCustomer)
		isMonopoly := rivalRating <= 1e-9

		var avgP float64
		if !isMonopoly && hasActiveRival && opp != nil {
			avgP = opp.InferredZonePrice(z.ZoneId)
		}
		// If publicStoreVisibility is enabled, blend/use observed rival prices (filtering out >= pRes shields,
		// stocked-out spoofers, and below-cost kamikaze prices, weighted by capacity * rating).
		if !isMonopoly && snap.PublicStoreVisible {
			if pubAvg := observedRivalAvgPrice(snap, z, storeId, gp, opp); pubAvg > 0 {
				avgP = pubAvg
			}
		}

		out = append(out, zoneContext{
			ZoneId:           z.ZoneId,
			ZoneName:         z.ZoneName,
			Population:       z.Population,
			DemandPool:       pool,
			TotalRating:      totalRating,
			RivalRating:      rivalRating,
			HasActiveRival:   hasActiveRival,
			InferredAvgPrice: avgP,
			IsMonopoly:       isMonopoly,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].ZoneId < out[j].ZoneId
	})
	return out
}

func observedRivalAvgPrice(snap game.Snapshot, z client.ZoneStat, myStoreId int64, gp GameParams, opp *OpponentTracker) float64 {
	avgCost := avgSupplierPrice(snap.Suppliers)
	minCost := float64(minSupplierPrice(snap.Suppliers))
	pRes := gp.DemandElasticityK * avgCost
	var weightedSum, weightTotal float64
	for _, st := range z.Stores {
		if st.StoreId == myStoreId || st.OwnerTeam == "" || st.OwnerTeam == snap.TeamName {
			continue
		}
		// Ignore stocked-out rivals (they cannot sell and may leave stale/spoof prices).
		if opp != nil && opp.IsRivalStockedOut(st.StoreId) {
			continue
		}
		ws, ok := snap.WorldStores[st.StoreId]
		if !ok || len(ws.Pricing) == 0 {
			continue
		}
		p := float64(ws.Pricing[0].Price)
		// Filter zero-stock shields (>= pRes) and below-cost kamikaze spoofing (< minCost).
		if p >= minCost && p < pRes {
			w := math.Max(0.5, st.Rating)
			if ws.ShelfCapacity > 0 {
				w *= math.Min(500.0, float64(ws.ShelfCapacity))
			}
			weightedSum += p * w
			weightTotal += w
		}
	}
	if weightTotal <= 0 {
		return 0
	}
	return weightedSum / weightTotal
}

func avgSupplierPrice(suppliers []client.Supplier) float64 {
	if len(suppliers) == 0 {
		return 20.0
	}
	var sum int64
	for _, s := range suppliers {
		sum += s.PricePerUnit
	}
	return float64(sum) / float64(len(suppliers))
}

func minSupplierPrice(suppliers []client.Supplier) int64 {
	if len(suppliers) == 0 {
		return 10
	}
	m := suppliers[0].PricePerUnit
	for _, s := range suppliers[1:] {
		if s.PricePerUnit < m {
			m = s.PricePerUnit
		}
	}
	return m
}

// SimulateStoreTickExact evaluates exact server physics for a single store at integer price p:
// returns total demanded, total sold, exact fulfillment + estimated price rating delta, and per-zone sold.
func SimulateStoreTickExact(zones []zoneContext, stock int, price int64, pRes float64, gp GameParams) (demanded int, sold int, deltaR float64, perZoneSold []int) {
	n := len(zones)
	if n == 0 {
		return 0, 0, 0, nil
	}
	frac := 1.0
	if pRes > 0 {
		frac = math.Max(0.0, 1.0-float64(price)/pRes)
	}
	demand := make([]int, n)
	for i, z := range zones {
		w := javaRound(float64(z.DemandPool) * frac)
		if w > z.DemandPool {
			w = z.DemandPool
		}
		demand[i] = w
		demanded += w
	}
	perZoneSold = AllocateStock(stock, demand)
	for _, q := range perZoneSold {
		sold += q
	}
	deltaFul := ComputeFulfillmentDelta(demanded, sold, gp)
	var deltaPrice float64
	if sold > 0 {
		for i, z := range zones {
			if perZoneSold[i] <= 0 || z.IsMonopoly || !z.HasActiveRival || z.InferredAvgPrice <= 0 {
				continue
			}
			// Estimate zone average price including our own sales volume vs rival volume.
			rivalShare := z.RivalRating / math.Max(1e-9, z.TotalRating)
			myShare := 1.0 - rivalShare
			zoneAvg := z.InferredAvgPrice
			if rivalShare > 0.01 && myShare > 0.01 {
				// InferredAvgPrice is the zone's sales-weighted average; adjust slightly for our candidate price.
				// Let rivalAvg ≈ zoneAvg (or slightly adjusted); zoneAvg(p) ≈ rivalShare*rivalAvg + myShare*p
				zoneAvg = rivalShare*z.InferredAvgPrice + myShare*float64(price)
			}
			if zoneAvg > 0 {
				diff := (zoneAvg - float64(price)) / zoneAvg
				weight := float64(perZoneSold[i]) / float64(sold)
				deltaPrice += weight * diff * gp.RatingDeltaScale
			}
		}
	}
	return demanded, sold, deltaFul + deltaPrice, perZoneSold
}
