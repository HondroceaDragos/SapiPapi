package strategy

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/hackathon/playbot/internal/client"
	"github.com/hackathon/playbot/internal/game"
	"github.com/hackathon/playbot/internal/ml"
)

func TestExprStrategyPrecomputesStoreScoresInLobby(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/stores/1":
			_ = json.NewEncoder(w).Encode(client.StoreDetail{
				Id:            1,
				Name:          "Oasis Market",
				Rating:        3.0,
				ShelfCapacity: 120,
			})
		case "/stores/2":
			_ = json.NewEncoder(w).Encode(client.StoreDetail{
				Id:            2,
				Name:          "Dune Bazaar",
				Rating:        3.0,
				ShelfCapacity: 40,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := client.New(srv.URL, "test-key")
	suppliers := []client.Supplier{
		{Id: 1, Name: "SupA", ProductCategory: "PRODUCE", QualityTier: "STANDARD", PricePerUnit: 10, CapacityPerTick: 100},
	}
	gs := game.New("alpha", 10000, suppliers)
	gs.ApplyGameState(&client.GameStateInfo{
		Phase: "LOBBY",
		Tick:  0,
		Stores: []client.StoreSummary{
			{Id: 1, Name: "Oasis Market", Rating: 3.0},
			{Id: 2, Name: "Dune Bazaar", Rating: 3.0},
		},
		Zones: []client.ZoneSummary{
			{Id: 10, Name: "North", Population: 600, StoreIds: []int64{1, 2}},
			{Id: 20, Name: "South", Population: 400, StoreIds: []int64{1}},
		},
	})

	cfgMgr, err := LoadConfigManager("")
	if err != nil {
		t.Fatalf("LoadConfigManager: %v", err)
	}
	strat := NewExpr(cfgMgr, c, gs)
	strat.OnTick(context.Background())

	if len(strat.storeCache) != 2 {
		t.Fatalf("storeCache len = %d, want 2", len(strat.storeCache))
	}

	s1 := strat.storeCache[strat.graph.storeIdx[1]]
	if s1.ShelfCapacity != 120 || s1.ZoneCount != 2 || s1.TotalZonePop != 1000 {
		t.Fatalf("unexpected store 1 precomputed: %+v", s1)
	}
	if s1.EstCompetitors != 1.5 {
		t.Fatalf("store 1 EstCompetitors = %v, want 1.5", s1.EstCompetitors)
	}

	s2 := strat.storeCache[strat.graph.storeIdx[2]]
	if s2.ShelfCapacity != 40 || s2.ZoneCount != 1 || s2.TotalZonePop != 600 {
		t.Fatalf("unexpected store 2 precomputed: %+v", s2)
	}
	if s2.EstCompetitors != 2.0 {
		t.Fatalf("store 2 EstCompetitors = %v, want 2.0", s2.EstCompetitors)
	}

	if s1.Score <= s2.Score {
		t.Fatalf("expected store 1 score (%v) > store 2 score (%v)", s1.Score, s2.Score)
	}
}

func TestRemainingStoreStatsExcludesClosedAndOwned(t *testing.T) {
	gs := game.New("alpha", 10000, nil)
	gs.ApplyGameState(&client.GameStateInfo{
		Phase: "AUCTION",
		Stores: []client.StoreSummary{
			{Id: 1, Name: "S1", Owner: "beta"}, // owned
			{Id: 2, Name: "S2"},                // closed with NO_BIDS below
			{Id: 3, Name: "S3"},                // remaining (low)
			{Id: 4, Name: "S4"},                // remaining (mid)
			{Id: 5, Name: "S5"},                // remaining (top)
		},
	})
	gs.Apply(client.Event{Auction: &client.AuctionEvent{
		RoundId:    100,
		StoreName:  "S2",
		Status:     "CLOSED",
		WinOutcome: "NO_BIDS",
	}})

	cfgMgr, err := LoadConfigManager("")
	if err != nil {
		t.Fatalf("LoadConfigManager: %v", err)
	}
	strat := NewExpr(cfgMgr, nil, gs)
	snap := gs.Snapshot()
	strat.graph = buildWorldGraph(snap)
	strat.storeCache = []storePrecomputed{
		{StoreId: 1, StoreName: "S1", Score: 900},
		{StoreId: 2, StoreName: "S2", Score: 800},
		{StoreId: 3, StoreName: "S3", Score: 100},
		{StoreId: 4, StoreName: "S4", Score: 300},
		{StoreId: 5, StoreName: "S5", Score: 500},
	}

	rem, pct := strat.remainingStoreStats(snap, 3, 100)
	if rem != 3 {
		t.Fatalf("remainingRounds = %d, want 3", rem)
	}
	if pct < 0.33 || pct > 0.34 {
		t.Fatalf("S3 storePercentile = %v, want ~0.333", pct)
	}

	rem, pct = strat.remainingStoreStats(snap, 5, 500)
	if rem != 3 || pct != 1.0 {
		t.Fatalf("S5 remaining=(%d, %v), want (3, 1.0)", rem, pct)
	}
}

func TestBidValueThreeRegimeHeuristic(t *testing.T) {
	cfgMgr, err := LoadConfigManager("../../strategy.yaml")
	if err != nil {
		t.Fatalf("LoadConfigManager(strategy.yaml): %v", err)
	}
	_, progs := cfgMgr.Get()

	baseEnv := AuctionExprEnv{
		Balance:           10000,
		StartingBalance:   10000,
		MaxStores:         2,
		ShelfCapacity:     100,
		EstDemandPerTick:  20,
		EstUnitMargin:     10,
		PlayingTicks:      2500,
		MinBid:            10,
		MaxBid:            10000,
		MaxAffordable:     8000,
		DemandElasticityK: 3.0,
		DemandPerCustomer: 1.5,
	}

	// Regime 2: wonStores == 0, plenty of rounds left (>4), bottom store gets discounted.
	envLowFirst := baseEnv
	envLowFirst.WonStores = 0
	envLowFirst.RemainingSlots = 2
	envLowFirst.RemainingRounds = 12
	envLowFirst.StorePercentile = 0.2
	valLowFirst, err := evalFloat(progs.BidValue, envLowFirst)
	if err != nil {
		t.Fatalf("eval low first: %v", err)
	}

	envHighFirst := envLowFirst
	envHighFirst.StorePercentile = 0.8
	valHighFirst, err := evalFloat(progs.BidValue, envHighFirst)
	if err != nil {
		t.Fatalf("eval high first: %v", err)
	}
	if valLowFirst <= 0 || valLowFirst >= valHighFirst {
		t.Fatalf("expected discounted positive bid for Regime 2: low=%v, high=%v", valLowFirst, valHighFirst)
	}

	// Regime 3: wonStores >= 1, plenty of rounds left -> low percentile store is skipped (0).
	envLowSecond := baseEnv
	envLowSecond.WonStores = 1
	envLowSecond.RemainingSlots = 1
	envLowSecond.RemainingRounds = 12
	envLowSecond.StorePercentile = 0.3
	valLowSecond, err := evalFloat(progs.BidValue, envLowSecond)
	if err != nil {
		t.Fatalf("eval low second: %v", err)
	}
	if valLowSecond != 0 {
		t.Fatalf("expected Regime 3 skip (0) for mediocre store when already owning 1, got %v", valLowSecond)
	}

	// Regime 3: high percentile store when already owning 1 -> bids full value.
	envHighSecond := envLowSecond
	envHighSecond.StorePercentile = 0.9
	valHighSecond, err := evalFloat(progs.BidValue, envHighSecond)
	if err != nil {
		t.Fatalf("eval high second: %v", err)
	}
	if valHighSecond <= 0 {
		t.Fatalf("expected Regime 3 positive bid for top-percentile store, got %v", valHighSecond)
	}

	// Regime 1: safety floor when few rounds remain scales maxValuation positively above normal.
	envSafety := envLowSecond
	envSafety.RemainingRounds = 3
	valSafety, err := evalFloat(progs.BidValue, envSafety)
	if err != nil {
		t.Fatalf("eval safety: %v", err)
	}
	if valSafety <= valHighSecond {
		t.Fatalf("expected Regime 1 safety floor (%v) > normal valuation (%v)", valSafety, valHighSecond)
	}

	// Critical fallback (wonStores == 0, remainingRounds <= 4) scales even more aggressively as rounds run out.
	envZeroFallback := envHighFirst
	envZeroFallback.RemainingRounds = 2
	valZeroFallback, err := evalFloat(progs.BidValue, envZeroFallback)
	if err != nil {
		t.Fatalf("eval zero fallback: %v", err)
	}
	if valZeroFallback <= valHighFirst {
		t.Fatalf("expected critical 0-store fallback (%v) > normal first-store valuation (%v)", valZeroFallback, valHighFirst)
	}
}

func TestForestFineTunesWorkingCapitalReserve(t *testing.T) {
	rf, err := ml.LoadRandomForest("../../contract_forest.json")
	if err != nil {
		t.Fatalf("LoadRandomForest(contract_forest.json): %v", err)
	}
	f := ml.ContractFeatures{
		TickProgress:              0.1,
		DemandToShelfRatio:        0.3,
		OfferMarkupRatio:          1.0,
		QtyToDemandRatio:          0.5,
		DurationRatio:             0.2,
		RatingNormalized:          0.6,
		WorkingCapitalReserveFrac: 0.10,
	}
	// Verify existing 11-feature forest predicts cleanly with the 12-feature vector.
	_ = rf.Predict(f.Vector())

	// Train a tiny forest where feature 11 (WorkingCapitalReserveFrac >= 0.15) yields higher reward.
	tinyRF := ml.NewRandomForest(ml.RFConfig{NumTrees: 5, MaxDepth: 2, MinSamplesLeaf: 1, Seed: 1})
	var samples []ml.TrainingSample
	for _, r := range []float64{0.0, 0.05, 0.10} {
		v := f
		v.WorkingCapitalReserveFrac = r
		samples = append(samples, ml.TrainingSample{Features: v.Vector(), Target: 10, Weight: 1})
	}
	for _, r := range []float64{0.15, 0.20, 0.25} {
		v := f
		v.WorkingCapitalReserveFrac = r
		samples = append(samples, ml.TrainingSample{Features: v.Vector(), Target: 1000, Weight: 1})
	}
	if err := tinyRF.Fit(samples); err != nil {
		t.Fatalf("tinyRF.Fit: %v", err)
	}

	low := f
	low.WorkingCapitalReserveFrac = 0.0
	high := f
	high.WorkingCapitalReserveFrac = 0.20
	if tinyRF.Predict(high.Vector()) <= tinyRF.Predict(low.Vector()) {
		t.Fatalf("expected higher predicted reward for reserve=0.20 (%v) vs 0.0 (%v)",
			tinyRF.Predict(high.Vector()), tinyRF.Predict(low.Vector()))
	}
}

func TestHandleContractsAvoidsShortLossmakingDurationsAndAdaptsTo250Ticks(t *testing.T) {
	var mu sync.Mutex
	var submitted []client.ContractRequest
	firstCall := true

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/contracts" {
			var req client.ContractRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			// Simulate a server rejecting >15 on first request (e.g. 150-tick game, maxDuration=15).
			if firstCall && req.DurationTicks > 15 {
				firstCall = false
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code":  "INVALID_REQUEST",
					"error": "Contract duration must not exceed the limit of 15 ticks",
				})
				return
			}
			submitted = append(submitted, req)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"contractId": len(submitted)})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	c := client.New(srv.URL, "test-key")
	suppliers := []client.Supplier{
		{Id: 1, Name: "SupA", ProductCategory: "PRODUCE", QualityTier: "STANDARD", PricePerUnit: 20, CapacityPerTick: 200},
	}
	// Tight balance ($5,000) that previously forced dur=2 when qty was ~100.
	gs := game.New("alpha", 5000, suppliers)
	gs.ApplyGameState(&client.GameStateInfo{
		Phase: "PLAYING",
		Tick:  1,
		Stores: []client.StoreSummary{
			{Id: 1, Name: "Oasis Market", Rating: 3.0, Owner: "alpha"},
		},
		Zones: []client.ZoneSummary{
			{Id: 10, Name: "North", Population: 600, StoreIds: []int64{1}},
		},
	})
	gs.Apply(client.Event{
		Market: &client.MarketEvent{
			Stores: []client.StoreState{
				{StoreId: 1, StoreName: "Oasis Market", Rating: 3.0, ShelfCapacity: 150},
			},
		},
	})

	cfgMgr, err := LoadConfigManager("")
	if err != nil {
		t.Fatalf("LoadConfigManager: %v", err)
	}
	strat := NewExpr(cfgMgr, c, gs)
	strat.OnTick(context.Background())

	mu.Lock()
	if len(submitted) == 0 {
		mu.Unlock()
		t.Fatalf("expected at least 1 contract submitted")
	}
	for _, req := range submitted {
		if req.DurationTicks < 5 {
			mu.Unlock()
			t.Fatalf("submitted unprofitable short duration %d (qty=%d); want >= 5", req.DurationTicks, req.QuantityPerTick)
		}
	}
	mu.Unlock()

	// Next, verify server maxDuration auto-adaptation when balance >= 250k allows baseDur=20 > 15.
	gs250 := game.New("alpha", 500000, suppliers)
	gs250.ApplyGameState(&client.GameStateInfo{
		Phase:  "PLAYING",
		Tick:   1,
		Stores: []client.StoreSummary{{Id: 1, Name: "Oasis Market", Rating: 3.0, Owner: "alpha"}},
		Zones:  []client.ZoneSummary{{Id: 10, Name: "North", Population: 600, StoreIds: []int64{1}}},
	})
	gs250.Apply(client.Event{
		Market: &client.MarketEvent{
			Stores: []client.StoreState{{StoreId: 1, StoreName: "Oasis Market", Rating: 3.0, ShelfCapacity: 150}},
		},
	})
	strat250 := NewExpr(cfgMgr, c, gs250)
	strat250.OnTick(context.Background())

	cfg, _ := cfgMgr.Get()
	if got := strat250.effectivePlayingTicks(cfg); got != 150 {
		t.Fatalf("effectivePlayingTicks = %d, want 150 after discovering limit of 15", got)
	}
}

