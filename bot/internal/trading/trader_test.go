package trading

import (
	"context"
	"fmt"
	"math"
	"sync"
	"testing"

	"github.com/hackathon/sapibot/internal/client"
	"github.com/hackathon/sapibot/internal/valuation"
	"github.com/hackathon/sapibot/internal/world"
)

type fakeAPI struct {
	mu           sync.Mutex
	suppliers    []client.Supplier
	contracts    []client.ContractRequest
	cancelled    []int64
	prices       map[int64][]int64 // storeID -> sequence of prices sent
	maxDurLimit  int               // optional server-enforced max contract duration
}

func newFakeAPI(suppliers []client.Supplier) *fakeAPI {
	return &fakeAPI{
		suppliers: suppliers,
		prices:    make(map[int64][]int64),
	}
}

func (f *fakeAPI) GetSuppliers(_ context.Context) ([]client.Supplier, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]client.Supplier(nil), f.suppliers...), nil
}

func (f *fakeAPI) SubmitContract(_ context.Context, req client.ContractRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.maxDurLimit > 0 && req.DurationTicks > f.maxDurLimit {
		return &client.APIError{
			StatusCode: 400,
			Method:     "POST",
			Path:       "/contracts",
			Message:    fmt.Sprintf("Contract duration must not exceed the limit of %d ticks", f.maxDurLimit),
		}
	}
	f.contracts = append(f.contracts, req)
	return nil
}

func (f *fakeAPI) CancelContract(_ context.Context, contractID int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelled = append(f.cancelled, contractID)
	return nil
}

func (f *fakeAPI) SetPricing(_ context.Context, storeID int64, req client.PricingRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prices[storeID] = append(f.prices[storeID], req.Price)
	return nil
}

func buildPlayingWorld(tick int64, balance int64, inv int, rating float64, rivalInZone bool, suppliers []client.Supplier) *world.State {
	st := world.New(&client.TeamInfo{TeamName: "Team Alpha", Balance: balance})
	stores := []client.StoreSummary{
		{ID: 1, Name: "Malachite Salt Shop", Rating: rating, Owner: "Team Alpha"},
	}
	mapStores := []client.MapStore{
		{Name: "Malachite Salt Shop", ShelfCapacity: 440, Zones: []string{"Sandsong Ridge"}},
	}
	zoneStores := []client.StoreStat{
		{StoreID: 1, StoreName: "Malachite Salt Shop", Rating: rating, OwnerTeam: "Team Alpha"},
	}
	if rivalInZone {
		stores = append(stores, client.StoreSummary{ID: 2, Name: "Gazelle Supply Counter", Rating: 3.0, Owner: "Team Beta"})
		mapStores = append(mapStores, client.MapStore{Name: "Gazelle Supply Counter", ShelfCapacity: 440, Zones: []string{"Sandsong Ridge"}})
		zoneStores = append(zoneStores, client.StoreStat{StoreID: 2, StoreName: "Gazelle Supply Counter", Rating: 3.0, OwnerTeam: "Team Beta"})
	}

	st.ApplyGameState(&client.GameState{
		Phase: client.PhasePlaying,
		Tick:  tick,
		Zones: []client.ZoneSummary{{ID: 10, Name: "Sandsong Ridge", Population: 400}},
		Stores: stores,
	})
	st.ApplyGameMap(&client.GameMapBundle{
		Data: &client.MapData{
			Zones:  []client.MapZone{{Name: "Sandsong Ridge", Population: 400}},
			Stores: mapStores,
		},
	})
	st.ApplySuppliers(suppliers)
	st.ApplyEvent(client.Event{
		Tick: &client.TickEvent{
			Tick:  tick,
			Phase: client.PhasePlaying,
			Leaderboard: []client.LeaderboardEntry{
				{TeamName: "Team Alpha", Balance: balance, Score: balance},
			},
		},
	})
	st.ApplyEvent(client.Event{
		ZoneStats: &client.ZoneStatsEvent{
			Zones: []client.ZoneStat{
				{ZoneID: 10, ZoneName: "Sandsong Ridge", Population: 400, Stores: zoneStores},
			},
		},
	})
	st.ApplyEvent(client.Event{
		Market: &client.MarketEvent{
			Stores: []client.MarketStoreState{
				{
					StoreID:        1,
					StoreName:      "Malachite Salt Shop",
					Rating:         rating,
					ShelfCapacity:  440,
					UsedShelfSpace: inv,
					Inventory:      []client.InventoryItem{{ProductCategory: "PRODUCE", QualityTier: "STANDARD", Quantity: inv}},
				},
			},
		},
	})
	return st
}

