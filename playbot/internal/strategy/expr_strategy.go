package strategy

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hackathon/playbot/internal/client"
	"github.com/hackathon/playbot/internal/game"
	"github.com/hackathon/playbot/internal/ml"
)

var maxDurRe = regexp.MustCompile(`limit of (\d+) ticks`)

type skuKey struct {
	Category string
	Tier     string
}

type skuStats struct {
	Key       skuKey
	AvgCost   float64
	MinCost   int64
	Suppliers []client.Supplier
}

type storeTelemetry struct {
	LastPrice      int64
	HasPrice       bool
	PrevRating     float64
	HasPrevRating  bool
	LastTickSold   int
	StockoutStreak int
}

type mapBaselines struct {
	Ready            bool
	PrimarySKU       skuStats
	ReservationPrice float64
	OptimalPrice     float64
	EstUnitMargin    float64
	AvgZonePop       float64
	AvgStoresPerZone float64
}

type pendingSubmission struct {
	StoreId         int64
	SupplierId      int64
	QuantityPerTick int
	OfferedPrice    int64
	DurationTicks   int
	Features        ml.ContractFeatures
}

type trackedContract struct {
	Contract        client.ContractState
	Features        ml.ContractFeatures
	Outcome         ml.ContractOutcome
	HasEverActive   bool
}

// ExprStrategy is a map-independent profit-maximizing strategy powered by
// configurable expr-lang formulas.
type ExprStrategy struct {
	cfgMgr *ConfigManager
	client *client.Client
	state  *game.State

	// Per-game runtime tracking (reset when a new game / reset is detected).
	lastGameTick          int64
	lastPhase             string
	learnedMaxContractDur int
	contractLimitHit      bool

	// Auction tracking.
	optimisticLeads map[int64]int64 // roundId -> endsAtEpochMs
	lastBidAt       map[int64]time.Time
	roundValuations map[int64]int64            // roundId -> cached maxValuation
	seenZoneStores  map[string]map[string]bool // zoneName -> set of storeNames seen in AuctionEvents
	baselines       mapBaselines

	// Store & contract tracking across ticks.
	telemetry         map[string]*storeTelemetry // key: "storeId:category:tier"
	prevContracts     []client.ContractState
	prevQty           map[int64]int // storeId -> usedShelfSpace at end of last handled tick
	experienceLogPath string
	mlModel           *ml.RandomForest
	pendingSubs       []pendingSubmission
	trackedContracts  map[int64]*trackedContract
}

// NewExpr creates a new ExprStrategy backed by cfgMgr.
func NewExpr(cfgMgr *ConfigManager, c *client.Client, s *game.State) *ExprStrategy {
	return &ExprStrategy{
		cfgMgr:           cfgMgr,
		client:           c,
		state:            s,
		optimisticLeads:  make(map[int64]int64),
		lastBidAt:        make(map[int64]time.Time),
		roundValuations:  make(map[int64]int64),
		seenZoneStores:   make(map[string]map[string]bool),
		telemetry:        make(map[string]*storeTelemetry),
		prevQty:          make(map[int64]int),
		trackedContracts: make(map[int64]*trackedContract),
	}
}

// SetExperienceLog enables appending completed contract outcomes to a JSONL file.
func (e *ExprStrategy) SetExperienceLog(path string) {
	e.experienceLogPath = path
}

// SetMLModel attaches a trained RandomForest model to score contract candidates.
func (e *ExprStrategy) SetMLModel(rf *ml.RandomForest) {
	e.mlModel = rf
}

// OnTick runs one decision cycle for the current game phase.
func (e *ExprStrategy) OnTick(ctx context.Context) {
	if reloaded, err := e.cfgMgr.MaybeReload(); err != nil {
		slog.Warn("failed to hot-reload strategy config", "err", err)
	} else if reloaded {
		slog.Info("hot-reloaded strategy config")
	}

	snap := e.state.Snapshot()
	if snap.Phase == "" {
		return
	}

	// Detect game reset / new game transition.
	if (e.lastPhase == "FINISHED" || e.lastPhase == "PLAYING") && (snap.Phase == "LOBBY" || snap.Phase == "AUCTION") {
		e.resetTracking()
	}
	if snap.Tick < e.lastGameTick {
		e.resetTracking()
	}
	e.lastPhase = snap.Phase

	switch snap.Phase {
	case "LOBBY":
		e.ensureInitialWorldDetails(ctx, snap)
		e.ensureMapBaselines(snap)
	case "AUCTION":
		e.ensureInitialWorldDetails(ctx, snap)
		e.ensureMapBaselines(snap)
		e.handleAuction(ctx, snap)
		e.ensureInitialAuctionPrices(ctx, snap)
	case "PLAYING":
		if snap.Tick <= e.lastGameTick {
			return
		}
		e.onPlayingTick(ctx, snap)
		e.lastGameTick = snap.Tick
	case "FINISHED":
		if e.lastGameTick >= 0 {
			e.flushTrackedContracts()
			e.logFinalPosition(snap)
			e.lastGameTick = -1
		}
	}
}

func (e *ExprStrategy) resetTracking() {
	e.lastGameTick = 0
	e.learnedMaxContractDur = 0
	e.contractLimitHit = false
	e.optimisticLeads = make(map[int64]int64)
	e.lastBidAt = make(map[int64]time.Time)
	e.roundValuations = make(map[int64]int64)
	e.seenZoneStores = make(map[string]map[string]bool)
	e.baselines = mapBaselines{}
	e.telemetry = make(map[string]*storeTelemetry)
	e.prevContracts = nil
	e.prevQty = make(map[int64]int)
	e.pendingSubs = nil
	e.trackedContracts = make(map[int64]*trackedContract)
}

// ensureInitialWorldDetails fetches GET /stores/{id} once for any store whose
// shelfCapacity is still unknown (useful during LOBBY/AUCTION).
func (e *ExprStrategy) ensureInitialWorldDetails(ctx context.Context, snap game.Snapshot) {
	for id, ws := range snap.WorldStores {
		if ws.ShelfCapacity > 0 {
			continue
		}
		detail, err := e.client.GetStore(ctx, id)
		if err != nil {
			slog.Debug("fetch store detail failed", "storeId", id, "err", err)
			return
		}
		e.state.ApplyStoreDetail(detail)
	}
}