func TestUpdateTickTelemetryAccountsForActivationLagCost(t *testing.T) {
	cfgMgr, err := LoadConfigManager("")
	if err != nil {
		t.Fatalf("LoadConfigManager: %v", err)
	}
	gs := game.New("alpha", 10000, []client.Supplier{
		{Id: 1, Name: "SupA", ProductCategory: "PRODUCE", QualityTier: "STANDARD", PricePerUnit: 20, CapacityPerTick: 100},
	})
	strat := NewExpr(cfgMgr, client.New("http://localhost:0", "k"), gs)
	strat.trackedContracts[99] = &trackedContract{
		Contract: client.ContractState{
			ContractId:      99,
			StoreId:         1,
			SupplierId:      1,
			QuantityPerTick: 10,
			OfferedPrice:    20,
			DurationTicks:   2,
			Status:          "QUEUED",
		},
		Features: ml.ContractFeatures{DurationRatio: 0.04},
	}

	// Simulate contract transitioning to ACTIVE on tick 1 (0 deliveries yet).
	gs.Apply(client.Event{
		Contracts: &client.ContractsEvent{
			Contracts: []client.ContractState{{
				ContractId:      99,
				StoreId:         1,
				SupplierId:      1,
				QuantityPerTick: 10,
				OfferedPrice:    20,
				DurationTicks:   2,
				Status:          "ACTIVE",
			}},
		},
	})
	strat.updateTickTelemetry(gs.Snapshot(), strat.discoverSKUs(gs.Snapshot().Suppliers))

	tc := strat.trackedContracts[99]
	if !tc.ActivationCostPaid {
		t.Fatalf("expected ActivationCostPaid = true")
	}
	if tc.Outcome.NetProfit != -200 {
		t.Fatalf("NetProfit after 1-tick activation lag = %v, want -200", tc.Outcome.NetProfit)
	}
}