func TestStockoutShieldPricingAndInitialContracts(t *testing.T) {
	suppliers := []client.Supplier{
		{ID: 1, Name: "CheapSup", ProductCategory: "PRODUCE", QualityTier: "STANDARD", PricePerUnit: 18, CapacityPerTick: 500, UsedCapacity: 0},
		{ID: 2, Name: "PricySup", ProductCategory: "PRODUCE", QualityTier: "STANDARD", PricePerUnit: 22, CapacityPerTick: 500, UsedCapacity: 0},
	}
	// avgWholesale = 20 -> R = 3 * 20 = 60.
	st := buildPlayingWorld(0, 60000, 0, 3.0, true, suppliers)
	api := newFakeAPI(suppliers)
	est := valuation.NewEstimator(valuation.DefaultParams())
	tr := New(Config{}, api, st, est)

	tr.OnTick(context.Background())

	// 1. With 0 stock next tick, must set shield price >= R (60) so willingDemand=0 and no stockout penalty!
	if len(api.prices[1]) != 1 || api.prices[1][0] != 60 {
		t.Fatalf("expected stockout shield price 60 on empty shelf, got %v", api.prices[1])
	}

	// 2. Must submit initial contract on cheapest supplier (ID 1) at listed price 18 for max duration 5.
	if len(api.contracts) != 1 {
		t.Fatalf("expected 1 initial contract, got %+v", api.contracts)
	}
	c := api.contracts[0]
	if c.SupplierID != 1 || c.StoreID != 1 || c.OfferedPrice != 18 || c.DurationTicks != 5 || c.QuantityPerTick <= 0 {
		t.Fatalf("unexpected initial contract: %+v", c)
	}
}

func TestOptimalAndInventoryClearingPricing(t *testing.T) {
	suppliers := []client.Supplier{
		{ID: 1, Name: "Sup", ProductCategory: "PRODUCE", QualityTier: "STANDARD", PricePerUnit: 20, CapacityPerTick: 1000},
	}
	// avgWholesale=20 -> R=60, c_eff=20*5/4=25 -> p*=(60+25)/2 = 42.5 -> 43.
	// Pop 400 split across 2 equal-rated stores -> 200 customers -> maxDemand = 300.
	// At p*=43, willingDemand = 300*(1 - 43/60) = 85 units.

	// Case A: Ample stock (120 units) -> price at p* (43).
	stAmple := buildPlayingWorld(5, 50000, 120, 3.0, true, suppliers)
	apiAmple := newFakeAPI(suppliers)
	est := valuation.NewEstimator(valuation.DefaultParams())
	New(Config{}, apiAmple, stAmple, est).OnTick(context.Background())

	if len(apiAmple.prices[1]) != 1 || apiAmple.prices[1][0] != 43 {
		t.Fatalf("expected optimal price 43 with ample stock, got %v", apiAmple.prices[1])
	}

	// Case B: Tight stock (30 units < 85) -> must raise price to market-clearing ceil(60*(1 - 30/300)) = 54!
	stTight := buildPlayingWorld(5, 50000, 30, 3.0, true, suppliers)
	apiTight := newFakeAPI(suppliers)
	New(Config{}, apiTight, stTight, est).OnTick(context.Background())

	if len(apiTight.prices[1]) != 1 || apiTight.prices[1][0] != 54 {
		t.Fatalf("expected inventory-clearing price 54 for 30 units, got %v", apiTight.prices[1])
	}
}