func (e *ExprStrategy) discoverSKUs(suppliers []client.Supplier) []skuStats {
	byKey := make(map[skuKey][]client.Supplier)
	for _, s := range suppliers {
		k := skuKey{Category: s.ProductCategory, Tier: s.QualityTier}
		byKey[k] = append(byKey[k], s)
	}
	keys := make([]skuKey, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Category != keys[j].Category {
			return keys[i].Category < keys[j].Category
		}
		return keys[i].Tier < keys[j].Tier
	})

	out := make([]skuStats, 0, len(keys))
	for _, k := range keys {
		list := byKey[k]
		sort.Slice(list, func(i, j int) bool {
			if list[i].PricePerUnit != list[j].PricePerUnit {
				return list[i].PricePerUnit < list[j].PricePerUnit
			}
			return list[i].Id < list[j].Id
		})
		var sum int64
		minCost := list[0].PricePerUnit
		for _, s := range list {
			sum += s.PricePerUnit
			if s.PricePerUnit < minCost {
				minCost = s.PricePerUnit
			}
		}
		out = append(out, skuStats{
			Key:       k,
			AvgCost:   float64(sum) / float64(len(list)),
			MinCost:   minCost,
			Suppliers: list,
		})
	}
	return out
}

func (e *ExprStrategy) ensureMapBaselines(snap game.Snapshot) {
	if e.baselines.Ready {
		return
	}
	skus := e.discoverSKUs(snap.Suppliers)
	if len(skus) == 0 {
		return
	}
	cfg, _ := e.cfgMgr.Get()
	primarySKU := skus[0]
	reservationPrice := cfg.Game.DemandElasticityK * primarySKU.AvgCost
	optimalPrice := (reservationPrice + float64(primarySKU.MinCost)) / 2.0
	estUnitMargin := math.Max(0, optimalPrice-float64(primarySKU.MinCost))

	var sumPop float64
	for _, z := range snap.Zones {
		sumPop += float64(z.Population)
	}
	avgZonePop := 0.0
	if len(snap.Zones) > 0 {
		avgZonePop = sumPop / float64(len(snap.Zones))
	}
	avgStoresPerZone := math.Max(1.0, float64(max(1, len(snap.WorldStores)))/float64(max(1, len(snap.Zones))))

	e.baselines = mapBaselines{
		Ready:            true,
		PrimarySKU:       primarySKU,
		ReservationPrice: reservationPrice,
		OptimalPrice:     optimalPrice,
		EstUnitMargin:    estUnitMargin,
		AvgZonePop:       avgZonePop,
		AvgStoresPerZone: avgStoresPerZone,
	}
}

// --- AUCTION ---

