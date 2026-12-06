package strategy

import (
	"context"
	"log/slog"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/hackathon/playbot/internal/client"
	"github.com/hackathon/playbot/internal/game"
)

// handleContracts implements A3 + M1 + ML2:
// - Step A: Protective & Arbitrage Cancellations BEFORE ordering replacements:
//   - Rescue 80% refund on QUEUED contracts expiring next tick (endTick <= tick+1)
//   - Cancel stuck QUEUED contracts (>= StuckCancelTicks) & bump ML2 supplier clearing price
//   - Theorem 2 (t_end - 1) Refund-Clock Arbitrage on ACTIVE contracts
//   - Final-tick (L == 1) overflow / marginal-value cancellation guard
//
// - Step B: Cutoff at L <= 1 (never submit when 0 deliveries possible) & endgame stop-buying
// - Step C: Global Multi-Store Min-Cost Allocation (M1) with P_act-weighted pipeline,
//   Newsvendor safety buffer (A4), Endgame Duration d* = min(dMax, L+1), and Theorem 3
//   bin-packing split on partially free / congested drills.
func (s *ExactStrategy) handleContracts(ctx context.Context, snap game.Snapshot) {
	if s.contractLimitHit || len(snap.MyStores) == 0 || len(snap.Suppliers) == 0 {
		return
	}

	gp := s.gameParams()
	T := s.effectivePlayingTicks(snap.Tick)
	L := T - snap.Tick
	alpha := float64(gp.ContractCancelPenaltyPercent) / 100.0
	cMin := float64(minSupplierPrice(snap.Suppliers))
	avgCost := avgSupplierPrice(snap.Suppliers)
	pRes := gp.DemandElasticityK * avgCost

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

	storeById := make(map[int64]client.StoreState, len(snap.MyStores))
	for _, ms := range snap.MyStores {
		storeById[ms.StoreId] = ms
	}

	// Track live & total contract budgets.
	liveCount := len(snap.Contracts)
	totalUsed := liveCount + snap.ExpiredCount + snap.CancelledCount
	budgetRem := gp.MaxTotalContracts - totalUsed

	// Keep track of cancelled contract IDs this tick so Step C excludes them.
	cancelledThisTick := make(map[int64]bool)
	cancelledQtyByStore := make(map[int64]int)
	availCash := snap.Balance

	// --- Step A: Arbitrage & Protective Cancellations ---
	for _, c := range snap.Contracts {
		if budgetRem < 50 {
			break
		}
		subTick := c.EndTick - int64(c.DurationTicks)

		if c.Status == "QUEUED" {
			// Exact break-even cancellation for QUEUED contracts:
			// Best-case remaining deliveries if activated next tick (first delivery tick+2):
			dMaxDeliv := max(int64(0), c.EndTick-(snap.Tick+1))
			expiringNext := dMaxDeliv <= 0
			estRetail := float64(s.lastPrice[c.StoreId])
			if estRetail <= cMin || estRetail >= pRes {
				estRetail = (pRes + cMin) / 2.0
			}
			// Compare best-case future retail revenue against the (1-alpha) immediate refund!
			refundPerUnit := (1.0 - alpha) * float64(c.DurationTicks) * float64(c.OfferedPrice)
			belowBreakEven := float64(dMaxDeliv)*estRetail < refundPerUnit
			// Only cancel a still-viable QUEUED contract early if it has been stuck AND a clean
			// unjammed drill can immediately replace it at comparable cost while at least half its
			// window has already burned away.
			age := int(snap.Tick - subTick)
			stuckAndReplaceable := age >= s.params.StuckCancelTicks &&
				c.DurationTicks <= 10 &&
				int(dMaxDeliv) <= c.DurationTicks/2 &&
				s.hasAnyFreeCapacity(snap.Suppliers, supFree, c.QuantityPerTick, c.OfferedPrice)
			if expiringNext || belowBreakEven || stuckAndReplaceable {
				if err := s.client.CancelContract(ctx, c.ContractId); err == nil {
					cancelledThisTick[c.ContractId] = true
					cancelledQtyByStore[c.StoreId] += c.QuantityPerTick
					liveCount--
					refund := ContractRefund(c.OfferedPrice, c.QuantityPerTick, c.DurationTicks, c.StartTick, c.EndTick, snap.Tick, gp.ContractCancelPenaltyPercent)
					availCash += refund
					s.state.AdjustBalance(refund)
					if !expiringNext {
						s.opp.RecordQueueCancelSignal(c.SupplierId, c.OfferedPrice, s.params.QueueBumpStep)
					}
					slog.Debug("exact cancelled QUEUED contract", "id", c.ContractId, "expiringNext", expiringNext, "belowBreakEven", belowBreakEven, "stuckAndReplaceable", stuckAndReplaceable, "refund", refund)
				}
			}
		} else if c.Status == "ACTIVE" && c.StartTick != nil && c.EndTick == snap.Tick+1 {
			// Theorem 2 (t_end - 1) Refund-Clock Arbitrage + Endgame tick T-1 cancel!
			w := *c.StartTick - subTick
			if w < 1 {
				w = 1
			}
			// Forfeited refund for keeping final delivery: (1 - alpha) * (w + 1) * offeredPrice * qty.
			margKeepCost := (1.0 - alpha) * float64(w+1) * float64(c.OfferedPrice) * float64(c.QuantityPerTick)

			// Compute marginal value of this delivery on tick t+1.
			ms := storeById[c.StoreId]
			qFit := s.marginalFitUnits(snap.Contracts, cancelledThisTick, ms, c, snap.Tick+1)
			var margVal float64
			if L <= 1 {
				// Final tick: units that sell earn p_next, excess fit units earn cMin.
				pNext := float64(s.lastPrice[c.StoreId])
				if pNext <= cMin {
					pNext = (pRes + cMin) / 2.0
				}
				// Approximate incremental units sold on tick T.
				otherStock := ms.UsedShelfSpace + s.activeDeliveryExcluding(snap.Contracts, cancelledThisTick, ms.StoreId, c.ContractId, snap.Tick+1)
				if ms.ShelfCapacity > 0 && otherStock > ms.ShelfCapacity {
					otherStock = ms.ShelfCapacity
				}
				predSoldAll := s.predSold[c.StoreId]
				deltaSold := max(0, predSoldAll-otherStock)
				if deltaSold > qFit {
					deltaSold = qFit
				}
				margVal = pNext*float64(deltaSold) + cMin*float64(qFit-deltaSold)
			} else {
				// Mid-game: a replacement contract submitted today cannot deliver until tick t+2!
				// Units of this t+1 delivery needed to prevent a stockout tomorrow are worth retail
				// price pNext (not just wholesale cRepl); only surplus units above tomorrow's demand
				// are valued at replacement wholesale cost cRepl.
				cRepl := s.replacementUnitCost(snap, c.StoreId)
				pNext := float64(s.lastPrice[c.StoreId])
				if pNext <= cRepl || pNext >= pRes {
					pNext = (pRes + cRepl) / 2.0
				}
				otherStock := ms.UsedShelfSpace + s.activeDeliveryExcluding(snap.Contracts, cancelledThisTick, ms.StoreId, c.ContractId, snap.Tick+1)
				if ms.ShelfCapacity > 0 && otherStock > ms.ShelfCapacity {
					otherStock = ms.ShelfCapacity
				}
				neededT1 := max(0, s.predSold[c.StoreId]-otherStock)
				if neededT1 > qFit {
					neededT1 = qFit
				}
				margVal = pNext*float64(neededT1) + cRepl*float64(qFit-neededT1)
			}

			// Cancel when keeping costs strictly more than value, AND either:
			// - L == 1 (endgame: no need to replace!), OR
			// - w >= 2 (huge arbitrage: >= 2.4 * offeredPrice!), OR
			// - supplier has free capacity or we can cheaply replace without risking starvation.
			canReplace := supFree[c.SupplierId] >= c.QuantityPerTick || s.hasAnyFreeCapacity(snap.Suppliers, supFree, c.QuantityPerTick, c.OfferedPrice)
			if margKeepCost > margVal && (L <= 1 || w >= 2 || canReplace) {
				if err := s.client.CancelContract(ctx, c.ContractId); err == nil {
					cancelledThisTick[c.ContractId] = true
					cancelledQtyByStore[c.StoreId] += c.QuantityPerTick
					liveCount--
					supFree[c.SupplierId] += c.QuantityPerTick
					refund := ContractRefund(c.OfferedPrice, c.QuantityPerTick, c.DurationTicks, c.StartTick, c.EndTick, snap.Tick, gp.ContractCancelPenaltyPercent)
					availCash += refund
					s.state.AdjustBalance(refund)
					slog.Debug("exact theorem-2 arbitrage cancel", "id", c.ContractId, "w", w, "keepCost", int64(margKeepCost), "margVal", int64(margVal), "refund", refund)
				}
			}
		} else if c.Status == "ACTIVE" && c.StartTick != nil && L == 1 && c.EndTick > T {
			// Final-tick overflow guard for contracts surviving past T:
			// Refund drop on tick T is (1 - alpha) * offeredPrice * qty.
			ms := storeById[c.StoreId]
			qFit := s.marginalFitUnits(snap.Contracts, cancelledThisTick, ms, c, snap.Tick+1)
			pNext := float64(s.lastPrice[c.StoreId])
			if pNext <= cMin {
				pNext = (pRes + cMin) / 2.0
			}
			otherStock := ms.UsedShelfSpace + s.activeDeliveryExcluding(snap.Contracts, cancelledThisTick, ms.StoreId, c.ContractId, snap.Tick+1)
			if ms.ShelfCapacity > 0 && otherStock > ms.ShelfCapacity {
				otherStock = ms.ShelfCapacity
			}
			deltaSold := max(0, s.predSold[c.StoreId]-otherStock)
			if deltaSold > qFit {
				deltaSold = qFit
			}
			margVal := pNext*float64(deltaSold) + cMin*float64(qFit-deltaSold)
			refundDrop := (1.0 - alpha) * float64(c.OfferedPrice) * float64(c.QuantityPerTick)
			if margVal < refundDrop {
				if err := s.client.CancelContract(ctx, c.ContractId); err == nil {
					cancelledThisTick[c.ContractId] = true
					cancelledQtyByStore[c.StoreId] += c.QuantityPerTick
					liveCount--
					supFree[c.SupplierId] += c.QuantityPerTick
					refund := ContractRefund(c.OfferedPrice, c.QuantityPerTick, c.DurationTicks, c.StartTick, c.EndTick, snap.Tick, gp.ContractCancelPenaltyPercent)
					availCash += refund
					s.state.AdjustBalance(refund)
				}
			}
		} else if c.Status == "ACTIVE" && c.StartTick != nil && c.EndTick > snap.Tick+1 {
			// Mid-game active shelf-overflow guard:
			// Compare total expected multi-tick overflow loss (1-tick transient + chronic per-tick
			// rate overflow over remaining deliveries) against the ACTUAL 20% cancellation penalty
			// on ALL remaining ticks. Never cancel a long contract over a 1-tick shelf spike!
			ms := storeById[c.StoreId]
			if ms.ShelfCapacity > 0 {
				qFit := s.marginalFitUnits(snap.Contracts, cancelledThisTick, ms, c, snap.Tick+1)
				if qFit < c.QuantityPerTick {
					remDeliv := int(c.EndTick - snap.Tick)
					if remDeliv < 1 {
						remDeliv = 1
					}
					otherActive := s.activeDeliveryExcluding(snap.Contracts, cancelledThisTick, ms.StoreId, c.ContractId, snap.Tick+1)
					chronicOverflow := max(0, otherActive+c.QuantityPerTick-ms.ShelfCapacity)
					wastedUnits := float64(c.QuantityPerTick-qFit) + float64(max(0, remDeliv-1))*float64(chronicOverflow)
					keepOverflowLoss := float64(c.OfferedPrice) * wastedUnits
					cancelPenalty := alpha * float64(c.OfferedPrice) * float64(c.QuantityPerTick) * float64(remDeliv)
					if keepOverflowLoss > cancelPenalty {
						if err := s.client.CancelContract(ctx, c.ContractId); err == nil {
							cancelledThisTick[c.ContractId] = true
							cancelledQtyByStore[c.StoreId] += c.QuantityPerTick
							liveCount--
							supFree[c.SupplierId] += c.QuantityPerTick
							refund := ContractRefund(c.OfferedPrice, c.QuantityPerTick, c.DurationTicks, c.StartTick, c.EndTick, snap.Tick, gp.ContractCancelPenaltyPercent)
							availCash += refund
							s.state.AdjustBalance(refund)
							slog.Debug("exact midgame overflow cancel", "id", c.ContractId, "qFit", qFit, "chronicOverflow", chronicOverflow, "remDeliv", remDeliv, "refund", refund)
						}
					}
				}
			}
		}
	}

	// --- Step B: Hard Cutoff at L <= 1 (new contracts cannot deliver before T!) ---
	if L <= 1 || liveCount >= gp.MaxLiveContracts || totalUsed >= gp.MaxTotalContracts {
		return
	}

	// --- Step C: Compute Per-Store Net Order Need at t+2 (Pipeline Base-Stock + A4 Safety Buffer) ---
	type storeNeed struct {
		Store         client.StoreState
		NeedQty       int
		Pass2NeedQty  int // Strict cap for speculative congested queueing (prevents stacking duplicate QUEUED contracts!)
		MaxSafeQty    int
		OptPrice      float64
		DemandTick    float64
	}

	needs := make([]storeNeed, 0, len(snap.MyStores))
	dMax := s.effectiveMaxDuration(gp)

	for _, ms := range snap.MyStores {
		zones := buildStoreZoneContexts(snap, ms.StoreId, ms.Rating, gp, s.opp)
		if len(zones) == 0 {
			continue
		}
		// Estimate steady demand at optimal price.
		cRepl := s.replacementUnitCost(snap, ms.StoreId)
		pStar := (pRes + cRepl) / 2.0
		if pStar >= pRes {
			continue
		}
		var demandAtStar float64
		for _, z := range zones {
			demandAtStar += float64(z.DemandPool) * math.Max(0, 1.0-pStar/pRes)
		}
		if ms.ShelfCapacity > 0 && demandAtStar > float64(ms.ShelfCapacity) {
			demandAtStar = float64(ms.ShelfCapacity)
		}
		if demandAtStar < 1 {
			continue
		}

		// Tick t+1 shelf trajectory:
		activeAtT1 := s.activeDeliveryExcluding(snap.Contracts, cancelledThisTick, ms.StoreId, -1, snap.Tick+1)
		stockAtT1 := ms.UsedShelfSpace + activeAtT1
		if ms.ShelfCapacity > 0 && stockAtT1 > ms.ShelfCapacity {
			stockAtT1 = ms.ShelfCapacity
		}
		soldAtT1 := float64(s.predSold[ms.StoreId])
		if soldAtT1 <= 0 && stockAtT1 > 0 {
			soldAtT1 = math.Min(float64(stockAtT1), demandAtStar)
		}
		shelfAfterT1 := math.Max(0, float64(stockAtT1)-soldAtT1)

		// Tick t+2 pipeline: ACTIVE deliveries at t+2 + P_act-weighted QUEUED deliveries!
		activeAtT2 := s.activeDeliveryExcluding(snap.Contracts, cancelledThisTick, ms.StoreId, -1, snap.Tick+2)
		var weightedQueued float64
		var rawQueuedAtT2 int
		for _, c := range snap.Contracts {
			if cancelledThisTick[c.ContractId] || c.StoreId != ms.StoreId || c.Status != "QUEUED" {
				continue
			}
			if c.EndTick >= snap.Tick+2 {
				rawQueuedAtT2 += c.QuantityPerTick
				sup := supById[c.SupplierId]
				pAct := s.params.QueuedActWeight
				if supFree[c.SupplierId] >= c.QuantityPerTick && c.OfferedPrice >= sup.PricePerUnit {
					pAct = 1.0
				} else if c.OfferedPrice >= s.opp.ClearingPrice(sup, int64(pRes)) {
					pAct = 0.85
				}
				weightedQueued += pAct * float64(c.QuantityPerTick)
			}
		}

		// Align target sales with our actual lookahead pricer's expected sales when stocked.
		expectedSales := demandAtStar
		if soldAtT1 > 0 && stockAtT1 >= int(math.Ceil(soldAtT1)) {
			expectedSales = 0.5*demandAtStar + 0.5*soldAtT1
		}

		// A4 Newsvendor safety buffer: base fraction + rolling demand std dev.
		sigma := s.opp.DemandStdDev(ms.StoreId)
		safetyBuf := s.params.SafetyBufferFrac*expectedSales + 0.5*sigma
		if ms.ShelfCapacity > 0 {
			maxBuf := 0.25 * float64(ms.ShelfCapacity)
			if safetyBuf > maxBuf {
				safetyBuf = maxBuf
			}
		}

		// Target stock entering tick t+2 shopping: expectedSales + safetyBuf.
		targetAtT2 := expectedSales + safetyBuf
		if ms.ShelfCapacity > 0 && targetAtT2 > float64(ms.ShelfCapacity) {
			targetAtT2 = float64(ms.ShelfCapacity)
		}

		// Endgame stop-buying condition: don't order more than total remaining demand across [t+1..T]!
		totalRemDemand := float64(L) * expectedSales
		guaranteedPipeline := float64(ms.UsedShelfSpace)
		for tau := snap.Tick + 1; tau <= T; tau++ {
			guaranteedPipeline += float64(s.activeDeliveryExcluding(snap.Contracts, cancelledThisTick, ms.StoreId, -1, tau))
		}
		if guaranteedPipeline >= totalRemDemand {
			continue
		}

		need := int(math.Ceil(targetAtT2 - shelfAfterT1 - float64(activeAtT2) - weightedQueued))
		// If M3 Rolling-Horizon MPC produced a joint (p_t, q_t) plan for this store and no
		// contracts were cancelled on this store in Step A, use the MPC order quantity plus
		// A4 demand-variance hedging.
		if s.mpcOrderValid[ms.StoreId] && cancelledQtyByStore[ms.StoreId] == 0 {
			mpcNeed := s.mpcOrderQty[ms.StoreId]
			if mpcNeed > 0 && sigma > 0 {
				mpcNeed += int(math.Ceil(0.5 * sigma))
			}
			need = mpcNeed
		}
		// Also cap by remaining endgame deficit divided by (L-1) delivery ticks.
		remDeficitPerTick := int(math.Ceil((totalRemDemand - guaranteedPipeline) / math.Max(1.0, float64(L-1))))
		if need > remDeficitPerTick {
			need = remDeficitPerTick
		}

		// Exact shelf-overflow guard including queued pipeline (fixes stacked-queue overflow!).
		maxSafe := ms.ShelfCapacity - int(math.Floor(shelfAfterT1)) - activeAtT2 - int(math.Ceil(weightedQueued))
		if ms.ShelfCapacity <= 0 {
			maxSafe = need
		}
		if need > maxSafe {
			need = maxSafe
		}
		if need <= 0 {
			continue
		}

		// For Pass 2 (speculative QUEUED orders on 100%-congested drills), count raw in-flight QUEUED
		// units at ~85% so we never stack 3x-4x duplicate speculative QUEUED contracts that bleed 20%
		// cancellation penalties while still allowing Pass 1 (clean open drills) to bypass stuck queues!
		rawShortfall := int(math.Ceil(targetAtT2 - shelfAfterT1 - float64(activeAtT2) - 0.85*float64(rawQueuedAtT2)))
		if rawShortfall < 0 {
			rawShortfall = 0
		}
		pass2Need := min(need, rawShortfall)

		needs = append(needs, storeNeed{
			Store:        ms,
			NeedQty:      need,
			Pass2NeedQty: pass2Need,
			MaxSafeQty:   maxSafe,
			OptPrice:     pStar,
			DemandTick:   demandAtStar,
		})
	}

	if len(needs) == 0 {
		return
	}

	// --- Step D: Optimal Duration (Endgame Theorem: d* = min(dMax, 20, L+1)) ---
	// Cap normal duration at 20 ticks to avoid locking up 50 ticks of upfront cash and
	// creating massive 20% cancellation exposure while keeping activation lag tiny (20/19 = 1.05x).
	optDur := min(dMax, min(20, int(L+1)))
	if snap.Tick <= 8 && optDur > s.params.EarlyDurationCap {
		// Early cash ramp: cap duration slightly so we don't starve cash across multiple stores.
		optDur = s.params.EarlyDurationCap
	}
	if optDur < 2 {
		optDur = 2
	}

	// --- Step E: M1 Multi-Store Min-Cost Allocation ---
	// Build candidate (store, supplier) pairs ranked by marginal profit per prepaid dollar.
	type allocCand struct {
		NeedIdx    int
		Sup        client.Supplier
		OfferPrice int64
		HasFree    bool
		Score      float64 // (pStar - cEff) / (offerPrice * dur)
	}

	// When launching with tight cash across multiple owned stores on early ticks (Tick <= 2),
	// give each store a fair proportional cash budget so Store #1 doesn't gobble 100% of starting
	// cash and leave Store #2 empty (concavity of demand gives higher revenue + zero rating drop).
	storeBudget := make([]int64, len(needs))
	useStoreBudgets := false
	if snap.Tick <= 2 && len(needs) > 1 && availCash > 0 {
		minCostUnit := max(int64(1), minSupplierPrice(snap.Suppliers))
		var totalEstCost int64
		estCosts := make([]int64, len(needs))
		for i, nd := range needs {
			estCosts[i] = int64(nd.NeedQty) * minCostUnit * int64(optDur)
			totalEstCost += estCosts[i]
		}
		if totalEstCost > availCash {
			useStoreBudgets = true
			remCash := availCash
			remCost := totalEstCost
			for i := range needs {
				if i == len(needs)-1 || remCost <= 0 {
					storeBudget[i] = remCash
				} else {
					share := int64(math.Floor(float64(remCash) * (float64(estCosts[i]) / float64(remCost))))
					storeBudget[i] = share
					remCash -= share
				}
				remCost -= estCosts[i]
			}
		}
	}

	// Pass 1: Suppliers with free capacity (sorted by score DESC).
	// Pass 2: Congested suppliers via ML2 clearing price (sorted by score DESC).
	insufBalanceHits := 0
	for pass := 0; pass < 2; pass++ {
		if insufBalanceHits >= 2 {
			break
		}
		var cands []allocCand
		for ni, nd := range needs {
			if pass == 0 && nd.NeedQty <= 0 {
				continue
			}
			if pass == 1 && nd.Pass2NeedQty <= 0 {
				continue
			}
			for _, sup := range snap.Suppliers {
				free := supFree[sup.Id]
				if pass == 0 && free <= 0 {
					continue
				}
				if pass == 1 && free > 0 {
					continue
				}
				maxProfitable := int64(math.Floor(nd.OptPrice - 1.0))
				var offer int64
				if pass == 0 {
					offer = sup.PricePerUnit
					// Tick 1 Cheap-Drill Lock-In: on Tick 1, all 20 teams race for the cheapest drills.
					// Offering +1 on below-average-cost drills jumps ahead of every listed-price rival
					// and locks cheap capacity for the entire opening contract cycle!
					if snap.Tick == 1 && float64(sup.PricePerUnit) <= avgCost && sup.PricePerUnit+1 <= maxProfitable {
						offer = sup.PricePerUnit + 1
					} else if sup.CapacityPerTick > 0 && float64(free)/float64(sup.CapacityPerTick) < 0.20 {
						offer = s.opp.ClearingPrice(sup, maxProfitable)
					}
				} else {
					offer = s.opp.ClearingPrice(sup, maxProfitable)
					if offer <= sup.PricePerUnit {
						offer = sup.PricePerUnit + 1
					}
				}
				if offer < sup.PricePerUnit || offer > maxProfitable {
					continue
				}
				cEff := float64(offer) * float64(optDur) / math.Max(1.0, float64(optDur-1))
				margin := nd.OptPrice - cEff
				if margin <= 0.5 {
					continue
				}
				score := margin / (float64(offer) * float64(optDur))
				cands = append(cands, allocCand{
					NeedIdx:    ni,
					Sup:        sup,
					OfferPrice: offer,
					HasFree:    pass == 0,
					Score:      score,
				})
			}
		}

		sort.Slice(cands, func(i, j int) bool {
			if cands[i].Score != cands[j].Score {
				return cands[i].Score > cands[j].Score
			}
			return cands[i].Sup.Id < cands[j].Sup.Id
		})

		for _, cand := range cands {
			nd := &needs[cand.NeedIdx]
			remNeed := nd.NeedQty
			if !cand.HasFree {
				remNeed = min(nd.NeedQty, nd.Pass2NeedQty)
			}
			if remNeed <= 0 || liveCount >= gp.MaxLiveContracts || totalUsed >= gp.MaxTotalContracts {
				continue
			}
			qty := remNeed
			if cand.HasFree {
				free := supFree[cand.Sup.Id]
				if free <= 0 {
					continue
				}
				if qty > free {
					qty = free
				}
			} else {
				if qty > cand.Sup.CapacityPerTick {
					qty = cand.Sup.CapacityPerTick
				}
			}

			// Respect cash constraint (scale down duration or qty if cash-tight).
			// On speculative Pass 2 (100%-full congested drills) or tight drills (<25% free),
			// cap duration to <= 8..10 ticks so if outbid in the queue we never expose a long
			// upfront prepayment to 20% cancel loss!
			dur := optDur
			if !cand.HasFree && dur > 8 {
				dur = 8
			} else if cand.HasFree && cand.Sup.CapacityPerTick > 0 && float64(supFree[cand.Sup.Id])/float64(cand.Sup.CapacityPerTick) < 0.25 && dur > 10 {
				dur = 10
			}
			storeCash := availCash
			if useStoreBudgets {
				if storeBudget[cand.NeedIdx] < storeCash {
					storeCash = storeBudget[cand.NeedIdx]
				}
				if storeCash <= 0 {
					continue
				}
			}
			cost := cand.OfferPrice * int64(qty) * int64(dur)
			if cost > storeCash {
				// Try shorter duration first (down to 3 ticks), then reduce qty.
				maxDurAfford := int(storeCash / max(int64(1), cand.OfferPrice*int64(qty)))
				if maxDurAfford >= 3 {
					dur = maxDurAfford
				} else {
					dur = min(optDur, 4)
					qty = int(storeCash / max(int64(1), cand.OfferPrice*int64(dur)))
				}
				if qty <= 0 || dur < 2 {
					continue
				}
			}

			// Theorem 3 bin-packing bypass: on congested Pass 2, split large orders into 2 chunks
			// so a partial capacity release activates at least half our order!
			chunks := []int{qty}
			if !cand.HasFree && qty >= s.params.MinSplitQty && liveCount+2 <= gp.MaxLiveContracts && totalUsed+2 <= gp.MaxTotalContracts {
				h1 := (qty + 1) / 2
				h2 := qty - h1
				if h2 > 0 {
					chunks = []int{h1, h2}
				}
			}

			for _, cq := range chunks {
				submittedDur, ok, insufBal := s.submitWithMaxDurDiscovery(ctx, client.ContractRequest{
					SupplierId:      cand.Sup.Id,
					StoreId:         nd.Store.StoreId,
					QuantityPerTick: cq,
					OfferedPrice:    cand.OfferPrice,
					DurationTicks:   dur,
				})
				if !ok {
					if insufBal {
						insufBalanceHits++
						failedCost := cand.OfferPrice * int64(cq) * int64(dur)
						if availCash >= failedCost {
							availCash = int64(float64(failedCost) * 0.75)
						} else {
							availCash = availCash / 2
						}
					}
					break
				}
				nd.NeedQty -= cq
				nd.Pass2NeedQty = max(0, nd.Pass2NeedQty-cq)
				if cand.HasFree {
					supFree[cand.Sup.Id] = max(0, supFree[cand.Sup.Id]-cq)
				}
				spent := cand.OfferPrice * int64(cq) * int64(submittedDur)
				availCash -= spent
				if useStoreBudgets {
					storeBudget[cand.NeedIdx] = max(int64(0), storeBudget[cand.NeedIdx]-spent)
				}
				s.state.AdjustBalance(-spent)
				liveCount++
				totalUsed++
			}
			if insufBalanceHits >= 2 {
				break
			}
		}
	}
}