func TestRatingFeedbackLowersPriceWhenUndercut(t *testing.T) {
	suppliers := []client.Supplier{
		{ID: 1, Name: "Sup", ProductCategory: "PRODUCE", QualityTier: "STANDARD", PricePerUnit: 20, CapacityPerTick: 1000},
	}
	st := buildPlayingWorld(5, 50000, 150, 3.0, true, suppliers)
	api := newFakeAPI(suppliers)
	est := valuation.NewEstimator(valuation.DefaultParams())
	tr := New(Config{}, api, st, est)

	// Tick 5: initial price 43.
	tr.OnTick(context.Background())
	if len(api.prices[1]) != 1 || api.prices[1][0] != 43 {
		t.Fatalf("tick 5 price = %v, want [43]", api.prices[1])
	}

	// Simulate rating dropping to 2.98 on tick 6 despite ample stock (rivals undercutting us).
	st.ApplyEvent(client.Event{Tick: &client.TickEvent{Tick: 6, Phase: client.PhasePlaying}})
	st.ApplyEvent(client.Event{Market: &client.MarketEvent{Stores: []client.MarketStoreState{
		{StoreID: 1, StoreName: "Malachite Salt Shop", Rating: 2.98, ShelfCapacity: 440, UsedShelfSpace: 140},
	}}})
	tr.OnTick(context.Background())

	lastPrice := api.prices[1][len(api.prices[1])-1]
	if lastPrice >= 43 {
		t.Fatalf("expected competitive rating feedback to lower price below 43, got %v", api.prices[1])
	}
}

func TestZeroGapRenewalAndSupplierSplitting(t *testing.T) {
	// Cheapest supplier only has 40 free capacity; next supplier has 500 free.
	suppliers := []client.Supplier{
		{ID: 1, Name: "CheapLimited", ProductCategory: "PRODUCE", QualityTier: "STANDARD", PricePerUnit: 18, CapacityPerTick: 500, UsedCapacity: 460},
		{ID: 2, Name: "SecondSup", ProductCategory: "PRODUCE", QualityTier: "STANDARD", PricePerUnit: 20, CapacityPerTick: 500, UsedCapacity: 0},
	}
	st := buildPlayingWorld(10, 80000, 30, 3.0, true, suppliers)
	// Existing ACTIVE contract expires at tick 11 (last delivery tick 11 -> 0 coverage at tick 12!).
	start := int64(7)
	st.ApplyEvent(client.Event{
		Contracts: &client.ContractsEvent{
			Contracts: []client.ContractState{
				{
					ContractID: 100, SupplierID: 2, SupplierName: "SecondSup", StoreID: 1,
					QuantityPerTick: 90, OfferedPrice: 20, DurationTicks: 5, StartTick: &start, EndTick: 11,
					Status: client.ContractStatusActive,
				},
			},
		},
	})

	api := newFakeAPI(suppliers)
	est := valuation.NewEstimator(valuation.DefaultParams())
	tr := New(Config{}, api, st, est)
	tr.OnTick(context.Background())

	// Should split replacement order across Supplier 1 (40 units @ 18) and Supplier 2 (remainder @ 20).
	if len(api.contracts) != 2 {
		t.Fatalf("expected 2 split replacement contracts, got %+v", api.contracts)
	}
	if api.contracts[0].SupplierID != 1 || api.contracts[0].QuantityPerTick != 40 || api.contracts[0].OfferedPrice != 18 {
		t.Fatalf("unexpected first split contract: %+v", api.contracts[0])
	}
	if api.contracts[1].SupplierID != 2 || api.contracts[1].QuantityPerTick <= 0 || api.contracts[1].OfferedPrice != 20 {
		t.Fatalf("unexpected second split contract: %+v", api.contracts[1])
	}
}

func TestCancelStuckQueuedContractBeforeExpiry(t *testing.T) {
	suppliers := []client.Supplier{
		{ID: 1, Name: "Sup", ProductCategory: "PRODUCE", QualityTier: "STANDARD", PricePerUnit: 20, CapacityPerTick: 500},
	}
	st := buildPlayingWorld(14, 50000, 100, 3.0, true, suppliers)
	// Contract submitted at tick 10 (endTick 15, duration 5) is STILL QUEUED at tick 14 -> expiring next tick!
	st.ApplyEvent(client.Event{
		Contracts: &client.ContractsEvent{
			Contracts: []client.ContractState{
				{
					ContractID: 777, SupplierID: 1, SupplierName: "Sup", StoreID: 1,
					QuantityPerTick: 80, OfferedPrice: 20, DurationTicks: 5, StartTick: nil, EndTick: 15,
					Status: client.ContractStatusQueued,
				},
			},
		},
	})

	api := newFakeAPI(suppliers)
	est := valuation.NewEstimator(valuation.DefaultParams())
	New(Config{}, api, st, est).OnTick(context.Background())

	if len(api.cancelled) != 1 || api.cancelled[0] != 777 {
		t.Fatalf("expected stuck queued contract 777 to be cancelled, got %v", api.cancelled)
	}
}