func (e *ExprStrategy) handleAuction(ctx context.Context, snap game.Snapshot) {
	if len(snap.ActiveAuctions) == 0 || !e.baselines.Ready {
		return
	}
	primarySKU := e.baselines.PrimarySKU
	cfg, progs := e.cfgMgr.Get()

	// Clean up optimistic leads that are no longer open or where SSE confirmed someone else leads
	// after a reasonable propagation window.
	nowMs := time.Now().UnixMilli()
	for rId, endsAt := range e.optimisticLeads {
		a, open := snap.ActiveAuctions[rId]
		if !open || nowMs > endsAt+1000 {
			delete(e.optimisticLeads, rId)
			continue
		}
		if a.CurrentLeader == snap.TeamName {
			// Confirmed on SSE; keep tracked via ActiveAuctions directly.
			delete(e.optimisticLeads, rId)
		} else if lastAt, ok := e.lastBidAt[rId]; ok && time.Since(lastAt) > 600*time.Millisecond && a.CurrentLeader != "" {
			// Outbid after SSE had time to propagate.
			delete(e.optimisticLeads, rId)
		}
	}

	maxStores := 2
	startingBalance := snap.Balance
	roundDurationSec := 10
	minBid := int64(1)
	maxBid := int64(1_000_000)
	if snap.AuctionSettings != nil {
		if snap.AuctionSettings.MaxStoresPerTeam > 0 {
			maxStores = snap.AuctionSettings.MaxStoresPerTeam
		}
		if snap.AuctionSettings.StartingBalance > 0 {
			startingBalance = snap.AuctionSettings.StartingBalance
		}
		if snap.AuctionSettings.RoundDurationSeconds > 0 {
			roundDurationSec = snap.AuctionSettings.RoundDurationSeconds
		}
		if snap.AuctionSettings.MinBid > 0 {
			minBid = snap.AuctionSettings.MinBid
		}
		if snap.AuctionSettings.MaxBid > 0 {
			maxBid = snap.AuctionSettings.MaxBid
		}
	}

	// Count rounds we are currently leading (confirmed + optimistic).
	leadingCount := 0
	for rId, a := range snap.ActiveAuctions {
		if a.CurrentLeader == snap.TeamName {
			leadingCount++
		} else if _, opt := e.optimisticLeads[rId]; opt {
			leadingCount++
		}
	}

	remainingSlots := maxStores - (snap.WonStores + leadingCount)
	if remainingSlots <= 0 {
		return
	}

	// Respect client-side bid cooldown before iterating so we pick the best candidate
	// when a cooldown slot is actually ready.
	if !e.client.Limiter().CanBidNow() {
		return
	}

	// Record seen store -> zone memberships from open auction events.
	for _, a := range snap.ActiveAuctions {
		for _, zName := range a.ZoneNames {
			if e.seenZoneStores[zName] == nil {
				e.seenZoneStores[zName] = make(map[string]bool)
			}
			e.seenZoneStores[zName][a.StoreName] = true
		}
	}

	reserveCash := float64(startingBalance) * cfg.Auction.CashReserveFraction
	// Also keep enough cash for any rounds we are already leading in ZONE_PARALLEL.
	var committedOpenBid int64
	for rId, a := range snap.ActiveAuctions {
		if a.CurrentLeader == snap.TeamName {
			committedOpenBid += a.CurrentHighBid
		} else if _, opt := e.optimisticLeads[rId]; opt {
			committedOpenBid += a.CurrentHighBid + 1
		}
	}

	reservationPrice := e.baselines.ReservationPrice
	optimalPrice := e.baselines.OptimalPrice
	estUnitMargin := e.baselines.EstUnitMargin

	type candidate struct {
		auction      *client.AuctionEvent
		env          AuctionExprEnv
		maxValuation int64
		bidAmount    int64
	}
	var candidates []candidate

	avgStoresPerZone := e.baselines.AvgStoresPerZone

	for _, a := range snap.ActiveAuctions {
		if a.CurrentLeader == snap.TeamName {
			continue
		}
		if _, opt := e.optimisticLeads[a.RoundId]; opt {
			continue
		}
		msRemaining := float64(a.EndsAtEpochMs - nowMs)
		if msRemaining < float64(cfg.Auction.ReserveBufferMs) {
			continue
		}

		// Sum population across all zones served by this store.
		var totalZonePop float64
		var zoneStoreSum float64
		for _, zName := range a.ZoneNames {
			if zId, ok := snap.ZonesByName[zName]; ok {
				if z, ok := snap.Zones[zId]; ok {
					totalZonePop += float64(z.Population)
					if len(z.Stores) > 0 {
						zoneStoreSum += float64(len(z.Stores))
					} else {
						seenCount := float64(len(e.seenZoneStores[zName]))
						zoneStoreSum += math.Max(avgStoresPerZone, seenCount)
					}
				}
			}
		}
		zoneCount := float64(len(a.ZoneNames))
		if zoneCount == 0 && len(snap.Zones) > 0 {
			// Fallback if zoneNames were empty: use pre-computed average zone population.
			totalZonePop = e.baselines.AvgZonePop
			zoneCount = 1
			zoneStoreSum = avgStoresPerZone
		}
		estCompetitors := math.Max(1.0, zoneStoreSum/math.Max(1.0, zoneCount))
		estCustomers := totalZonePop / estCompetitors
		estDemandPerTick := estCustomers * cfg.Game.DemandPerCustomer * math.Max(0, 1.0-optimalPrice/math.Max(1.0, reservationPrice))

		shelfCap := float64(a.ShelfCapacity)
		if shelfCap <= 0 {
			if sId, ok := snap.StoresByName[a.StoreName]; ok {
				shelfCap = float64(snap.WorldStores[sId].ShelfCapacity)
			}
		}
		effectiveReserve := math.Max(reserveCash, shelfCap*float64(primarySKU.MinCost)*2.0)
		maxAffordable := math.Max(0, float64(snap.Balance)-effectiveReserve-float64(committedOpenBid))

		env := AuctionExprEnv{
			Balance:           float64(snap.Balance),
			StartingBalance:   float64(startingBalance),
			WonStores:         float64(snap.WonStores),
			PendingBids:       float64(leadingCount),
			MaxStores:         float64(maxStores),
			RemainingSlots:    float64(remainingSlots),
			ShelfCapacity:     shelfCap,
			ZoneCount:         zoneCount,
			TotalZonePop:      totalZonePop,
			EstCustomers:      estCustomers,
			EstDemandPerTick:  estDemandPerTick,
			EstCompetitors:    estCompetitors,
			AvgWholesaleCost:  primarySKU.AvgCost,
			MinWholesaleCost:  float64(primarySKU.MinCost),
			ReservationPrice:  reservationPrice,
			OptimalPrice:      optimalPrice,
			EstUnitMargin:     estUnitMargin,
			PlayingTicks:      float64(cfg.Game.PlayingTicks),
			RoundDurationSec:  float64(roundDurationSec),
			CurrentHighBid:    float64(a.CurrentHighBid),
			MinBid:            float64(minBid),
			MaxBid:            float64(maxBid),
			MsRemaining:       msRemaining,
			Restricted:        a.Restricted,
			OpenRoundsCount:   float64(len(snap.ActiveAuctions)),
			TotalStores:       float64(len(snap.WorldStores)),
			TotalZones:        float64(len(snap.Zones)),
			ReserveCash:       effectiveReserve,
			MaxAffordable:     maxAffordable,
			SnipeWindowMs:     float64(cfg.Auction.SnipeWindowMs),
			DemandElasticityK: cfg.Game.DemandElasticityK,
			DemandPerCustomer: cfg.Game.DemandPerCustomer,
		}

		maxVal, cached := e.roundValuations[a.RoundId]
		if !cached {
			valFloat, err := evalFloat(progs.BidValue, env)
			if err != nil {
				slog.Warn("auction bid_value_expr error", "err", err)
				continue
			}
			maxVal = clampInt64(int64(math.Floor(valFloat)), 0, min(maxBid, int64(maxAffordable)))
			e.roundValuations[a.RoundId] = maxVal
		}
		if maxVal <= a.CurrentHighBid || maxVal < minBid {
			continue
		}
		env.MaxValuation = float64(maxVal)

		amtFloat, err := evalFloat(progs.BidAmount, env)
		if err != nil {
			slog.Warn("auction bid_amount_expr error", "err", err)
			continue
		}
		amt := int64(math.Round(amtFloat))
		if amt <= 0 {
			continue
		}
		if amt <= a.CurrentHighBid {
			amt = a.CurrentHighBid + 1
		}
		if amt < minBid {
			amt = minBid
		}
		if amt > maxVal || amt > snap.Balance || amt > maxBid {
			continue
		}

		candidates = append(candidates, candidate{
			auction:      a,
			env:          env,
			maxValuation: maxVal,
			bidAmount:    amt,
		})
	}

	if len(candidates) == 0 {
		return
	}

	// Prioritize the round with highest expected surplus (maxValuation - bidAmount),
	// breaking ties by earliest deadline.
	sort.Slice(candidates, func(i, j int) bool {
		si := candidates[i].maxValuation - candidates[i].bidAmount
		sj := candidates[j].maxValuation - candidates[j].bidAmount
		if si != sj {
			return si > sj
		}
		return candidates[i].auction.EndsAtEpochMs < candidates[j].auction.EndsAtEpochMs
	})

	pick := candidates[0]
	slog.Info("auction: placing bid",
		"store", pick.auction.StoreName,
		"roundId", pick.auction.RoundId,
		"amount", pick.bidAmount,
		"maxVal", pick.maxValuation,
		"highBid", pick.auction.CurrentHighBid,
		"msLeft", int64(pick.env.MsRemaining))

	if err := e.client.PlaceBid(ctx, pick.auction.RoundId, pick.bidAmount); err != nil {
		if apiErr, ok := client.AsAPIError(err); ok {
			if apiErr.Code == "GAME_RESET" {
				e.handleGameReset(ctx)
				return
			}
			if apiErr.Code == "BID_RATE_LIMITED" {
				slog.Debug("auction: bid rate limited", "retryAfterMs", apiErr.RetryAfterMs)
				return
			}
		}
		slog.Warn("auction: bid rejected", "roundId", pick.auction.RoundId, "err", err)
		return
	}
	e.optimisticLeads[pick.auction.RoundId] = pick.auction.EndsAtEpochMs
	e.lastBidAt[pick.auction.RoundId] = time.Now()
}

