package strategy

import (
	"math"
	"sort"

	"github.com/hackathon/playbot/internal/client"
	"github.com/hackathon/playbot/internal/game"
)

const mpcHorizonTicks = 8

// mpcPlan holds the jointly optimized first-step price and new-contract order rate
// produced by M3 (Rolling-Horizon MPC over H = min(8, L) ticks).
type mpcPlan struct {
	BestPrice    int64
	BestOrderQty int
	PredDemanded int
	PredSold     int
	Valid        bool
}

// solveStoreMPC jointly optimizes an H-tick (p_t, q) trajectory for a single store
// using exact server physics (SimulateStoreTickExact) and backward dynamic programming
// over inventory state s in [0, S_max].
//
// Captures:
//   - Multi-tick shelf-overflow avoidance (lowers p_{t+1} to clear room before large t+2 deliveries)
//   - Supply-cliff conservation (raises p_{t+1} when active contracts expire in 2..8 ticks)
//   - Coupled pricing + contracting on tight shelves (jointly selects optimal q and p_{t+1..t+H})
//   - Exact endgame valuation (c_min terminal value and V_r = 0 when t+H >= T)
func (s *ExactStrategy) solveStoreMPC(
	snap game.Snapshot,
	ms client.StoreState,
	zones []zoneContext,
	ticksLeft int64,
	pRes, cMin, cRepl float64,
	gp GameParams,
) mpcPlan {
	H := int(min(int64(mpcHorizonTicks), ticksLeft))
	if H < 2 || len(zones) == 0 || pRes <= 1.0 {
		return mpcPlan{}
	}

	maxP := int64(math.Ceil(pRes))
	if maxP < 2 {
		maxP = 2
	}
	shield := maxP
	if snap.PublicStoreVisible {
		shield = 1_000_000
	}

	// Precompute supplier free capacity map (accounting for exposed QueuedQuantity) for P_act-weighted queued deliveries.
	supById := make(map[int64]client.Supplier, len(snap.Suppliers))
	supFree := make(map[int64]int, len(snap.Suppliers))
	for _, sup := range snap.Suppliers {
		supById[sup.Id] = sup
		free := sup.CapacityPerTick - sup.UsedCapacity
		if sup.QueuedQuantity != nil && *sup.QueuedQuantity > 0 {
			free -= int(*sup.QueuedQuantity)
		}
		supFree[sup.Id] = max(0, free)
	}

	// Pre-existing deliveries over k = 0..H-1 (ticks t+1 .. t+H).
	// Note: at k=0 (tick t+1), only ACTIVE contracts can deliver (step 2 requires startTick < tick).
	baseDeliv := make([]int, H)
	baseDeliv[0] = s.activeDeliveryAt(snap.Contracts, ms.StoreId, snap.Tick+1)
	for k := 1; k < H; k++ {
		targetTick := snap.Tick + 1 + int64(k)
		act := s.activeDeliveryAt(snap.Contracts, ms.StoreId, targetTick)
		qW := s.weightedQueuedDeliveryAt(snap, supById, supFree, ms.StoreId, targetTick, int64(pRes))
		baseDeliv[k] = act + int(math.Round(qW))
	}

	stockPre0 := ms.UsedShelfSpace + baseDeliv[0]
	if ms.ShelfCapacity > 0 && stockPre0 > ms.ShelfCapacity {
		stockPre0 = ms.ShelfCapacity
	}

	// Steady-state unconstrained demand at pStar (used for grid sizing & candidate q points).
	pStar := (pRes + cRepl) / 2.0
	var demandAtStar float64
	if pStar < pRes {
		for _, z := range zones {
			demandAtStar += float64(z.DemandPool) * math.Max(0, 1.0-pStar/pRes)
		}
	}
	if ms.ShelfCapacity > 0 && demandAtStar > float64(ms.ShelfCapacity) {
		demandAtStar = float64(ms.ShelfCapacity)
	}
	expectedSales := math.Max(1.0, demandAtStar)

	// Build inventory grid [0 .. sGrid] with up to 25 points.
	sGrid := ms.ShelfCapacity
	if sGrid <= 0 {
		sGrid = max(stockPre0, int(math.Ceil(2.5*expectedSales)))
		if sGrid < 10 {
			sGrid = 10
		}
	}
	gridS := buildIntGrid(sGrid, 25)
	B := len(gridS)

	// Precompute per-step shadow value of rating V_{r,i}(t+1+k).
	vRating := make([]float64, H)
	for k := 0; k < H; k++ {
		rem := ticksLeft - int64(k)
		if rem <= 1 {
			vRating[k] = 0
		} else {
			vRating[k] = s.shadowValueOfRating(snap, ms, zones, rem, pRes, cRepl, gp)
		}
	}

	// Build compact candidate price set for inner DP steps k = 1..H-1.
	// Step k=0 always scans every integer p in [1..maxP] for exact optimality.
	dpPrices := buildMPCPriceGrid(zones, sGrid, maxP, pRes, cMin, pStar)

	// Build candidate new order rates q (arriving on ticks t+2 .. t+H).
	maxQ := sGrid - baseDeliv[1]
	if ms.ShelfCapacity <= 0 {
		maxQ = int(math.Ceil(1.5*expectedSales)) - baseDeliv[1]
	}
	if maxQ < 0 {
		maxQ = 0
	}
	// If we can't submit new contracts (L <= 1 or contract limit hit), only q = 0 is feasible.
	if ticksLeft <= 1 || s.contractLimitHit || len(snap.Suppliers) == 0 {
		maxQ = 0
	}
	candQs := buildCandidateOrders(maxQ, int(math.Ceil(expectedSales))-baseDeliv[1])

	// Precompute terminal value V_H(s) for each inventory bin.
	reachesEnd := ticksLeft <= int64(H)
	termV := make([]float64, B)
	for b, sv := range gridS {
		sf := float64(sv)
		if reachesEnd {
			termV[b] = cMin * sf
		} else {
			// Units up to expectedSales save replacement cost next tick;
			// excess units carry a slight holding/overflow discount to avoid artificial hoarding.
			termV[b] = cRepl*math.Min(sf, expectedSales) + 0.92*cRepl*math.Max(0, sf-expectedSales)
		}
	}

	vNext := make([]float64, B)
	vCur := make([]float64, B)

	bestTotalVal := -1e18
	bestP := shield
	bestQ := 0
	bestDem := 0
	bestSold := 0

	// Evaluate each candidate order rate q via backward DP over k = H-1 .. 1, then exact k = 0.
	for _, q := range candQs {
		copy(vNext, termV)

		for k := H - 1; k >= 1; k-- {
			delivK := baseDeliv[k] + q
			vRk := vRating[k]
			for b, sStart := range gridS {
				sPre := sStart + delivK
				if ms.ShelfCapacity > 0 && sPre > ms.ShelfCapacity {
					sPre = ms.ShelfCapacity
				}
				if sPre <= 0 {
					vCur[b] = vNext[0]
					continue
				}
				bestVal := -1e18
				for _, p := range dpPrices {
					_, sold, deltaR, _ := SimulateStoreTickExact(zones, sPre, p, pRes, gp)
					sAfter := sPre - sold
					rGain := clampFloat64(ms.Rating+deltaR, defaultMinRating, defaultMaxRating) - ms.Rating
					val := float64(p)*float64(sold) + vRk*rGain + interpGrid(gridS, vNext, sAfter)
					if val > bestVal {
						bestVal = val
					}
				}
				vCur[b] = bestVal
			}
			vNext, vCur = vCur, vNext
		}

		// Step k = 0: exact current tick t+1 with exact stockPre0 and full integer price scan.
		newOrderCost := float64(H-1) * float64(q) * cRepl
		if stockPre0 <= 0 {
			val := vNext[0] - newOrderCost
			if val > bestTotalVal {
				bestTotalVal = val
				bestP = shield
				bestQ = q
				bestDem = 0
				bestSold = 0
			}
			continue
		}

		// Anti-price-war profitability floor for step k=0: prevent kamikaze undercutters from
		// dragging us into selling below cost (relaxed down to cMin+1 only when clearing imminent overflow).
		minScanP := int64(math.Ceil(cMin)) + 1
		imminentOverflow := ms.ShelfCapacity > 0 && stockPre0+baseDeliv[1]+q > ms.ShelfCapacity
		if !imminentOverflow && ticksLeft > 1 && vRating[0] > 0 && pStar > cRepl+2 {
			warFloor := int64(math.Floor(cRepl + 0.25*(pStar-cRepl)))
			if warFloor > minScanP {
				minScanP = warFloor
			}
		}
		if minScanP >= maxP {
			minScanP = 1
		}

		vR0 := vRating[0]
		for p := minScanP; p <= maxP; p++ {
			dem, sold, deltaR, _ := SimulateStoreTickExact(zones, stockPre0, p, pRes, gp)
			sAfter := stockPre0 - sold
			rGain := clampFloat64(ms.Rating+deltaR, defaultMinRating, defaultMaxRating) - ms.Rating
			val := float64(p)*float64(sold) + vR0*rGain + interpGrid(gridS, vNext, sAfter) - newOrderCost
			if val > bestTotalVal {
				bestTotalVal = val
				bestP = p
				bestQ = q
				bestDem = dem
				bestSold = sold
			}
		}
	}

	return mpcPlan{
		BestPrice:    bestP,
		BestOrderQty: bestQ,
		PredDemanded: bestDem,
		PredSold:     bestSold,
		Valid:        true,
	}
}