func TestEndOfGameContractCutoffAndInventoryClearance(t *testing.T) {
	suppliers := []client.Supplier{
		{ID: 1, Name: "Sup", ProductCategory: "PRODUCE", QualityTier: "STANDARD", PricePerUnit: 20, CapacityPerTick: 1000},
	}
	// Tick 49 of a KNOWN 50-tick game (only 1 tick left!), holding 180 units of inventory (way above Q*=85).
	st := buildPlayingWorld(49, 50000, 180, 3.0, true, suppliers)
	api := newFakeAPI(suppliers)
	params := valuation.DefaultParams()
	params.PlayingTicks = 50
	params.KnownPlayingTicks = true
	est := valuation.NewEstimator(params)
	New(Config{}, api, st, est).OnTick(context.Background())

	// 1. Must NOT submit any new contract when ticksRemaining < 2.
	if len(api.contracts) != 0 {
		t.Fatalf("expected 0 contracts at tick 49/50, got %+v", api.contracts)
	}

	// 2. Must lower price below p* (43) to clear 180 units of inventory above salvage (20).
	// Clearance target: 60*(1 - 180/300) = 24 (> salvage floor 22).
	if len(api.prices[1]) != 1 {
		t.Fatalf("expected 1 clearance price update, got %v", api.prices[1])
	}
	got := api.prices[1][0]
	if got >= 43 || math.Abs(float64(got-24)) > 1 {
		t.Fatalf("expected clearance price ~24 (<43 and >20), got %d", got)
	}
}

func TestUnknownPlayingTicksKeepsTradingPastTick50(t *testing.T) {
	suppliers := []client.Supplier{
		{ID: 1, Name: "Sup", ProductCategory: "PRODUCE", QualityTier: "STANDARD", PricePerUnit: 20, CapacityPerTick: 1000},
	}
	// Default params have KnownPlayingTicks=false -> game at tick 60 must keep ordering contracts and pricing at p*.
	st := buildPlayingWorld(60, 50000, 120, 3.0, true, suppliers)
	api := newFakeAPI(suppliers)
	est := valuation.NewEstimator(valuation.DefaultParams())
	New(Config{}, api, st, est).OnTick(context.Background())

	if len(api.contracts) != 1 {
		t.Fatalf("expected 1 contract at tick 60 with unknown game length, got %+v", api.contracts)
	}
	if api.contracts[0].DurationTicks != 5 || api.contracts[0].QuantityPerTick <= 0 {
		t.Fatalf("unexpected contract at tick 60: %+v", api.contracts[0])
	}
	if len(api.prices[1]) != 1 || api.prices[1][0] != 43 {
		t.Fatalf("expected steady-state optimal price 43 (no premature clearance), got %v", api.prices[1])
	}
}

func TestKnownPlayingTicksRecoversIfGameRunsLonger(t *testing.T) {
	suppliers := []client.Supplier{
		{ID: 1, Name: "Sup", ProductCategory: "PRODUCE", QualityTier: "STANDARD", PricePerUnit: 20, CapacityPerTick: 1000},
	}
	// Configured for 50 ticks, but the server is still PLAYING at tick 52 -> must recover and resume contracting.
	st := buildPlayingWorld(52, 50000, 20, 3.0, true, suppliers)
	api := newFakeAPI(suppliers)
	params := valuation.DefaultParams()
	params.PlayingTicks = 50
	params.KnownPlayingTicks = true
	est := valuation.NewEstimator(params)
	New(Config{}, api, st, est).OnTick(context.Background())

	if len(api.contracts) != 1 {
		t.Fatalf("expected trader to recover and submit contract when tick >= PlayingTicks, got %+v", api.contracts)
	}
}

