// Package trading manages PLAYING-phase retail operations: supplier contracting,
// stuck-queue cancellation, inventory-aware dynamic pricing, stockout protection,
// competitive rating defense, and end-of-game inventory clearance.
package trading

import (
	"context"
	"log/slog"
	"math"
	"regexp"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/hackathon/sapibot/internal/client"
	"github.com/hackathon/sapibot/internal/telemetry"
	"github.com/hackathon/sapibot/internal/valuation"
	"github.com/hackathon/sapibot/internal/world"
)

var maxDurationLimitRe = regexp.MustCompile(`limit of (\d+) ticks`)

const (
	defaultSafetyBufferFraction = 0.30 // Keep ~30% of one tick's sales as shelf buffer
	defaultQueuePremium         = int64(2)
	defaultMaxPrice             = int64(1_000_000)
	maxAdaptiveSupplierBump     = int64(6)
)

// API abstracts the GameClient methods used by Trader for easy unit testing.
type API interface {
	GetSuppliers(ctx context.Context) ([]client.Supplier, error)
	SubmitContract(ctx context.Context, req client.ContractRequest) error
	CancelContract(ctx context.Context, contractID int64) error
	SetPricing(ctx context.Context, storeID int64, req client.PricingRequest) error
}

// Config tunes trading behavior.
type Config struct {
	// DryRun logs contract and pricing actions without mutating server state.
	DryRun bool
	// SafetyBufferFraction targets this fraction of one tick's sales as extra shelf buffer.
	// Defaults to 0.30.
	SafetyBufferFraction float64
	// QueuePremium is added above listed supplier pricePerUnit when all suppliers are full
	// and we must outbid listed-price rivals in the activation queue. Defaults to 2.
	QueuePremium int64
	// ProactiveQueueBump adds an upfront offeredPrice bump on the cheapest drills even on Pass 1
	// to win queue priority ahead of listed-price rivals (default 0).
	ProactiveQueueBump int64
	// MaxAdaptiveBump caps the learned per-supplier queue premium (default 6).
	MaxAdaptiveBump int64
	// PreferredMaxDuration optionally caps contract duration below MaxContractDuration for faster
	// cash turnover (0 = use server max duration).
	PreferredMaxDuration int
	// EarlyDiscountTicks applies EarlyDiscountFraction below p* in contested zones for the first
	// N ticks to snowball store rating (0 = disabled).
	EarlyDiscountTicks int
	// EarlyDiscountFraction discounts p* during EarlyDiscountTicks (e.g., 0.10 = 10% below p*).
	EarlyDiscountFraction float64
	// PriceBias adds a fixed integer offset to base retail price p* (e.g., +2 for margin harvest, -1 for volume).
	PriceBias int64
	// DisableRatingDefense disables adaptive competitive price discounting to harvest immediate margin.
	DisableRatingDefense bool
	// Metrics optionally records per-tick pricing, contracting, and supplier-fetch latencies.
	Metrics *telemetry.Tracker
}

func (c Config) normalized() Config {
	if c.SafetyBufferFraction < 0 || c.SafetyBufferFraction > 1 {
		c.SafetyBufferFraction = defaultSafetyBufferFraction
	} else if c.SafetyBufferFraction == 0 {
		c.SafetyBufferFraction = defaultSafetyBufferFraction
	}
	if c.QueuePremium <= 0 {
		c.QueuePremium = defaultQueuePremium
	}
	if c.MaxAdaptiveBump <= 0 {
		c.MaxAdaptiveBump = maxAdaptiveSupplierBump
	}
	if c.ProactiveQueueBump < 0 {
		c.ProactiveQueueBump = 0
	}
	if c.EarlyDiscountFraction < 0 || c.EarlyDiscountFraction > 0.35 {
		c.EarlyDiscountFraction = 0
	}
	return c
}

// storeTracker retains per-store tick-to-tick history for rating feedback and price deduplication.
type storeTracker struct {
	lastSentPrice int64
	prevRating    float64
	hasPrevRating bool
	prevStock     int
	priceOffset   float64 // adaptive adjustment around unconstrained p* based on observed rating delta
}

// Trader executes supplier contracting and dynamic pricing for all owned stores.
type Trader struct {
	cfg       Config
	api       API
	world     *world.State
	estimator *valuation.Estimator

	mu                   sync.Mutex
	stores               map[int64]*storeTracker
	lastHandledTick      int64
	pendingQtyTick       int64
	pendingQtyStore      map[int64]int
	supplierBump         map[int64]int64 // supplierID -> adaptive offeredPrice premium learned from QUEUED stalls
	seenStalledContract  map[int64]bool  // contractID -> already incremented supplierBump for this stall
	learnedMaxDuration   int
	exceededPlayingTicks bool
}

// New creates a Trader wired to api, world state, and valuation estimator.
func New(cfg Config, api API, worldState *world.State, estimator *valuation.Estimator) *Trader {
	return &Trader{
		cfg:                 cfg.normalized(),
		api:                 api,
		world:               worldState,
		estimator:           estimator,
		stores:              make(map[int64]*storeTracker),
		lastHandledTick:     -1,
		pendingQtyTick:      -1,
		pendingQtyStore:     make(map[int64]int),
		supplierBump:        make(map[int64]int64),
		seenStalledContract: make(map[int64]bool),
	}
}

// Reset clears per-game trading state (for example on game reset).
func (t *Trader) Reset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	clear(t.stores)
	t.lastHandledTick = -1
	t.pendingQtyTick = -1
	clear(t.pendingQtyStore)
	clear(t.supplierBump)
	clear(t.seenStalledContract)
	t.learnedMaxDuration = 0
	t.exceededPlayingTicks = false
}