func (e *ExprStrategy) ensureInitialAuctionPrices(ctx context.Context, snap game.Snapshot) {
	skus := e.discoverSKUs(snap.Suppliers)
	if len(skus) == 0 {
		return
	}
	cfg, progs := e.cfgMgr.Get()

	// Check both MyStores and WorldStores owned by our team (WorldStores updates on /game/state or CLOSED auction).
	ownedStores := make(map[int64]game.WorldStore)
	for id, ws := range snap.WorldStores {
		if ws.Owner == snap.TeamName {
			ownedStores[id] = ws
		}
	}
	for _, ms := range snap.MyStores {
		ws := ownedStores[ms.StoreId]
		ws.Id = ms.StoreId
		ws.Name = ms.StoreName
		ws.Rating = ms.Rating
		ws.ShelfCapacity = ms.ShelfCapacity
		ws.Owner = snap.TeamName
		ownedStores[ms.StoreId] = ws
	}

	for storeId, ws := range ownedStores {
		for _, sku := range skus {
			slotKey := fmt.Sprintf("%d:%s:%s", storeId, sku.Key.Category, sku.Key.Tier)
			tel := e.getTelemetry(slotKey)
			if tel.HasPrice {
				continue
			}
			// Check if price is already visible from /game/state.
			alreadySet := false
			for _, p := range ws.Pricing {
				if p.ProductCategory == sku.Key.Category && p.QualityTier == sku.Key.Tier && p.Price > 0 {
					tel.LastPrice = p.Price
					tel.HasPrice = true
					alreadySet = true
					break
				}
			}
			if alreadySet {
				continue
			}

			reservationPrice := cfg.Game.DemandElasticityK * sku.AvgCost
			env := PricingExprEnv{
				StoreId:           float64(storeId),
				Rating:            ws.Rating,
				ShelfCapacity:     float64(ws.ShelfCapacity),
				AvgWholesaleCost:  sku.AvgCost,
				MinWholesaleCost:  float64(sku.MinCost),
				MarginalCost:      float64(sku.MinCost),
				ReservationPrice:  reservationPrice,
				ProfitOptPrice:    (reservationPrice + float64(sku.MinCost)) / 2.0,
				DemandElasticityK: cfg.Game.DemandElasticityK,
				DemandPerCustomer: cfg.Game.DemandPerCustomer,
				FulfillmentTarget: cfg.Game.FulfillmentTarget,
			}
			pFloat, err := evalFloat(progs.InitialPrice, env)
			if err != nil {
				slog.Warn("initial_price_expr failed", "err", err)
				continue
			}
			price := clampInt64(int64(math.Round(pFloat)), 1, 1_000_000)
			req := client.PricingRequest{
				ProductCategory: sku.Key.Category,
				QualityTier:     sku.Key.Tier,
				Price:           price,
			}
			if err := e.client.SetPricing(ctx, storeId, req); err != nil {
				slog.Warn("auction: initial SetPricing failed", "storeId", storeId, "err", err)
				continue
			}
			tel.LastPrice = price
			tel.HasPrice = true
			slog.Info("auction: set initial store price", "store", ws.Name, "sku", sku.Key.Category+"/"+sku.Key.Tier, "price", price)
		}
	}
}

// --- PLAYING ---

func (e *ExprStrategy) onPlayingTick(ctx context.Context, snap game.Snapshot) {
	if len(snap.MyStores) == 0 {
		return
	}

	// Refresh live supplier capacities (usedCapacity, optional queuedQuantity) once per tick.
	if suppliers, err := e.client.GetSuppliers(ctx); err == nil {
		e.state.ApplySuppliers(suppliers)
		snap.Suppliers = suppliers
	} else {
		slog.Debug("refresh suppliers failed", "err", err)
	}

	skus := e.discoverSKUs(snap.Suppliers)
	if len(skus) == 0 {
		return
	}

	e.updateTickTelemetry(snap, skus)
	e.handleContracts(ctx, snap, skus)
	e.handlePricing(ctx, snap, skus)

	// Record end-of-tick snapshot for next tick's exact delivered/sold computation.
	e.prevContracts = append([]client.ContractState{}, snap.Contracts...)
	e.prevQty = make(map[int64]int, len(snap.MyStores))
	for _, ms := range snap.MyStores {
		e.prevQty[ms.StoreId] = ms.UsedShelfSpace
	}
}

func (e *ExprStrategy) updateTickTelemetry(snap game.Snapshot, skus []skuStats) {
	cfg, _ := e.cfgMgr.Get()
	// Match any pending contract submissions to their newly assigned ContractIds.
	for _, c := range snap.Contracts {
		if tc, exists := e.trackedContracts[c.ContractId]; exists {
			tc.Contract = c
			if c.Status == "ACTIVE" || c.StartTick != nil {
				tc.HasEverActive = true
			}
			continue
		}
		for i, sub := range e.pendingSubs {
			if sub.StoreId == c.StoreId && sub.SupplierId == c.SupplierId &&
				sub.QuantityPerTick == c.QuantityPerTick && sub.OfferedPrice == c.OfferedPrice &&
				sub.DurationTicks == c.DurationTicks {
				e.trackedContracts[c.ContractId] = &trackedContract{
					Contract:      c,
					Features:      sub.Features,
					HasEverActive: c.Status == "ACTIVE" || c.StartTick != nil,
				}
				e.pendingSubs = append(e.pendingSubs[:i], e.pendingSubs[i+1:]...)
				break
			}
		}
	}

	// Sum deliveries that arrived at the start of snap.Tick from contracts that were
	// already ACTIVE at the end of snap.Tick-1.
	deliveredByStore := make(map[int64]int)
	activeContractsByStore := make(map[int64][]*trackedContract)
	for _, c := range e.prevContracts {
		if c.Status == "ACTIVE" && c.EndTick >= snap.Tick {
			deliveredByStore[c.StoreId] += c.QuantityPerTick
			if tc, ok := e.trackedContracts[c.ContractId]; ok {
				activeContractsByStore[c.StoreId] = append(activeContractsByStore[c.StoreId], tc)
			}
		}
	}

	for _, ms := range snap.MyStores {
		prev := e.prevQty[ms.StoreId]
		totalIn := prev + deliveredByStore[ms.StoreId]
		overflowUnits := max(0, totalIn-ms.ShelfCapacity)
		availableAfterDelivery := min(ms.ShelfCapacity, totalIn)
		sold := max(0, availableAfterDelivery-ms.UsedShelfSpace)

		for _, sku := range skus {
			slotKey := fmt.Sprintf("%d:%s:%s", ms.StoreId, sku.Key.Category, sku.Key.Tier)
			tel := e.getTelemetry(slotKey)
			tel.LastTickSold = sold
			if ms.UsedShelfSpace == 0 && (sold > 0 || totalIn == 0) {
				if tel.HasPrevRating && ms.Rating < tel.PrevRating {
					tel.StockoutStreak++
				} else if snap.Tick > 1 && totalIn == 0 {
					tel.StockoutStreak++
				}
			} else if ms.UsedShelfSpace > 0 {
				tel.StockoutStreak = 0
			}

			// Attribute tick outcome to active tracked contracts on this store.
			tcs := activeContractsByStore[ms.StoreId]
			if len(tcs) > 0 {
				resPrice := cfg.Game.DemandElasticityK * sku.AvgCost
				dem := e.estimateStoreDemand(snap, ms.StoreId, ms.Rating, cfg, sku.Key)
				curPrice := float64(tel.LastPrice)
				if !tel.HasPrice || curPrice <= 0 {
					curPrice = (resPrice + float64(sku.MinCost)) / 2.0
				}
				estWilling := math.Round(dem.EstMaxDemand * math.Max(0, 1.0-curPrice/math.Max(1.0, resPrice)))
				stockoutUnits := 0.0
				if ms.UsedShelfSpace == 0 && estWilling > float64(sold) {
					stockoutUnits = estWilling - float64(sold)
				}
				var ratingDelta float64
				if tel.HasPrevRating {
					ratingDelta = ms.Rating - tel.PrevRating
				}

				totalQty := 0
				for _, tc := range tcs {
					totalQty += tc.Contract.QuantityPerTick
				}
				if totalQty > 0 {
					for _, tc := range tcs {
						share := float64(tc.Contract.QuantityPerTick) / float64(totalQty)
						tc.Outcome.NetProfit += (curPrice - float64(tc.Contract.OfferedPrice)) * float64(sold) * share
						tc.Outcome.OverflowCost += float64(overflowUnits) * share * float64(tc.Contract.OfferedPrice)
						tc.Outcome.StockoutLostValue += stockoutUnits * share * math.Max(0, curPrice-float64(tc.Contract.OfferedPrice))
						if ratingDelta < 0 {
							tc.Outcome.RatingDelta += ratingDelta * share
						}
					}
				}
			}
		}
	}

	// Finalize any tracked contracts that have left snap.Contracts (expired/cancelled).
	liveSet := make(map[int64]bool, len(snap.Contracts))
	for _, c := range snap.Contracts {
		liveSet[c.ContractId] = true
	}
	for id, tc := range e.trackedContracts {
		if liveSet[id] {
			continue
		}
		if !tc.HasEverActive {
			tc.Outcome.ExpiredQueueCost += float64(tc.Contract.OfferedPrice) * float64(tc.Contract.QuantityPerTick) * float64(tc.Contract.DurationTicks)
		}
		if err := ml.AppendExperience(e.experienceLogPath, tc.Features, tc.Outcome, ml.DefaultPenaltyConfig()); err != nil {
			slog.Warn("failed to append contract experience", "err", err)
		}
		delete(e.trackedContracts, id)
	}
}