func (s *ExactStrategy) weightedQueuedDeliveryAt(
	snap game.Snapshot,
	supById map[int64]client.Supplier,
	supFree map[int64]int,
	storeId int64,
	targetTick int64,
	pResInt int64,
) float64 {
	var total float64
	for _, c := range snap.Contracts {
		if c.StoreId != storeId || c.Status != "QUEUED" {
			continue
		}
		if c.EndTick >= targetTick {
			sup := supById[c.SupplierId]
			pAct := s.params.QueuedActWeight
			if supFree[c.SupplierId] >= c.QuantityPerTick && c.OfferedPrice >= sup.PricePerUnit {
				pAct = 1.0
			} else if c.OfferedPrice >= s.opp.ClearingPrice(sup, pResInt) {
				pAct = 0.85
			}
			total += pAct * float64(c.QuantityPerTick)
		}
	}
	return total
}

func buildIntGrid(maxVal, maxPoints int) []int {
	if maxVal <= 0 {
		return []int{0}
	}
	if maxVal+1 <= maxPoints {
		out := make([]int, maxVal+1)
		for i := 0; i <= maxVal; i++ {
			out[i] = i
		}
		return out
	}
	out := make([]int, maxPoints)
	for i := 0; i < maxPoints; i++ {
		out[i] = int(math.Round(float64(i) * float64(maxVal) / float64(maxPoints-1)))
	}
	out[0] = 0
	out[maxPoints-1] = maxVal
	return out
}