func (s *ExactStrategy) submitWithMaxDurDiscovery(ctx context.Context, req client.ContractRequest) (int, bool, bool) {
	if s.learnedMaxDur > 0 && req.DurationTicks > s.learnedMaxDur {
		req.DurationTicks = s.learnedMaxDur
	}
	if req.DurationTicks < 2 || req.QuantityPerTick <= 0 {
		return 0, false, false
	}
	err := s.client.SubmitContract(ctx, req)
	if err == nil {
		return req.DurationTicks, true, false
	}
	insufBal := strings.Contains(err.Error(), "Insufficient balance")
	if apiErr, ok := client.AsAPIError(err); ok {
		if apiErr.Code == "CONTRACT_LIMIT" {
			s.contractLimitHit = true
			return 0, false, false
		}
		if strings.Contains(apiErr.Message, "Insufficient balance") {
			insufBal = true
		}
		if m := maxDurRe.FindStringSubmatch(apiErr.Message); len(m) == 2 {
			if parsed, pErr := strconv.Atoi(m[1]); pErr == nil && parsed >= 2 {
				s.learnedMaxDur = parsed
				// If server max duration is strictly smaller than our configured PlayingTicks * frac,
				// infer the real PlayingTicks downward so rating shadow value and endgame rules match!
				frac := s.gp.MaxContractDurationFraction
				if frac <= 0 || frac > 1 {
					frac = 0.1
				}
				if int(math.Floor(float64(s.gp.PlayingTicks)*frac)) > parsed {
					inferred := int64(math.Round(float64(parsed) / frac))
					if inferred >= int64(parsed) && inferred < s.gp.PlayingTicks {
						s.inferredPlayingTicks = inferred
						slog.Info("inferred playingTicks from server max contract duration",
							"serverMaxDur", parsed, "inferredPlayingTicks", inferred)
					}
				}
				req.DurationTicks = parsed
				if retryErr := s.client.SubmitContract(ctx, req); retryErr == nil {
					return req.DurationTicks, true, false
				}
			}
		}
	}
	slog.Debug("exact submit contract failed", "storeId", req.StoreId, "supplierId", req.SupplierId, "qty", req.QuantityPerTick, "price", req.OfferedPrice, "dur", req.DurationTicks, "err", err)
	return 0, false, insufBal
}