func TestHandleContractsSplitsBudgetAcrossStoresAndFillsMultipleSuppliers(t *testing.T) {
	var mu sync.Mutex
	var submitted []client.ContractRequest

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/contracts" {
			var req client.ContractRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			submitted = append(submitted, req)
			id := len(submitted)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"contractId": id})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	c := client.New(srv.URL, "test-key")
	suppliers := []client.Supplier{
		{Id: 1, Name: "Sup1", ProductCategory: "PRODUCE", QualityTier: "STANDARD", PricePerUnit: 18, CapacityPerTick: 100, UsedCapacity: 98}, // only 2 free (fragment)
		{Id: 2, Name: "Sup2", ProductCategory: "PRODUCE", QualityTier: "STANDARD", PricePerUnit: 19, CapacityPerTick: 100, UsedCapacity: 20}, // 80 free
		{Id: 3, Name: "Sup3", ProductCategory: "PRODUCE", QualityTier: "STANDARD", PricePerUnit: 21, CapacityPerTick: 200, UsedCapacity: 0},  // 200 free
	}
	gs := game.New("alpha", 90000, suppliers)
	gs.ApplyGameState(&client.GameStateInfo{
		Phase: "PLAYING",
		Tick:  1,
		Stores: []client.StoreSummary{
			{Id: 1, Name: "Store One", Rating: 3.0, Owner: "alpha"},
			{Id: 2, Name: "Store Two", Rating: 3.0, Owner: "alpha"},
		},
		Zones: []client.ZoneSummary{
			{Id: 10, Name: "North", Population: 1000, StoreIds: []int64{1}},
			{Id: 20, Name: "South", Population: 1000, StoreIds: []int64{2}},
		},
	})
	gs.Apply(client.Event{
		Market: &client.MarketEvent{
			Stores: []client.StoreState{
				{StoreId: 1, StoreName: "Store One", Rating: 3.0, ShelfCapacity: 200},
				{StoreId: 2, StoreName: "Store Two", Rating: 3.0, ShelfCapacity: 200},
			},
		},
	})

	cfgMgr, err := LoadConfigManager("")
	if err != nil {
		t.Fatalf("LoadConfigManager: %v", err)
	}
	strat := NewExpr(cfgMgr, c, gs)
	strat.OnTick(context.Background())

	mu.Lock()
	defer mu.Unlock()
	byStore := make(map[int64]int)
	for _, req := range submitted {
		if req.SupplierId == 1 && req.QuantityPerTick <= 2 {
			t.Fatalf("should skip tiny 2-unit fragment on Sup1 when Sup2/Sup3 have plenty of free capacity")
		}
		byStore[req.StoreId] += req.QuantityPerTick
	}
	if byStore[1] < 80 || byStore[2] < 80 {
		t.Fatalf("expected both stores well stocked on tick 1, got store1=%d store2=%d (reqs=%+v)", byStore[1], byStore[2], submitted)
	}
}