// PrePriceOwnedStores sets a safe initial price on any owned store that has not been priced yet.
// Safe to call during AUCTION (immediately upon winning a store) or at the start of PLAYING so
// stock is never sold for 0 and an empty shelf takes zero stockout rating penalty.
func (t *Trader) PrePriceOwnedStores(ctx context.Context) {
	snap := t.world.Snapshot()
	if snap.Phase != client.PhaseAuction && snap.Phase != client.PhasePlaying {
		return
	}
	owned := snap.OwnedOutposts()
	if len(owned) == 0 {
		return
	}

	params := t.estimator.Params()
	reservationPrice := params.DemandElasticityK * snap.Supply.AvgWholesale
	if reservationPrice <= 0 {
		return
	}
	shieldPrice := clampPrice(int64(math.Ceil(reservationPrice)))

	for _, store := range owned {
		if store.ID <= 0 {
			continue
		}
		t.mu.Lock()
		tr := t.trackerLocked(store.ID)
		alreadyPriced := tr.lastSentPrice > 0
		t.mu.Unlock()
		if alreadyPriced {
			continue
		}
		t.applyPrice(ctx, store.ID, store.Name, shieldPrice, "pre-price shield (prevent free sales / tick-1 stockout)")
	}
}

// OnTick runs one full trading decision cycle (cancelling stuck queued contracts,
// submitting replacement contracts, and updating store prices) for the current tick.
// Safe to invoke multiple times per tick; duplicate invocations for the same tick are skipped.
func (t *Trader) OnTick(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}

	snap := t.world.Snapshot()
	if snap.Phase != client.PhasePlaying {
		return
	}

	t.mu.Lock()
	if snap.Tick <= t.lastHandledTick {
		t.mu.Unlock()
		return
	}
	t.lastHandledTick = snap.Tick
	if t.pendingQtyTick != snap.Tick {
		t.pendingQtyTick = snap.Tick
		clear(t.pendingQtyStore)
	}
	t.mu.Unlock()

	owned := snap.OwnedOutposts()
	if len(owned) == 0 {
		return
	}

	tickStart := time.Now()

	// Refresh live supplier usedCapacity before making contract decisions.
	supStart := time.Now()
	if suppliers, err := t.api.GetSuppliers(ctx); err == nil && len(suppliers) > 0 {
		t.world.ApplySuppliers(suppliers)
		snap = t.world.Snapshot()
	}
	supDur := time.Since(supStart)
	t.cfg.Metrics.Record("suppliers_fetch", supDur)

	// 0. Update adaptive per-supplier queue premiums from observed QUEUED stalls and ACTIVE activations.
	t.updateSupplierQueueFeedback(snap)

	// 1. Cancel QUEUED contracts only when about to expire (0 deliveries left) or strictly below 80% refund break-even.
	cancelStart := time.Now()
	cancelledIDs, refundedCash := t.cancelUnprofitableQueuedContracts(ctx, snap)
	cancelDur := time.Since(cancelStart)
	t.cfg.Metrics.Record("cancel_queued", cancelDur)

	// 2. Price every owned store based on next tick's available inventory, demand, and rating feedback.
	priceStart := time.Now()
	pricesUpdated := t.updateAllPrices(ctx, snap, owned)
	priceDur := time.Since(priceStart)
	t.cfg.Metrics.Record("pricing_tick", priceDur)

	// 3. Submit supplier contracts for stores needing stock on tick+2 onward, immediately excluding
	//    any contracts cancelled above and crediting their 80% refund so zero ticks are wasted.
	contractStart := time.Now()
	contractsSubmitted := t.manageContracts(ctx, snap, owned, cancelledIDs, refundedCash)
	contractDur := time.Since(contractStart)
	t.cfg.Metrics.Record("contracts_tick", contractDur)

	totalDur := time.Since(tickStart)
	t.cfg.Metrics.Record("trading_tick", totalDur)

	slog.Info("timing: trading tick",
		"tick", snap.Tick,
		"total", telemetry.FormatDuration(totalDur),
		"suppliersFetch", telemetry.FormatDuration(supDur),
		"cancel", telemetry.FormatDuration(cancelDur),
		"cancelled", len(cancelledIDs),
		"pricing", telemetry.FormatDuration(priceDur),
		"pricesUpdated", pricesUpdated,
		"contracts", telemetry.FormatDuration(contractDur),
		"contractsSubmitted", contractsSubmitted,
	)
}