func (s *ExactStrategy) activeDeliveryExcluding(contracts []client.ContractState, cancelled map[int64]bool, storeId, excludeID, targetTick int64) int {
	total := 0
	for _, c := range contracts {
		if c.ContractId == excludeID || cancelled[c.ContractId] {
			continue
		}
		if c.StoreId != storeId || c.Status != "ACTIVE" {
			continue
		}
		if targetTick <= c.EndTick {
			total += c.QuantityPerTick
		}
	}
	return total
}

func (s *ExactStrategy) marginalFitUnits(contracts []client.ContractState, cancelled map[int64]bool, ms client.StoreState, c client.ContractState, targetTick int64) int {
	if ms.ShelfCapacity <= 0 {
		return c.QuantityPerTick
	}
	otherDeliv := s.activeDeliveryExcluding(contracts, cancelled, ms.StoreId, c.ContractId, targetTick)
	freeSpace := ms.ShelfCapacity - ms.UsedShelfSpace - otherDeliv
	if freeSpace <= 0 {
		return 0
	}
	if freeSpace < c.QuantityPerTick {
		return freeSpace
	}
	return c.QuantityPerTick
}

func (s *ExactStrategy) hasAnyFreeCapacity(suppliers []client.Supplier, supFree map[int64]int, needQty int, maxPrice int64) bool {
	for _, sup := range suppliers {
		if supFree[sup.Id] >= needQty && sup.PricePerUnit <= maxPrice+2 {
			return true
		}
	}
	return false
}