func (e *ExprStrategy) flushTrackedContracts() {
	for id, tc := range e.trackedContracts {
		if !tc.HasEverActive {
			tc.Outcome.ExpiredQueueCost += float64(tc.Contract.OfferedPrice) * float64(tc.Contract.QuantityPerTick) * float64(tc.Contract.DurationTicks)
		}
		if err := ml.AppendExperience(e.experienceLogPath, tc.Features, tc.Outcome, ml.DefaultPenaltyConfig()); err != nil {
			slog.Warn("failed to flush contract experience", "err", err)
		}
		delete(e.trackedContracts, id)
	}
}

type storeDemandEstimate struct {
	ZoneCount          float64
	TotalZonePop       float64
	EstCustomers       float64
	EstMaxDemand       float64
	EstCompetitors     float64
	CompetitorAvgPrice float64
	CompetitorMinPrice float64
}

func (e *ExprStrategy) estimateStoreDemand(snap game.Snapshot, storeId int64, storeRating float64, cfg ExprConfig, sku skuKey) storeDemandEstimate {
	var est storeDemandEstimate
	var compPriceSum int64
	var compPriceCount int64
	seenCompetitors := make(map[int64]bool)

	for _, z := range snap.Zones {
		servesStore := false
		var sumRatings float64
		var ownedCount int
		for _, st := range z.Stores {
			if st.OwnerTeam == "" {
				continue
			}
			ownedCount++
			sumRatings += st.Rating
			if st.StoreId == storeId {
				servesStore = true
			}
		}
		if !servesStore {
			continue
		}
		est.ZoneCount++
		est.TotalZonePop += float64(z.Population)
		if float64(ownedCount-1) > est.EstCompetitors {
			est.EstCompetitors = float64(ownedCount - 1)
		}
		var customers float64
		if sumRatings > 0 {
			customers = math.Round(float64(z.Population) * storeRating / sumRatings)
		} else if ownedCount > 0 {
			customers = float64(z.Population / ownedCount)
		}
		est.EstCustomers += customers
		est.EstMaxDemand += math.Round(customers * cfg.Game.DemandPerCustomer)

		// If publicStoreVisibility is enabled, collect visible rival prices.
		for _, st := range z.Stores {
			if st.StoreId == storeId || st.OwnerTeam == "" || seenCompetitors[st.StoreId] {
				continue
			}
			seenCompetitors[st.StoreId] = true
			if ws, ok := snap.WorldStores[st.StoreId]; ok {
				for _, p := range ws.Pricing {
					if p.ProductCategory == sku.Category && p.QualityTier == sku.Tier && p.Price > 0 {
						compPriceSum += p.Price
						compPriceCount++
						if est.CompetitorMinPrice == 0 || float64(p.Price) < est.CompetitorMinPrice {
							est.CompetitorMinPrice = float64(p.Price)
						}
					}
				}
			}
		}
	}
	if compPriceCount > 0 {
		est.CompetitorAvgPrice = float64(compPriceSum) / float64(compPriceCount)
	}
	return est
}