func buildMPCPriceGrid(zones []zoneContext, sGrid int, maxP int64, pRes, cMin, pStar float64) []int64 {
	seen := make(map[int64]bool, 24)
	add := func(p int64) {
		if p < 1 {
			p = 1
		}
		if p > maxP {
			p = maxP
		}
		seen[p] = true
	}

	add(maxP) // Zero-demand shield
	pStarInt := int64(math.Round(pStar))
	for _, delta := range []int64{-8, -4, -2, -1, 0, 1, 2, 4, 8} {
		add(pStarInt + delta)
	}

	// Uniform grid from max(1, floor(cMin)) to maxP
	lo := max(int64(1), int64(math.Floor(cMin)))
	const nUnif = 8
	for i := 0; i <= nUnif; i++ {
		p := lo + int64(math.Round(float64(i)*float64(maxP-lo)/float64(nUnif)))
		add(p)
	}

	// Market-clearing prices for key fractions of shelf capacity (crucial on tight shelves!)
	var totalPool float64
	for _, z := range zones {
		totalPool += float64(z.DemandPool)
	}
	if totalPool > 0 && sGrid > 0 {
		for _, frac := range []float64{0.25, 0.50, 0.75, 1.0} {
			qTarget := frac * float64(sGrid)
			if qTarget < totalPool {
				pClear := int64(math.Round(pRes * (1.0 - qTarget/totalPool)))
				add(pClear)
				add(pClear + 1)
			}
		}
	}

	out := make([]int64, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func buildCandidateOrders(maxQ, deficitHint int) []int {
	if maxQ <= 0 {
		return []int{0}
	}
	seen := make(map[int]bool, 10)
	seen[0] = true
	seen[maxQ] = true
	if deficitHint > 0 && deficitHint < maxQ {
		seen[deficitHint] = true
	}
	const steps = 7
	for i := 1; i < steps; i++ {
		q := int(math.Round(float64(i) * float64(maxQ) / float64(steps)))
		if q > 0 && q < maxQ {
			seen[q] = true
		}
	}
	out := make([]int, 0, len(seen))
	for q := range seen {
		out = append(out, q)
	}
	sort.Ints(out)
	return out
}

func interpGrid(grid []int, vals []float64, s int) float64 {
	n := len(grid)
	if n == 0 {
		return 0
	}
	if s <= grid[0] {
		return vals[0]
	}
	if s >= grid[n-1] {
		return vals[n-1]
	}
	// Binary search for largest i with grid[i] <= s.
	lo, hi := 0, n-1
	for lo+1 < hi {
		mid := (lo + hi) / 2
		if grid[mid] <= s {
			lo = mid
		} else {
			hi = mid
		}
	}
	g0, g1 := grid[lo], grid[hi]
	if g1 == g0 {
		return vals[lo]
	}
	w := float64(s-g0) / float64(g1-g0)
	return vals[lo]*(1.0-w) + vals[hi]*w
}