func (t *Trader) updateSupplierQueueFeedback(snap world.Snapshot) {
	supByID := make(map[int64]client.Supplier, len(snap.Supply.Suppliers))
	for _, s := range snap.Supply.Suppliers {
		supByID[s.ID] = s
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	for _, c := range snap.Contracts {
		submittedTick := c.EndTick - int64(c.DurationTicks)
		switch c.Status {
		case client.ContractStatusQueued:
			// Contract survived at least one queue tick without activating -> supplier is congested at this price.
			if snap.Tick > submittedTick && !t.seenStalledContract[c.ContractID] {
				t.seenStalledContract[c.ContractID] = true
				if t.supplierBump[c.SupplierID] < t.cfg.MaxAdaptiveBump {
					t.supplierBump[c.SupplierID]++
				}
			}
		case client.ContractStatusActive:
			// Contract activated cleanly on its first eligible tick -> gently decay premium if drill isn't maxed out.
			if c.StartTick != nil && *c.StartTick == snap.Tick && *c.StartTick == submittedTick+1 {
				if bump := t.supplierBump[c.SupplierID]; bump > 0 {
					sup, ok := supByID[c.SupplierID]
					if !ok || sup.CapacityPerTick <= 0 || float64(sup.UsedCapacity)/float64(sup.CapacityPerTick) < 0.85 {
						t.supplierBump[c.SupplierID] = bump - 1
					}
				}
			}
		}
	}
}

func (t *Trader) cancelUnprofitableQueuedContracts(ctx context.Context, snap world.Snapshot) (map[int64]bool, int64) {
	params := t.estimator.Params()
	reservationPrice := params.DemandElasticityK * snap.Supply.AvgWholesale
	wholesaleCost := t.estimator.EstimateWholesaleCost(snap)
	dur := t.effectiveContractDuration(params)
	effCost := wholesaleCost
	if dur >= 2 {
		effCost = wholesaleCost * float64(dur) / float64(dur-1)
	}
	defaultRetailPrice := (reservationPrice + effCost) / 2.0

	cancelledIDs := make(map[int64]bool)
	var refundedCash int64

	for _, c := range snap.Contracts {
		if c.Status != client.ContractStatusQueued {
			continue
		}
		// Maximum deliveries left if this contract activates on the very next tick (tick+1):
		// activating at tick+1 delivers on tick+2 .. endTick -> endTick - (tick + 1) deliveries.
		dMax := int(c.EndTick - (snap.Tick + 1))
		aboutToExpire := dMax <= 0

		estRetail := defaultRetailPrice
		t.mu.Lock()
		if tr, ok := t.stores[c.StoreID]; ok && tr.lastSentPrice > 0 && float64(tr.lastSentPrice) < reservationPrice {
			estRetail = float64(tr.lastSentPrice)
		}
		t.mu.Unlock()

		// For a QUEUED contract, cancellation refunds 80% regardless of which tick you cancel on
		// (up to endTick-1). Only cancel early when even best-case remaining deliveries earn less
		// than the 80% refund!
		bestCaseRevPerUnit := float64(dMax) * estRetail
		cancelRefundPerUnit := 0.80 * float64(c.DurationTicks) * float64(c.OfferedPrice)
		belowBreakEven := !aboutToExpire && estRetail > 0 && bestCaseRevPerUnit < cancelRefundPerUnit

		if !aboutToExpire && !belowBreakEven {
			continue
		}

		reason := "best-case remaining deliveries below 80% cancel refund"
		if aboutToExpire {
			reason = "expiring next tick without activation (recover 80% refund)"
		}
		refund := (c.OfferedPrice * int64(c.QuantityPerTick) * int64(c.DurationTicks)) * 80 / 100

		if t.cfg.DryRun {
			slog.Info("dry-run: would cancel queued contract",
				"contractId", c.ContractID, "supplier", c.SupplierName, "storeId", c.StoreID, "dMax", dMax, "reason", reason)
			cancelledIDs[c.ContractID] = true
			refundedCash += refund
			continue
		}
		if err := t.api.CancelContract(ctx, c.ContractID); err != nil {
			slog.Warn("failed to cancel queued contract",
				"contractId", c.ContractID, "err", err)
			continue
		}
		cancelledIDs[c.ContractID] = true
		refundedCash += refund
		slog.Info("cancelled queued contract",
			"contractId", c.ContractID, "supplier", c.SupplierName, "storeId", c.StoreID, "dMax", dMax, "estRefund", refund, "reason", reason)
	}
	return cancelledIDs, refundedCash
}

func (t *Trader) updateAllPrices(ctx context.Context, snap world.Snapshot, owned []world.Outpost) int {
	params := t.estimator.Params()
	reservationPrice := params.DemandElasticityK * snap.Supply.AvgWholesale
	if reservationPrice <= 0 {
		return 0
	}

	invByStore := inventoryMap(snap)
	knownEnd, ticksRemaining := t.remainingTicks(params, snap.Tick)
	horizonEndTick := int64(0)
	if knownEnd {
		horizonEndTick = int64(params.PlayingTicks)
	}

	wholesaleCost := t.estimator.EstimateWholesaleCost(snap)
	duration := t.effectiveContractDuration(params)
	effectiveCost := wholesaleCost
	if duration >= 2 {
		effectiveCost = wholesaleCost * float64(duration) / float64(duration-1)
	}

	updated := 0
	for _, store := range owned {
		if store.ID <= 0 {
			continue
		}

		currentInv := invByStore[store.ID]
		activeNextTick, futureActiveUnits := activeDeliveries(snap, store.ID, snap.Tick, horizonEndTick)
		stockNextTick := currentInv + activeNextTick
		if store.ShelfCapacity > 0 && stockNextTick > store.ShelfCapacity {
			stockNextTick = store.ShelfCapacity
		}

		customers, hasCompetition := liveStoreCustomers(snap, store, t.estimator)
		maxDemand := customers * params.DemandPerCustomer

		allowRatingDefense := !t.cfg.DisableRatingDefense && (!knownEnd || ticksRemaining > 8)

		// Update adaptive competitive price offset from observed rating delta.
		t.mu.Lock()
		tr := t.trackerLocked(store.ID)
		if tr.hasPrevRating && hasCompetition && snap.Tick > 0 && tr.prevStock > 0 {
			deltaRating := store.Rating - tr.prevRating
			// When we had stock, fulfillment contributes up to +0.004. A negative net rating delta
			// signals rivals are pricing noticeably below us in shared zones.
			if deltaRating < -0.002 && allowRatingDefense {
				tr.priceOffset -= 1.5
			} else if deltaRating > 0.006 && allowRatingDefense {
				tr.priceOffset += 0.5
			}
		}
		pStar := (reservationPrice + effectiveCost) / 2.0
		minOffset := -0.22 * pStar
		maxOffset := 0.06 * pStar
		if tr.priceOffset < minOffset {
			tr.priceOffset = minOffset
		} else if tr.priceOffset > maxOffset {
			tr.priceOffset = maxOffset
		}
		offset := tr.priceOffset
		if t.cfg.DisableRatingDefense {
			offset = 0
		}
		tr.prevRating = store.Rating
		tr.hasPrevRating = true
		tr.prevStock = currentInv
		t.mu.Unlock()

		earlyDiscount := 0.0
		if hasCompetition && t.cfg.EarlyDiscountTicks > 0 && int(snap.Tick) < t.cfg.EarlyDiscountTicks && t.cfg.EarlyDiscountFraction > 0 {
			earlyDiscount = t.cfg.EarlyDiscountFraction
		}

		targetPrice, reason := computeStorePrice(priceInputs{
			stockNextTick:      stockNextTick,
			totalSellableStock: currentInv + futureActiveUnits,
			maxDemand:          maxDemand,
			reservationPrice:   reservationPrice,
			effectiveCost:      effectiveCost,
			minSupplierPrice:   float64(snap.Supply.MinPrice),
			knownEnd:           knownEnd,
			ticksRemaining:     ticksRemaining,
			hasCompetition:     hasCompetition,
			competitiveOffset:  offset,
			earlyDiscountFrac:  earlyDiscount,
			priceBias:          t.cfg.PriceBias,
			allowRatingDefense: allowRatingDefense,
		})

		if t.applyPrice(ctx, store.ID, store.Name, targetPrice, reason) {
			updated++
		}
	}
	return updated
}

type priceInputs struct {
	stockNextTick      int
	totalSellableStock int
	maxDemand          float64
	reservationPrice   float64
	effectiveCost      float64
	minSupplierPrice   float64
	knownEnd           bool
	ticksRemaining     int
	hasCompetition     bool
	competitiveOffset  float64
	earlyDiscountFrac  float64
	priceBias          int64
	allowRatingDefense bool
}

func computeStorePrice(in priceInputs) (int64, string) {
	shieldPrice := clampPrice(int64(math.Ceil(in.reservationPrice)))
	if in.stockNextTick <= 0 || in.maxDemand <= 0 {
		return shieldPrice, "stockout shield (0 stock next tick -> 0 willing demand)"
	}

	pStar := (in.reservationPrice + in.effectiveCost) / 2.0
	basePrice := pStar + float64(in.priceBias)
	reason := "profit-optimal p*"
	if in.priceBias > 0 {
		reason = "margin-harvest biased price"
	} else if in.priceBias < 0 {
		reason = "volume-biased price"
	}

	// Early rating-building phase (used by long-term compounding strategy in contested zones).
	if in.hasCompetition && in.earlyDiscountFrac > 0 {
		discounted := pStar * (1.0 - in.earlyDiscountFrac)
		floor := in.effectiveCost + 2.0
		if discounted < floor {
			discounted = floor
		}
		if discounted < basePrice {
			basePrice = discounted
			reason = "early rating-building competitive discount"
		}
	}

	// Defend rating early/mid game when competing in shared zones; harvest pure margin late game
	// (only if game end is known).
	if in.hasCompetition && in.allowRatingDefense && in.competitiveOffset != 0 {
		adjusted := basePrice + in.competitiveOffset
		floor := math.Max(in.effectiveCost+3.0, 0.78*pStar)
		if adjusted < floor {
			adjusted = floor
		}
		if adjusted > pStar+3.0 {
			adjusted = pStar + 3.0
		}
		basePrice = adjusted
		reason = "competitive rating-balanced price"
	}

	// End-of-game clearance (last 3 ticks when game length is known): convert excess inventory to cash above salvage.
	if in.knownEnd && in.ticksRemaining <= 3 && in.ticksRemaining >= 1 {
		targetPerTick := float64(in.totalSellableStock) / float64(in.ticksRemaining)
		willingAtBase := in.maxDemand * math.Max(0, 1.0-basePrice/in.reservationPrice)
		if targetPerTick > willingAtBase && targetPerTick > 0 {
			clearPrice := in.reservationPrice * (1.0 - targetPerTick/in.maxDemand)
			salvageFloor := in.minSupplierPrice + 2.0
			if clearPrice < salvageFloor {
				clearPrice = salvageFloor
			}
			if clearPrice < basePrice {
				basePrice = clearPrice
				reason = "end-of-game inventory clearance"
			}
		}
	}

	// Inventory-constrained stockout shield: if willing demand exceeds available stock next tick,
	// raise price to the market-clearing level so we earn higher margin AND 100% fulfillment (+0.004 rating).
	willingAtBase := in.maxDemand * math.Max(0, 1.0-basePrice/in.reservationPrice)
	if willingAtBase > float64(in.stockNextTick) {
		clearStockPrice := in.reservationPrice * (1.0 - float64(in.stockNextTick)/in.maxDemand)
		price := clampPrice(int64(math.Ceil(clearStockPrice)))
		// Keep strictly below reservation price when we have stock to sell.
		maxSelling := int64(math.Floor(in.reservationPrice))
		if float64(maxSelling) >= in.reservationPrice {
			maxSelling--
		}
		if maxSelling >= 1 && price > maxSelling {
			price = maxSelling
		}
		return clampPrice(price), "inventory-clearing price (100% fulfillment, max margin)"
	}

	price := clampPrice(int64(math.Round(basePrice)))
	maxSelling := int64(math.Floor(in.reservationPrice))
	if float64(maxSelling) >= in.reservationPrice {
		maxSelling--
	}
	if maxSelling >= 1 && price > maxSelling {
		price = maxSelling
	}
	return clampPrice(price), reason
}

func (t *Trader) manageContracts(
	ctx context.Context,
	snap world.Snapshot,
	owned []world.Outpost,
	cancelledIDs map[int64]bool,
	refundedCash int64,
) int {
	params := t.estimator.Params()
	if len(snap.Supply.Suppliers) == 0 {
		return 0
	}

	knownEnd, ticksRemaining := t.remainingTicks(params, snap.Tick)
	// When the exact game length is known, a contract submitted at currentTick delivers starting
	// at currentTick+2; if fewer than 2 ticks remain, it can never deliver.
	if knownEnd && ticksRemaining < 2 {
		return 0
	}

	reservationPrice := params.DemandElasticityK * snap.Supply.AvgWholesale
	if reservationPrice <= 0 {
		return 0
	}

	duration := t.effectiveContractDuration(params)
	if knownEnd && duration > ticksRemaining {
		duration = ticksRemaining
	}
	if duration < 2 {
		return 0
	}
	deliveries := duration - 1
	submitted := 0
	horizonEndTick := int64(0)
	if knownEnd {
		horizonEndTick = int64(params.PlayingTicks)
	}

	// Sort owned stores by descending profit potential so cash goes to the best store first if tight.
	stores := append([]world.Outpost(nil), owned...)
	sort.Slice(stores, func(i, j int) bool {
		vi, _ := t.estimator.ValueOutpost(snap, stores[i].Name)
		vj, _ := t.estimator.ValueOutpost(snap, stores[j].Name)
		if vi.ProfitPerTick != vj.ProfitPerTick {
			return vi.ProfitPerTick > vj.ProfitPerTick
		}
		return stores[i].ID < stores[j].ID
	})

	// Snapshot adaptive queue bumps per supplier.
	t.mu.Lock()
	bumps := make(map[int64]int64, len(t.supplierBump))
	for id, b := range t.supplierBump {
		bumps[id] = b
	}
	t.mu.Unlock()

	// Compute open capacity per supplier, subtracting any exposed queued demand so we avoid jammed drills.
	availCap := make(map[int64]int, len(snap.Supply.Suppliers))
	for _, s := range snap.Supply.Suppliers {
		rem := s.CapacityPerTick - s.UsedCapacity
		if s.QueuedQuantity != nil && *s.QueuedQuantity > 0 {
			rem -= int(*s.QueuedQuantity)
		}
		if rem < 0 {
			rem = 0
		}
		availCap[s.ID] = rem
	}

	// Sort suppliers by effective offer price (listed + learned queue bump) ascending,
	// breaking ties in favor of suppliers with MORE open capacity so teams naturally spread out.
	suppliers := append([]client.Supplier(nil), snap.Supply.Suppliers...)
	sort.Slice(suppliers, func(i, j int) bool {
		pi := suppliers[i].PricePerUnit + bumps[suppliers[i].ID]
		pj := suppliers[j].PricePerUnit + bumps[suppliers[j].ID]
		if pi != pj {
			return pi < pj
		}
		if availCap[suppliers[i].ID] != availCap[suppliers[j].ID] {
			return availCap[suppliers[i].ID] > availCap[suppliers[j].ID]
		}
		return suppliers[i].ID < suppliers[j].ID
	})

	availableCash := snap.Balance + refundedCash
	invByStore := inventoryMap(snap)

	type storeOrderPlan struct {
		store     world.Outpost
		neededQty int
		estCost   int64
	}
	baseWholesalePrice := suppliers[0].PricePerUnit + bumps[suppliers[0].ID]
	if baseWholesalePrice < 1 {
		baseWholesalePrice = 1
	}
	minOneUnitCost := baseWholesalePrice * int64(duration)

	plans := make([]storeOrderPlan, 0, len(stores))
	var totalEstCost int64

	for _, store := range stores {
		if store.ID <= 0 || availableCash <= 0 {
			continue
		}

		currentInv := invByStore[store.ID]
		customers, _ := liveStoreCustomers(snap, store, t.estimator)
		maxDemand := customers * params.DemandPerCustomer
		if maxDemand <= 0 {
			continue
		}

		// Estimate steady-state selling rate at unconstrained profit-optimal price.
		baseWholesale := float64(baseWholesalePrice)
		estEffCost := baseWholesale * float64(duration) / float64(deliveries)
		pStar := (reservationPrice + estEffCost) / 2.0
		if pStar >= reservationPrice {
			continue
		}
		targetSalesPerTick := maxDemand * math.Max(0, 1.0-pStar/reservationPrice)
		if store.ShelfCapacity > 0 && targetSalesPerTick > float64(store.ShelfCapacity) {
			targetSalesPerTick = float64(store.ShelfCapacity)
		}
		if targetSalesPerTick < 1 {
			continue
		}

		// Measure existing contract pipeline for tick+2 (excluding contracts cancelled this tick)
		// and total remaining sellable units for the rest of the game (when game end is known).
		activeAtT2, queuedAtT2, guaranteedRestOfGame := pipelineCoverage(snap, store.ID, snap.Tick, horizonEndTick, cancelledIDs)
		t.mu.Lock()
		pendingNow := t.pendingQtyStore[store.ID]
		t.mu.Unlock()
		coveredAtT2 := activeAtT2 + queuedAtT2 + pendingNow

		// End-of-game cutoff (only when game length is known): never buy more total units than we can sell.
		remainingGameNeed := 0
		if knownEnd {
			sellableRestOfGame := int(math.Ceil(targetSalesPerTick * float64(ticksRemaining)))
			remainingGameNeed = sellableRestOfGame - (currentInv + guaranteedRestOfGame + pendingNow*deliveries)
			if remainingGameNeed <= 0 {
				continue
			}
		}

		// Compute desired per-tick inflow with a modest shelf safety buffer.
		targetBuffer := targetSalesPerTick * t.cfg.SafetyBufferFraction
		if store.ShelfCapacity > 0 && targetBuffer > float64(store.ShelfCapacity)*0.25 {
			targetBuffer = float64(store.ShelfCapacity) * 0.25
		}
		bufferAdj := (targetBuffer - float64(currentInv)) / float64(deliveries)
		if bufferAdj < -0.5*targetSalesPerTick {
			bufferAdj = -0.5 * targetSalesPerTick
		} else if bufferAdj > 0.4*targetSalesPerTick {
			bufferAdj = 0.4 * targetSalesPerTick
		}

		desiredPerTick := int(math.Ceil(targetSalesPerTick + bufferAdj))
		neededQty := desiredPerTick - coveredAtT2

		// Never order more per tick than needed to cover the rest of the game (when end is known).
		if knownEnd {
			maxGameQty := int(math.Ceil(float64(remainingGameNeed) / float64(deliveries)))
			if neededQty > maxGameQty {
				neededQty = maxGameQty
			}
		}

		// Hard shelf-capacity protection: incoming deliveries at tick+2 must never exceed shelf capacity.
		if store.ShelfCapacity > 0 {
			maxSafe := store.ShelfCapacity - coveredAtT2
			if neededQty > maxSafe {
				neededQty = maxSafe
			}
		}

		if neededQty <= 0 {
			continue
		}
		// Avoid spamming tiny top-up contracts when we already have >= 85% coverage at tick+2.
		if coveredAtT2 > 0 && float64(neededQty) < 0.15*targetSalesPerTick {
			continue
		}

		estCost := int64(neededQty) * minOneUnitCost
		plans = append(plans, storeOrderPlan{
			store:     store,
			neededQty: neededQty,
			estCost:   estCost,
		})
		totalEstCost += estCost
	}

	remainingEstCost := totalEstCost
	for idx, plan := range plans {
		if availableCash <= 0 {
			break
		}
		store := plan.store
		storeCash := availableCash
		// When starting cash is tight across multiple stores, allocate proportionally so every owned
		// store launches with stock (higher clearing-price revenue & no empty-shelf rating penalty).
		if totalEstCost > availableCash && remainingEstCost > 0 && idx < len(plans)-1 {
			share := int64(math.Floor(float64(availableCash) * (float64(plan.estCost) / float64(remainingEstCost))))
			if share >= minOneUnitCost {
				storeCash = share
			}
		}
		remainingEstCost -= plan.estCost

		// Allocate neededQty across suppliers:
		// Pass 1 uses cheapest suppliers with open capacity (adding any learned queue bump).
		// Pass 2 (only if all drills are congested) bids competitively above listed+bump and splits
		// large orders into smaller chunks so partial freed capacity activates immediately.
		remainingToOrder := plan.neededQty

		// Pass 1: open capacity sorted by effective offer price.
		for _, sup := range suppliers {
			if remainingToOrder <= 0 || storeCash <= 0 {
				break
			}
			free := availCap[sup.ID]
			if free <= 0 {
				continue
			}
			qty := remainingToOrder
			if qty > free {
				qty = free
			}
			if qty > sup.CapacityPerTick {
				qty = sup.CapacityPerTick
			}
			bump := bumps[sup.ID]
			if t.cfg.ProactiveQueueBump > bump {
				bump = t.cfg.ProactiveQueueBump
			}
			offeredPrice := sup.PricePerUnit + bump
			usedDur := t.effectiveContractDuration(params)
			if knownEnd && usedDur > ticksRemaining {
				usedDur = ticksRemaining
			}
			if !isContractProfitable(offeredPrice, usedDur, reservationPrice) {
				continue
			}
			qty = capQtyByCash(qty, offeredPrice, usedDur, storeCash)
			if qty <= 0 {
				continue
			}

			// Chunk large orders when a drill has prior congestion so all-or-nothing activation
			// can still grab partial freed capacity.
			chunks := []int{qty}
			if bump > 0 && qty > 80 {
				chunks = splitOrderChunks(qty, maxInt(40, sup.CapacityPerTick/8), 3)
			}
			for _, chunkQty := range chunks {
				if storeCash <= 0 {
					break
				}
				chunkQty = capQtyByCash(chunkQty, offeredPrice, usedDur, storeCash)
				if chunkQty <= 0 {
					break
				}
				if actualQty, actualDur, ok := t.submitOrderWithAdapt(ctx, store, sup, chunkQty, offeredPrice, usedDur, reservationPrice, storeCash); ok {
					cost := offeredPrice * int64(actualQty) * int64(actualDur)
					storeCash -= cost
					availableCash -= cost
					availCap[sup.ID] -= actualQty
					remainingToOrder -= actualQty
					submitted++
					t.mu.Lock()
					t.pendingQtyStore[store.ID] += actualQty
					t.mu.Unlock()
				}
			}
		}

		// Pass 2: if suppliers are congested and we still have uncovered need, outbid listed-price
		// rivals and split into smaller chunks so activation succeeds as soon as capacity frees up.
		if remainingToOrder > 0 && storeCash > 0 {
			for _, sup := range suppliers {
				if remainingToOrder <= 0 || storeCash <= 0 {
					break
				}
				if sup.CapacityPerTick <= 0 {
					continue
				}
				qty := remainingToOrder
				if qty > sup.CapacityPerTick {
					qty = sup.CapacityPerTick
				}
				premium := t.cfg.QueuePremium
				if bumps[sup.ID]+1 > premium {
					premium = bumps[sup.ID] + 1
				}
				offeredPrice := sup.PricePerUnit + premium
				usedDur := t.effectiveContractDuration(params)
				if knownEnd && usedDur > ticksRemaining {
					usedDur = ticksRemaining
				}
				if !isContractProfitable(offeredPrice, usedDur, reservationPrice) {
					continue
				}
				qty = capQtyByCash(qty, offeredPrice, usedDur, storeCash)
				if qty <= 0 {
					continue
				}
				chunks := splitOrderChunks(qty, maxInt(40, sup.CapacityPerTick/8), 3)
				for _, chunkQty := range chunks {
					if storeCash <= 0 {
						break
					}
					chunkQty = capQtyByCash(chunkQty, offeredPrice, usedDur, storeCash)
					if chunkQty <= 0 {
						break
					}
					if actualQty, actualDur, ok := t.submitOrderWithAdapt(ctx, store, sup, chunkQty, offeredPrice, usedDur, reservationPrice, storeCash); ok {
						cost := offeredPrice * int64(actualQty) * int64(actualDur)
						storeCash -= cost
						availableCash -= cost
						remainingToOrder -= actualQty
						submitted++
						t.mu.Lock()
						t.pendingQtyStore[store.ID] += actualQty
						t.mu.Unlock()
					}
				}
			}
		}
	}
	return submitted
}

func (t *Trader) remainingTicks(params valuation.Params, currentTick int64) (knownEnd bool, remaining int) {
	if !params.KnownPlayingTicks {
		return false, 0
	}
	t.mu.Lock()
	alreadyExceeded := t.exceededPlayingTicks
	if !alreadyExceeded && currentTick >= int64(params.PlayingTicks) {
		t.exceededPlayingTicks = true
		alreadyExceeded = true
		slog.Warn("game exceeded configured playingTicks; switching to unbounded trading until FINISHED",
			"tick", currentTick, "configuredPlayingTicks", params.PlayingTicks)
	}
	t.mu.Unlock()
	if alreadyExceeded {
		return false, 0
	}
	rem := params.PlayingTicks - int(currentTick)
	if rem < 1 {
		rem = 1
	}
	return true, rem
}

func (t *Trader) effectiveContractDuration(params valuation.Params) int {
	dur := params.MaxContractDuration()
	if t.cfg.PreferredMaxDuration >= 2 && t.cfg.PreferredMaxDuration < dur {
		dur = t.cfg.PreferredMaxDuration
	}
	t.mu.Lock()
	learned := t.learnedMaxDuration
	t.mu.Unlock()
	if learned > 0 && learned < dur {
		dur = learned
	}
	return dur
}

func (t *Trader) submitOrderWithAdapt(
	ctx context.Context,
	store world.Outpost,
	sup client.Supplier,
	qty int,
	offeredPrice int64,
	duration int,
	reservationPrice float64,
	availableCash int64,
) (int, int, bool) {
	err := t.submitOrder(ctx, store, sup, qty, offeredPrice, duration)
	if err == nil {
		return qty, duration, true
	}
	limit, ok := parseMaxDurationLimit(err)
	if !ok || limit <= 0 || limit >= duration {
		return 0, 0, false
	}

	t.mu.Lock()
	if t.learnedMaxDuration == 0 || limit < t.learnedMaxDuration {
		t.learnedMaxDuration = limit
	}
	t.mu.Unlock()
	slog.Info("adapted to server max contract duration limit",
		"previousDuration", duration, "serverMaxDuration", limit)

	if !isContractProfitable(offeredPrice, limit, reservationPrice) {
		return 0, 0, false
	}
	retryQty := capQtyByCash(qty, offeredPrice, limit, availableCash)
	if retryQty <= 0 {
		return 0, 0, false
	}
	if retryErr := t.submitOrder(ctx, store, sup, retryQty, offeredPrice, limit); retryErr != nil {
		return 0, 0, false
	}
	return retryQty, limit, true
}

func parseMaxDurationLimit(err error) (int, bool) {
	if err == nil {
		return 0, false
	}
	m := maxDurationLimitRe.FindStringSubmatch(err.Error())
	if len(m) != 2 {
		return 0, false
	}
	n, convErr := strconv.Atoi(m[1])
	if convErr != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

func (t *Trader) submitOrder(
	ctx context.Context,
	store world.Outpost,
	sup client.Supplier,
	qty int,
	offeredPrice int64,
	duration int,
) error {
	totalCost := offeredPrice * int64(qty) * int64(duration)
	if t.cfg.DryRun {
		slog.Info("dry-run: would submit supplier contract",
			"store", store.Name,
			"supplier", sup.Name,
			"qtyPerTick", qty,
			"offeredPrice", offeredPrice,
			"listedPrice", sup.PricePerUnit,
			"durationTicks", duration,
			"totalCost", totalCost,
		)
		return nil
	}

	started := time.Now()
	err := t.api.SubmitContract(ctx, client.ContractRequest{
		SupplierID:      sup.ID,
		StoreID:         store.ID,
		QuantityPerTick: qty,
		OfferedPrice:    offeredPrice,
		DurationTicks:   duration,
	})
	httpDur := time.Since(started)
	t.cfg.Metrics.Record("contract_http", httpDur)
	if err != nil {
		slog.Warn("contract submission failed",
			"store", store.Name,
			"supplier", sup.Name,
			"qtyPerTick", qty,
			"offeredPrice", offeredPrice,
			"durationTicks", duration,
			"httpTime", telemetry.FormatDuration(httpDur),
			"err", err,
		)
		return err
	}

	slog.Info("submitted supplier contract",
		"store", store.Name,
		"supplier", sup.Name,
		"qtyPerTick", qty,
		"offeredPrice", offeredPrice,
		"listedPrice", sup.PricePerUnit,
		"durationTicks", duration,
		"totalCost", totalCost,
		"httpTime", telemetry.FormatDuration(httpDur),
	)
	return nil
}

func (t *Trader) applyPrice(ctx context.Context, storeID int64, storeName string, price int64, reason string) bool {
	t.mu.Lock()
	tr := t.trackerLocked(storeID)
	if tr.lastSentPrice == price {
		t.mu.Unlock()
		return false
	}
	t.mu.Unlock()

	if t.cfg.DryRun {
		t.mu.Lock()
		t.trackerLocked(storeID).lastSentPrice = price
		t.mu.Unlock()
		slog.Info("dry-run: would set store price",
			"store", storeName, "storeId", storeID, "price", price, "reason", reason)
		return true
	}

	started := time.Now()
	err := t.api.SetPricing(ctx, storeID, client.PricingRequest{
		ProductCategory: client.ProductCategoryProduce,
		QualityTier:     client.QualityTierStandard,
		Price:           price,
	})
	httpDur := time.Since(started)
	t.cfg.Metrics.Record("pricing_http", httpDur)
	if err != nil {
		slog.Warn("failed to set store price",
			"store", storeName, "storeId", storeID, "price", price, "httpTime", telemetry.FormatDuration(httpDur), "err", err)
		return false
	}

	t.mu.Lock()
	t.trackerLocked(storeID).lastSentPrice = price
	t.mu.Unlock()

	slog.Info("updated store price",
		"store", storeName, "storeId", storeID, "price", price, "httpTime", telemetry.FormatDuration(httpDur), "reason", reason)
	return true
}

func (t *Trader) trackerLocked(storeID int64) *storeTracker {
	tr, ok := t.stores[storeID]
	if !ok {
		tr = &storeTracker{}
		t.stores[storeID] = tr
	}
	return tr
}

// liveStoreCustomers mirrors SimulationEngine.simulateShopping's exact rating-weighted
// customer split across owned stores in each served zone.
func liveStoreCustomers(snap world.Snapshot, store world.Outpost, est *valuation.Estimator) (customers float64, hasCompetition bool) {
	if len(store.Zones) == 0 {
		if val, ok := est.ValueOutpost(snap, store.Name); ok {
			return val.ExpectedCustomers, true
		}
		return 0, false
	}

	storeRating := store.Rating
	if storeRating <= 0 {
		storeRating = 3.0
	}

	for _, zoneName := range store.Zones {
		zone, ok := snap.ZonesByName[zoneName]
		if !ok || zone.Population <= 0 {
			continue
		}
		var totalRating float64
		ownedInZone := 0
		for _, peerName := range zone.StoreNames {
			peer, exists := snap.OutpostsByName[peerName]
			if !exists || peer.Owner == "" {
				continue
			}
			ownedInZone++
			r := peer.Rating
			if r <= 0 {
				r = 3.0
			}
			totalRating += r
		}
		if ownedInZone >= 2 {
			hasCompetition = true
		}
		if totalRating <= 0 {
			customers += float64(zone.Population)
		} else {
			customers += math.Round(float64(zone.Population) * storeRating / totalRating)
		}
	}
	return customers, hasCompetition
}

func inventoryMap(snap world.Snapshot) map[int64]int {
	m := make(map[int64]int, len(snap.MyStores))
	for _, st := range snap.MyStores {
		qty := st.UsedShelfSpace
		if qty == 0 && len(st.Inventory) > 0 {
			for _, item := range st.Inventory {
				qty += item.Quantity
			}
		}
		m[st.StoreID] = qty
	}
	return m
}

// activeDeliveries returns (delivery on tick+1, total remaining deliveries from tick+1..horizonEndTick)
// for currently ACTIVE contracts on storeID. When horizonEndTick <= 0, no end-of-game cap is applied.
func activeDeliveries(snap world.Snapshot, storeID, currentTick, horizonEndTick int64) (nextTick int, totalRemaining int) {
	for _, c := range snap.Contracts {
		if c.StoreID != storeID || c.Status != client.ContractStatusActive {
			continue
		}
		if c.EndTick >= currentTick+1 {
			nextTick += c.QuantityPerTick
			lastDelivery := c.EndTick
			if horizonEndTick > 0 && lastDelivery > horizonEndTick {
				lastDelivery = horizonEndTick
			}
			if lastDelivery >= currentTick+1 {
				totalRemaining += c.QuantityPerTick * int(lastDelivery-currentTick)
			}
		}
	}
	return nextTick, totalRemaining
}

// pipelineCoverage returns (active qty delivering at tick+2, queued qty eligible at tick+2,
// total expected units delivered across active+queued contracts through horizonEndTick).
// When horizonEndTick <= 0, no end-of-game cap is applied. Any contract ID in excludedIDs is skipped.
func pipelineCoverage(snap world.Snapshot, storeID, currentTick, horizonEndTick int64, excludedIDs map[int64]bool) (activeAtT2, queuedAtT2, totalUnits int) {
	for _, c := range snap.Contracts {
		if c.StoreID != storeID || excludedIDs[c.ContractID] {
			continue
		}
		lastTick := c.EndTick
		if horizonEndTick > 0 && lastTick > horizonEndTick {
			lastTick = horizonEndTick
		}
		switch c.Status {
		case client.ContractStatusActive:
			if c.EndTick >= currentTick+2 {
				activeAtT2 += c.QuantityPerTick
			}
			if lastTick >= currentTick+1 {
				totalUnits += c.QuantityPerTick * int(lastTick-currentTick)
			}
		case client.ContractStatusQueued:
			if c.EndTick >= currentTick+2 {
				queuedAtT2 += c.QuantityPerTick
				if lastTick >= currentTick+2 {
					totalUnits += c.QuantityPerTick * int(lastTick-(currentTick+1))
				}
			}
		}
	}
	return activeAtT2, queuedAtT2, totalUnits
}

// splitOrderChunks splits qty into at most maxChunks roughly even pieces (each <= maxChunkQty
// when possible) so all-or-nothing activation can grab partial freed supplier capacity.
func splitOrderChunks(qty, maxChunkQty, maxChunks int) []int {
	if qty <= 0 {
		return nil
	}
	if maxChunkQty <= 0 || maxChunks <= 1 || qty <= maxChunkQty {
		return []int{qty}
	}
	n := (qty + maxChunkQty - 1) / maxChunkQty
	if n > maxChunks {
		n = maxChunks
	}
	base := qty / n
	rem := qty % n
	chunks := make([]int, n)
	for i := 0; i < n; i++ {
		chunks[i] = base
		if i < rem {
			chunks[i]++
		}
	}
	return chunks
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func isContractProfitable(offeredPrice int64, duration int, reservationPrice float64) bool {
	if duration < 2 || offeredPrice <= 0 {
		return false
	}
	effCost := float64(offeredPrice) * float64(duration) / float64(duration-1)
	// Profit-maximizing price is (R + effCost)/2; require positive margin above effective cost.
	return effCost+2.0 < reservationPrice
}

func capQtyByCash(qty int, offeredPrice int64, duration int, availableCash int64) int {
	costPerUnitOverDuration := offeredPrice * int64(duration)
	if costPerUnitOverDuration <= 0 {
		return 0
	}
	maxAff := int(availableCash / costPerUnitOverDuration)
	if qty > maxAff {
		return maxAff
	}
	return qty
}

func clampPrice(p int64) int64 {
	if p < 1 {
		return 1
	}
	if p > defaultMaxPrice {
		return defaultMaxPrice
	}
	return p
}