func (e *ExprStrategy) handleContracts(ctx context.Context, snap game.Snapshot, skus []skuStats) {
	if e.contractLimitHit {
		return
	}
	cfg, progs := e.cfgMgr.Get()

	playingTicks := cfg.Game.PlayingTicks
	ticksLeft := playingTicks - snap.Tick
	if ticksLeft <= 1 {
		// Contracts submitted now cannot deliver before playingTicks.
		return
	}

	maxDuration := int(math.Max(1, math.Min(float64(playingTicks), math.Floor(float64(playingTicks)*cfg.Game.MaxContractDurationFraction))))
	if e.learnedMaxContractDur > 0 && e.learnedMaxContractDur < maxDuration {
		maxDuration = e.learnedMaxContractDur
	}
	if maxDuration < 2 {
		// Duration 1 expires in queue before activating.
		return
	}

	liveContracts := len(snap.Contracts)
	if liveContracts >= cfg.Game.MaxLiveContracts {
		return
	}

	// Track remaining balance and supplier free capacity locally across multiple
	// contract submissions within the same tick.
	availBalance := snap.Balance
	supplierFree := make(map[int64]int, len(snap.Suppliers))
	for _, sup := range snap.Suppliers {
		free := sup.CapacityPerTick - sup.UsedCapacity
		if free < 0 {
			free = 0
		}
		supplierFree[sup.Id] = free
	}

	primarySKU := skus[0]
	reservationPrice := cfg.Game.DemandElasticityK * primarySKU.AvgCost

	// Sort our stores by estimated max demand descending so highest-value stores get priority.
	type storeWork struct {
		store  client.StoreState
		demand storeDemandEstimate
	}
	stores := make([]storeWork, 0, len(snap.MyStores))
	for _, ms := range snap.MyStores {
		stores = append(stores, storeWork{
			store:  ms,
			demand: e.estimateStoreDemand(snap, ms.StoreId, ms.Rating, cfg, primarySKU.Key),
		})
	}
	sort.Slice(stores, func(i, j int) bool {
		return stores[i].demand.EstMaxDemand > stores[j].demand.EstMaxDemand
	})

	for _, sw := range stores {
		if liveContracts >= cfg.Game.MaxLiveContracts {
			break
		}
		ms := sw.store
		slotKey := fmt.Sprintf("%d:%s:%s", ms.StoreId, primarySKU.Key.Category, primarySKU.Key.Tier)
		tel := e.getTelemetry(slotKey)

		currentPrice := tel.LastPrice
		if !tel.HasPrice || currentPrice <= 0 {
			currentPrice = int64(math.Round((reservationPrice + float64(primarySKU.MinCost)) / 2.0))
		}
		willingFrac := math.Max(0, 1.0-float64(currentPrice)/math.Max(1.0, reservationPrice))
		estWillingDemand := math.Round(sw.demand.EstMaxDemand * willingFrac)

		var activeNext, activeNext2, queuedIncoming int
		for _, c := range snap.Contracts {
			if c.StoreId != ms.StoreId {
				continue
			}
			switch c.Status {
			case "ACTIVE":
				if c.EndTick >= snap.Tick+1 {
					activeNext += c.QuantityPerTick
				}
				if c.EndTick >= snap.Tick+2 {
					activeNext2 += c.QuantityPerTick
				}
			case "QUEUED":
				queuedIncoming += c.QuantityPerTick
			}
		}

		// Pick the cheapest supplier with capacity (or fallback to highest free capacity).
		candidates := append([]client.Supplier{}, primarySKU.Suppliers...)
		sort.Slice(candidates, func(i, j int) bool {
			fi := supplierFree[candidates[i].Id] > 0
			fj := supplierFree[candidates[j].Id] > 0
			if fi != fj {
				return fi
			}
			if candidates[i].PricePerUnit != candidates[j].PricePerUnit {
				return candidates[i].PricePerUnit < candidates[j].PricePerUnit
			}
			return supplierFree[candidates[i].Id] > supplierFree[candidates[j].Id]
		})
		if len(candidates) == 0 {
			continue
		}

		sup := candidates[0]
		sFree := supplierFree[sup.Id]
		// If cheapest is completely full, evaluate against its capacity anyway in case
		// an offer above listed price wins capacity on the next tick.
		if sFree == 0 {
			sFree = sup.CapacityPerTick
		}
		var sQueued float64
		if sup.QueuedQuantity != nil {
			sQueued = float64(*sup.QueuedQuantity)
		}
		util := 0.0
		if sup.CapacityPerTick > 0 {
			util = float64(sup.UsedCapacity) / float64(sup.CapacityPerTick)
		}

		projectedNext2Supply := float64(activeNext2 + queuedIncoming)
		projectedShelfAt1 := math.Min(float64(ms.ShelfCapacity), float64(ms.UsedShelfSpace+activeNext))
		projectedShelfAfter1 := math.Max(0, projectedShelfAt1-estWillingDemand)
		freeShelf := max(0, ms.ShelfCapacity-ms.UsedShelfSpace)

		env := ContractExprEnv{
			Tick:                 float64(snap.Tick),
			PlayingTicks:         float64(playingTicks),
			TicksLeft:            float64(ticksLeft),
			MaxDuration:          float64(maxDuration),
			Balance:              float64(availBalance),
			ShelfCapacity:        float64(ms.ShelfCapacity),
			UsedShelf:            float64(ms.UsedShelfSpace),
			FreeShelf:            float64(freeShelf),
			Rating:               ms.Rating,
			Price:                float64(currentPrice),
			EstDemandPerTick:     estWillingDemand,
			LastTickSold:         float64(tel.LastTickSold),
			CurrentStock:         float64(ms.UsedShelfSpace),
			ActiveIncomingNext:   float64(activeNext),
			ActiveIncomingNext2:  float64(activeNext2),
			QueuedIncoming:       float64(queuedIncoming),
			ProjectedSupplyNext2: projectedNext2Supply,
			ProjectedShelfAfter1: projectedShelfAfter1,
			AvgWholesaleCost:     primarySKU.AvgCost,
			MinWholesaleCost:     float64(primarySKU.MinCost),
			ReservationPrice:     reservationPrice,
			SupplierPrice:        float64(sup.PricePerUnit),
			SupplierCapacity:     float64(sup.CapacityPerTick),
			SupplierUsed:         float64(sup.UsedCapacity),
			SupplierFree:         float64(sFree),
			SupplierUtilization:  util,
			SupplierQueuedQty:    sQueued,
			StockoutStreak:       float64(tel.StockoutStreak),
			CancelPenaltyPercent: float64(cfg.Game.ContractCancelPenaltyPercent),
		}

		qtyF, err := evalFloat(progs.TargetQty, env)
		if err != nil {
			slog.Warn("contracts.target_qty_expr error", "err", err)
			continue
		}
		qty := int(math.Floor(qtyF))
		if qty <= 0 {
			continue
		}
		if qty > sup.CapacityPerTick {
			qty = sup.CapacityPerTick
		}
		if qty > ms.ShelfCapacity {
			qty = ms.ShelfCapacity
		}

		durF, err := evalFloat(progs.Duration, env)
		if err != nil {
			slog.Warn("contracts.duration_expr error", "err", err)
			continue
		}
		dur := int(math.Round(durF))
		if dur > maxDuration {
			dur = maxDuration
		}
		if int64(dur) > ticksLeft-1 {
			dur = int(ticksLeft - 1)
		}
		if dur < 2 {
			continue
		}

		offerF, err := evalFloat(progs.OfferPrice, env)
		if err != nil {
			slog.Warn("contracts.offer_price_expr error", "err", err)
			continue
		}
		offer := int64(math.Round(offerF))
		if offer < sup.PricePerUnit {
			offer = sup.PricePerUnit
		}
		if offer > 1_000_000 {
			offer = 1_000_000
		}

		// Ensure affordability; shrink duration or quantity cleanly if cash is tight.
		totalCost := offer * int64(qty) * int64(dur)
		if totalCost > availBalance {
			maxUnitsTotal := availBalance / offer
			if maxUnitsTotal < 2 {
				continue
			}
			// Prefer keeping at least dur=2 and adjusting qty down if needed.
			if int64(qty)*2 > maxUnitsTotal {
				dur = 2
				qty = int(maxUnitsTotal / 2)
			} else {
				dur = int(maxUnitsTotal / int64(qty))
			}
			if dur < 2 || qty <= 0 {
				continue
			}
			totalCost = offer * int64(qty) * int64(dur)
		}

		// If a trained RandomForest model is loaded, score candidate (offer, dur)
		// variations around the expr baseline and pick the highest expected reward.
		if e.mlModel != nil {
			offerCands := []int64{sup.PricePerUnit, offer, min(int64(1_000_000), offer+max(int64(1), sup.PricePerUnit/10))}
			maxAllowedDur := min(maxDuration, int(ticksLeft-1))
			durCands := []int{2, dur, maxAllowedDur}
			bestScore := math.Inf(-1)
			bestOffer, bestDur := offer, dur
			for _, co := range offerCands {
				if co < sup.PricePerUnit || co > 1_000_000 {
					continue
				}
				for _, cd := range durCands {
					if cd < 2 || cd > maxAllowedDur {
						continue
					}
					if co*int64(qty)*int64(cd) > availBalance {
						continue
					}
					f := ml.ContractFeatures{
						TickProgress:       float64(snap.Tick) / math.Max(1, float64(playingTicks)),
						SupplierUtil:       util,
						SupplierQueuedFrac: sQueued / math.Max(1, float64(sup.CapacityPerTick)),
						ShelfFillRatio:     float64(ms.UsedShelfSpace) / math.Max(1, float64(ms.ShelfCapacity)),
						DemandToShelfRatio: estWillingDemand / math.Max(1, float64(ms.ShelfCapacity)),
						IncomingCoverage:   projectedNext2Supply / math.Max(1, estWillingDemand),
						OfferMarkupRatio:   float64(co) / math.Max(1, float64(sup.PricePerUnit)),
						QtyToDemandRatio:   float64(qty) / math.Max(1, estWillingDemand),
						DurationRatio:      float64(cd) / math.Max(1, float64(maxDuration)),
						RatingNormalized:   ms.Rating / 5.0,
						StockoutStreak:     float64(tel.StockoutStreak),
					}
					if sc := e.mlModel.Predict(f.Vector()); sc > bestScore {
						bestScore = sc
						bestOffer = co
						bestDur = cd
					}
				}
			}
			offer = bestOffer
			dur = bestDur
			totalCost = offer * int64(qty) * int64(dur)
		}

		req := client.ContractRequest{
			SupplierId:      sup.Id,
			StoreId:         ms.StoreId,
			QuantityPerTick: qty,
			OfferedPrice:    offer,
			DurationTicks:   dur,
		}
		slog.Info("contracts: submitting",
			"tick", snap.Tick,
			"store", ms.StoreName,
			"supplier", sup.Name,
			"qty", qty,
			"offer", offer,
			"dur", dur,
			"cost", totalCost,
			"estDemand", int(estWillingDemand),
			"activeNext", activeNext)

		if err := e.client.SubmitContract(ctx, req); err != nil {
			if apiErr, ok := client.AsAPIError(err); ok {
				if apiErr.Code == "GAME_RESET" {
					e.handleGameReset(ctx)
					return
				}
				if apiErr.Code == "CONTRACT_LIMIT" {
					slog.Warn("contracts: hit server contract limit; pausing contract submissions")
					e.contractLimitHit = true
					return
				}
				// Auto-discover server's maxDurationTicks if playingTicks or fraction differs.
				if m := maxDurRe.FindStringSubmatch(apiErr.Message); len(m) == 2 {
					if serverMax, convErr := strconv.Atoi(m[1]); convErr == nil && serverMax > 0 {
						e.learnedMaxContractDur = serverMax
						slog.Info("contracts: auto-discovered maxDurationTicks from server", "maxDuration", serverMax)
						if serverMax >= 2 && req.DurationTicks > serverMax {
							req.DurationTicks = serverMax
							if retryErr := e.client.SubmitContract(ctx, req); retryErr == nil {
								availBalance -= offer * int64(qty) * int64(serverMax)
								supplierFree[sup.Id] = max(0, supplierFree[sup.Id]-qty)
								liveContracts++
								continue
							}
						}
					}
				}
			}
			slog.Warn("contracts: submit failed", "store", ms.StoreName, "err", err)
			continue
		}
		availBalance -= totalCost
		supplierFree[sup.Id] = max(0, supplierFree[sup.Id]-qty)
		liveContracts++
		e.pendingSubs = append(e.pendingSubs, pendingSubmission{
			StoreId:         ms.StoreId,
			SupplierId:      sup.Id,
			QuantityPerTick: qty,
			OfferedPrice:    offer,
			DurationTicks:   dur,
			Features: ml.ContractFeatures{
				TickProgress:       float64(snap.Tick) / math.Max(1, float64(playingTicks)),
				SupplierUtil:       util,
				SupplierQueuedFrac: sQueued / math.Max(1, float64(sup.CapacityPerTick)),
				ShelfFillRatio:     float64(ms.UsedShelfSpace) / math.Max(1, float64(ms.ShelfCapacity)),
				DemandToShelfRatio: estWillingDemand / math.Max(1, float64(ms.ShelfCapacity)),
				IncomingCoverage:   projectedNext2Supply / math.Max(1, estWillingDemand),
				OfferMarkupRatio:   float64(offer) / math.Max(1, float64(sup.PricePerUnit)),
				QtyToDemandRatio:   float64(qty) / math.Max(1, estWillingDemand),
				DurationRatio:      float64(dur) / math.Max(1, float64(maxDuration)),
				RatingNormalized:   ms.Rating / 5.0,
				StockoutStreak:     float64(tel.StockoutStreak),
			},
		})
	}
}