func TestAutoAdaptsMaxContractDurationOnServerRejection(t *testing.T) {
	suppliers := []client.Supplier{
		{ID: 1, Name: "Sup", ProductCategory: "PRODUCE", QualityTier: "STANDARD", PricePerUnit: 18, CapacityPerTick: 1000},
	}
	st := buildPlayingWorld(1, 50000, 0, 3.0, true, suppliers)
	api := newFakeAPI(suppliers)
	api.maxDurLimit = 3 // e.g., a 30-tick game where server rejects duration 5
	est := valuation.NewEstimator(valuation.DefaultParams())
	tr := New(Config{}, api, st, est)

	tr.OnTick(context.Background())

	if len(api.contracts) != 1 {
		t.Fatalf("expected immediate retry with adapted duration to succeed, got %+v", api.contracts)
	}
	if api.contracts[0].DurationTicks != 3 {
		t.Fatalf("expected adapted contract duration 3, got %+v", api.contracts[0])
	}
}

func TestBreakEvenCancelKeepsViableQueuedAndReordersSameTickWhenUnprofitable(t *testing.T) {
	suppliers := []client.Supplier{
		{ID: 1, Name: "Sup1", ProductCategory: "PRODUCE", QualityTier: "STANDARD", PricePerUnit: 20, CapacityPerTick: 500},
		{ID: 2, Name: "Sup2", ProductCategory: "PRODUCE", QualityTier: "STANDARD", PricePerUnit: 21, CapacityPerTick: 500},
	}
	// avgWholesale=20.5 -> R=61.5, p*~43.5. 80% refund on 5-tick @ 20 = 80/unit.
	// Contract submitted at tick 10 (endTick=15, duration=5).
	// At tick 12: dMax = 15 - 13 = 2 deliveries -> 2*43.5 = 87 >= 80 -> MUST NOT cancel prematurely!
	st := buildPlayingWorld(12, 50000, 100, 3.0, true, suppliers)
	st.ApplyEvent(client.Event{
		Contracts: &client.ContractsEvent{
			Contracts: []client.ContractState{
				{
					ContractID: 500, SupplierID: 1, SupplierName: "Sup1", StoreID: 1,
					QuantityPerTick: 80, OfferedPrice: 20, DurationTicks: 5, StartTick: nil, EndTick: 15,
					Status: client.ContractStatusQueued,
				},
			},
		},
	})
	api := newFakeAPI(suppliers)
	est := valuation.NewEstimator(valuation.DefaultParams())
	tr := New(Config{}, api, st, est)

	tr.OnTick(context.Background())
	if len(api.cancelled) != 0 {
		t.Fatalf("expected viable queued contract (dMax=2) NOT to be cancelled at tick 12, got %v", api.cancelled)
	}

	// Advance to tick 13: dMax = 15 - 14 = 1 delivery -> 1*43.5 = 43.5 < 80 -> MUST cancel
	// AND immediately submit a replacement on the SAME tick (with bumped price or open Sup2)!
	st.ApplyEvent(client.Event{Tick: &client.TickEvent{Tick: 13, Phase: client.PhasePlaying}})
	tr.OnTick(context.Background())

	if len(api.cancelled) != 1 || api.cancelled[0] != 500 {
		t.Fatalf("expected unprofitable queued contract 500 (dMax=1) to be cancelled at tick 13, got %v", api.cancelled)
	}
	if len(api.contracts) == 0 {
		t.Fatalf("expected immediate same-tick replacement contract after cancel, got 0")
	}
	// Because Sup1 stalled, its effective offer bumped to 21, so replacement must offer >= 21.
	if api.contracts[0].OfferedPrice < 21 {
		t.Fatalf("expected bumped/alternate replacement offeredPrice >= 21 after Sup1 stall, got %+v", api.contracts[0])
	}
}