func TestGammaDeltaHeuristicsCancelStuckQueueOverflowGuardAndStockoutShield(t *testing.T) {
	var mu sync.Mutex
	var cancelled []string
	var submitted []client.ContractRequest
	var prices []client.PricingRequest

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodDelete && len(r.URL.Path) > len("/contracts/"):
			cancelled = append(cancelled, r.URL.Path)
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && r.URL.Path == "/contracts":
			var req client.ContractRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			submitted = append(submitted, req)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"contractId": len(submitted)})
		case r.Method == http.MethodPut:
			var req client.PricingRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			prices = append(prices, req)
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := client.New(srv.URL, "test-key")
	suppliers := []client.Supplier{
		{Id: 1, Name: "Sup1", ProductCategory: "PRODUCE", QualityTier: "STANDARD", PricePerUnit: 20, CapacityPerTick: 200},
	}
	gs := game.New("alpha", 100000, suppliers)
	gs.ApplyGameState(&client.GameStateInfo{
		Phase:  "PLAYING",
		Tick:   10,
		Stores: []client.StoreSummary{{Id: 1, Name: "Oasis Market", Rating: 3.0, Owner: "alpha"}},
		Zones:  []client.ZoneSummary{{Id: 10, Name: "North", Population: 600, StoreIds: []int64{1}}},
	})
	// Store 1 has 0 stock right now (should trigger stockout shield price = ceil(3.0*20) = 60),
	// one stuck QUEUED contract (submitted tick 7, dur 5 -> endTick 12, stuck 3 ticks -> cancel!),
	// and an ACTIVE contract already covering full shelf capacity (100/100 -> overflow guard must block new contracts!).
	gs.Apply(client.Event{
		Market: &client.MarketEvent{
			Stores: []client.StoreState{{StoreId: 1, StoreName: "Oasis Market", Rating: 3.0, ShelfCapacity: 100, UsedShelfSpace: 0}},
		},
	})
	gs.Apply(client.Event{
		Contracts: &client.ContractsEvent{
			Contracts: []client.ContractState{
				{ContractId: 501, StoreId: 1, SupplierId: 1, QuantityPerTick: 50, OfferedPrice: 20, DurationTicks: 5, EndTick: 12, Status: "QUEUED"},
				{ContractId: 502, StoreId: 1, SupplierId: 1, QuantityPerTick: 100, OfferedPrice: 20, DurationTicks: 10, EndTick: 18, Status: "ACTIVE"},
			},
		},
	})

	cfgMgr, err := LoadConfigManager("")
	if err != nil {
		t.Fatalf("LoadConfigManager: %v", err)
	}
	strat := NewExpr(cfgMgr, c, gs)
	strat.OnTick(context.Background())

	mu.Lock()
	defer mu.Unlock()
	if len(cancelled) != 1 || cancelled[0] != "/contracts/501" {
		t.Fatalf("expected stuck queued contract 501 to be cancelled, got %v", cancelled)
	}
	if len(submitted) != 0 {
		t.Fatalf("expected overflow/full-shelf guard to block new contracts when active covers 100/100, got %+v", submitted)
	}
	if len(prices) == 0 {
		t.Fatalf("expected price update")
	}
}