func (e *ExprStrategy) handlePricing(ctx context.Context, snap game.Snapshot, skus []skuStats) {
	cfg, progs := e.cfgMgr.Get()
	ticksLeft := max(int64(0), cfg.Game.PlayingTicks-snap.Tick)

	for _, ms := range snap.MyStores {
		// Compute marginal supply cost from current live contracts for this store.
		var weightedCostSum int64
		var weightedQtySum int64
		var incomingNext int
		for _, c := range snap.Contracts {
			if c.StoreId != ms.StoreId {
				continue
			}
			if c.Status == "ACTIVE" && c.EndTick >= snap.Tick+1 {
				incomingNext += c.QuantityPerTick
				weightedCostSum += c.OfferedPrice * int64(c.QuantityPerTick)
				weightedQtySum += int64(c.QuantityPerTick)
			} else if c.Status == "QUEUED" {
				weightedCostSum += c.OfferedPrice * int64(c.QuantityPerTick)
				weightedQtySum += int64(c.QuantityPerTick)
			}
		}

		for _, sku := range skus {
			slotKey := fmt.Sprintf("%d:%s:%s", ms.StoreId, sku.Key.Category, sku.Key.Tier)
			tel := e.getTelemetry(slotKey)

			marginalCost := float64(sku.MinCost)
			if weightedQtySum > 0 {
				marginalCost = float64(weightedCostSum) / float64(weightedQtySum)
			}

			reservationPrice := cfg.Game.DemandElasticityK * sku.AvgCost
			profitOptPrice := (reservationPrice + marginalCost) / 2.0

			dem := e.estimateStoreDemand(snap, ms.StoreId, ms.Rating, cfg, sku.Key)
			availableNext := math.Min(float64(ms.ShelfCapacity), float64(ms.UsedShelfSpace+incomingNext))

			var clearingPrice float64
			if dem.EstMaxDemand > 0 && availableNext < dem.EstMaxDemand {
				clearingPrice = reservationPrice * (1.0 - availableNext/dem.EstMaxDemand)
			}

			curPrice := float64(tel.LastPrice)
			if !tel.HasPrice {
				curPrice = profitOptPrice
			}
			estWilling := math.Round(dem.EstMaxDemand * math.Max(0, 1.0-curPrice/math.Max(1.0, reservationPrice)))

			var ratingDelta float64
			if tel.HasPrevRating {
				ratingDelta = ms.Rating - tel.PrevRating
			}
			tel.PrevRating = ms.Rating
			tel.HasPrevRating = true

			env := PricingExprEnv{
				Tick:               float64(snap.Tick),
				PlayingTicks:       float64(cfg.Game.PlayingTicks),
				TicksLeft:          float64(ticksLeft),
				StoreId:            float64(ms.StoreId),
				Rating:             ms.Rating,
				RatingDelta:        ratingDelta,
				ShelfCapacity:      float64(ms.ShelfCapacity),
				UsedShelf:          float64(ms.UsedShelfSpace),
				IncomingNextTick:   float64(incomingNext),
				CurrentPrice:       curPrice,
				AvgWholesaleCost:   sku.AvgCost,
				MinWholesaleCost:   float64(sku.MinCost),
				MarginalCost:       marginalCost,
				ReservationPrice:   reservationPrice,
				ProfitOptPrice:     profitOptPrice,
				ClearingPrice:      clearingPrice,
				ZoneCount:          dem.ZoneCount,
				TotalZonePop:       dem.TotalZonePop,
				EstCustomers:       dem.EstCustomers,
				EstMaxDemand:       dem.EstMaxDemand,
				EstWillingDemand:   estWilling,
				EstCompetitors:     dem.EstCompetitors,
				CompetitorAvgPrice: dem.CompetitorAvgPrice,
				CompetitorMinPrice: dem.CompetitorMinPrice,
				LastTickSold:       float64(tel.LastTickSold),
				LastTickRevenue:    float64(snap.LastTickRevenue),
				StockoutOccurred:   tel.StockoutStreak > 0,
				DemandElasticityK:  cfg.Game.DemandElasticityK,
				DemandPerCustomer:  cfg.Game.DemandPerCustomer,
				FulfillmentTarget:  cfg.Game.FulfillmentTarget,
			}

			pFloat, err := evalFloat(progs.Price, env)
			if err != nil {
				slog.Warn("pricing.price_expr error", "err", err)
				continue
			}
			newPrice := clampInt64(int64(math.Round(pFloat)), 1, 1_000_000)

			delta := newPrice - tel.LastPrice
			if delta < 0 {
				delta = -delta
			}
			if tel.HasPrice && delta < max(1, cfg.Pricing.MinPriceDelta) {
				continue
			}

			req := client.PricingRequest{
				ProductCategory: sku.Key.Category,
				QualityTier:     sku.Key.Tier,
				Price:           newPrice,
			}
			if err := e.client.SetPricing(ctx, ms.StoreId, req); err != nil {
				if apiErr, ok := client.AsAPIError(err); ok && apiErr.Code == "GAME_RESET" {
					e.handleGameReset(ctx)
					return
				}
				slog.Warn("pricing: SetPricing failed", "store", ms.StoreName, "err", err)
				continue
			}
			slog.Info("pricing: updated",
				"tick", snap.Tick,
				"store", ms.StoreName,
				"old", tel.LastPrice,
				"new", newPrice,
				"rating", fmt.Sprintf("%.3f", ms.Rating),
				"stock", ms.UsedShelfSpace,
				"incoming", incomingNext,
				"estMaxDem", int(dem.EstMaxDemand))
			tel.LastPrice = newPrice
			tel.HasPrice = true
		}
	}
}