func TestQueuedQuantityShiftsOrdersToOpenSupplier(t *testing.T) {
	queued := int64(500)
	suppliers := []client.Supplier{
		{ID: 1, Name: "JammedCheap", ProductCategory: "PRODUCE", QualityTier: "STANDARD", PricePerUnit: 18, CapacityPerTick: 500, UsedCapacity: 0, QueuedQuantity: &queued},
		{ID: 2, Name: "OpenNext", ProductCategory: "PRODUCE", QualityTier: "STANDARD", PricePerUnit: 19, CapacityPerTick: 500, UsedCapacity: 0},
	}
	st := buildPlayingWorld(0, 60000, 0, 3.0, true, suppliers)
	api := newFakeAPI(suppliers)
	est := valuation.NewEstimator(valuation.DefaultParams())
	New(Config{}, api, st, est).OnTick(context.Background())

	if len(api.contracts) != 1 || api.contracts[0].SupplierID != 2 {
		t.Fatalf("expected order to skip jammed Supplier 1 and go to open Supplier 2, got %+v", api.contracts)
	}
}

func TestCongestedSuppliersSplitLargeOrderIntoChunks(t *testing.T) {
	suppliers := []client.Supplier{
		{ID: 1, Name: "FullSup", ProductCategory: "PRODUCE", QualityTier: "STANDARD", PricePerUnit: 18, CapacityPerTick: 400, UsedCapacity: 400},
	}
	// 400 customers (monopoly) -> targetSalesPerTick ~ 170 -> Pass 2 on full supplier should split into chunks <= 50..60 (max 3 chunks).
	st := buildPlayingWorld(2, 80000, 0, 3.0, false, suppliers)
	api := newFakeAPI(suppliers)
	est := valuation.NewEstimator(valuation.DefaultParams())
	New(Config{QueuePremium: 2}, api, st, est).OnTick(context.Background())

	if len(api.contracts) < 2 || len(api.contracts) > 3 {
		t.Fatalf("expected congested large order to split into 2-3 chunks, got %d (%+v)", len(api.contracts), api.contracts)
	}
	for _, c := range api.contracts {
		if c.OfferedPrice != 20 {
			t.Fatalf("expected Pass 2 offeredPrice=20 (listed 18 + premium 2), got %+v", c)
		}
	}
}

func TestTightStartingCashSplitsProportionallyAcrossOwnedStores(t *testing.T) {
	suppliers := []client.Supplier{
		{ID: 1, Name: "Sup1", ProductCategory: "PRODUCE", QualityTier: "STANDARD", PricePerUnit: 32, CapacityPerTick: 2000},
	}
	st := world.New(&client.TeamInfo{TeamName: "Team Alpha", Balance: 35000})
	st.ApplyGameState(&client.GameState{
		Phase: client.PhasePlaying,
		Tick:  0,
		Zones: []client.ZoneSummary{
			{ID: 1, Name: "Zone A", Population: 600},
			{ID: 2, Name: "Zone B", Population: 600},
		},
		Stores: []client.StoreSummary{
			{ID: 1, Name: "Store A", Owner: "Team Alpha", Rating: 3.0},
			{ID: 2, Name: "Store B", Owner: "Team Alpha", Rating: 3.0},
		},
	})
	st.ApplyGameMap(&client.GameMapBundle{
		Data: &client.MapData{
			Zones: []client.MapZone{
				{Name: "Zone A", Population: 600},
				{Name: "Zone B", Population: 600},
			},
			Stores: []client.MapStore{
				{Name: "Store A", ShelfCapacity: 250, Zones: []string{"Zone A"}},
				{Name: "Store B", ShelfCapacity: 250, Zones: []string{"Zone B"}},
			},
		},
	})
	st.ApplySuppliers(suppliers)

	api := newFakeAPI(suppliers)
	est := valuation.NewEstimator(valuation.DefaultParams())
	New(Config{}, api, st, est).OnTick(context.Background())

	qtyByStore := make(map[int64]int)
	var totalSpend int64
	for _, c := range api.contracts {
		qtyByStore[c.StoreID] += c.QuantityPerTick
		totalSpend += c.OfferedPrice * int64(c.QuantityPerTick) * int64(c.DurationTicks)
	}
	if qtyByStore[1] < 80 || qtyByStore[2] < 80 {
		t.Fatalf("expected tight 35000 cash to be split so BOTH stores launch with >=80 units/tick, got store1=%d store2=%d (contracts=%+v)",
			qtyByStore[1], qtyByStore[2], api.contracts)
	}
	if totalSpend > 35000 {
		t.Fatalf("total Tick-0 contract spend %d exceeded starting balance 35000", totalSpend)
	}
}