func (e *ExprStrategy) handleGameReset(ctx context.Context) {
	slog.Warn("server reported GAME_RESET; resetting and resyncing state")
	e.state.ResetForNewGame()
	e.resetTracking()
	if gs, err := e.client.GetGameState(ctx); err == nil {
		e.state.ApplyGameState(gs)
	}
	if sups, err := e.client.GetSuppliers(ctx); err == nil {
		e.state.ApplySuppliers(sups)
	}
	if me, err := e.client.GetMe(ctx); err == nil {
		e.state.ApplyTeamInfo(me)
	}
}

func (e *ExprStrategy) getTelemetry(key string) *storeTelemetry {
	tel, ok := e.telemetry[key]
	if !ok {
		tel = &storeTelemetry{}
		e.telemetry[key] = tel
	}
	return tel
}

func (e *ExprStrategy) logFinalPosition(snap game.Snapshot) {
	for i, entry := range snap.Leaderboard {
		if entry.TeamName == snap.TeamName {
			slog.Info("game finished",
				"position", i+1,
				"team", entry.TeamName,
				"score", entry.Score,
				"balance", entry.Balance,
				"totalRevenue", entry.TotalRevenue,
				"classification", strings.TrimSpace(entry.ClassificationStatus))
			return
		}
	}
	slog.Info("game finished", "team", snap.TeamName, "leaderboardSize", len(snap.Leaderboard))
}

func clampInt64(v, lo, hi int64) int64 {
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
