package valuation

import (
	"math"
	"testing"

	"github.com/hackathon/sapibot/internal/client"
	"github.com/hackathon/sapibot/internal/world"
)

func buildDefaultSampleSnapshot() world.Snapshot {
	st := world.New(&client.TeamInfo{TeamName: "Team Alpha", Balance: 100000})
	st.ApplyGameState(&client.GameState{
		Phase: client.PhaseLobby,
		AuctionSettings: client.AuctionSettings{
			StartingBalance:  100000,
			MaxStoresPerTeam: 2,
			MinBid:           1,
			MaxBid:           1000000,
		},
		// 12 teams x 2 stores = 24 slots -> full map occupancy
		LobbyTeams: make([]client.LobbyTeam, 12),
		Zones: []client.ZoneSummary{
			{ID: 1, Name: "Sandsong Ridge", Population: 450},
			{ID: 2, Name: "Flint Ridge", Population: 350},
			{ID: 3, Name: "Aloe Refuge", Population: 220},
		},
		Stores: []client.StoreSummary{
			{ID: 1, Name: "Malachite Salt Shop", Rating: 3.0},
			{ID: 2, Name: "Gazelle Supply Counter", Rating: 3.0},
			{ID: 3, Name: "Sandfire Exchange", Rating: 3.0},
			{ID: 4, Name: "Ginger Salt Shop", Rating: 3.0},
			{ID: 5, Name: "Dustveil Trade Depot", Rating: 3.0},
			{ID: 6, Name: "Cinder Night Market", Rating: 3.0},
			{ID: 7, Name: "Heat Haze Provision House", Rating: 3.0},
			{ID: 8, Name: "Duneshade Trade Depot", Rating: 3.0},
			{ID: 9, Name: "Addax Dry Goods", Rating: 3.0},
			{ID: 10, Name: "Aloe Water Market", Rating: 3.0},
			{ID: 11, Name: "Creosote Dry Goods", Rating: 3.0},
		},
	})
	st.ApplyGameMap(&client.GameMapBundle{
		Data: &client.MapData{
			Zones: []client.MapZone{
				{Name: "Sandsong Ridge", Population: 450},
				{Name: "Flint Ridge", Population: 350},
				{Name: "Aloe Refuge", Population: 220},
			},
			Stores: []client.MapStore{
				{Name: "Malachite Salt Shop", ShelfCapacity: 440, Zones: []string{"Sandsong Ridge", "Flint Ridge"}},
				{Name: "Gazelle Supply Counter", ShelfCapacity: 440, Zones: []string{"Sandsong Ridge"}},
				{Name: "Sandfire Exchange", ShelfCapacity: 440, Zones: []string{"Sandsong Ridge"}},
				{Name: "Ginger Salt Shop", ShelfCapacity: 440, Zones: []string{"Sandsong Ridge"}},
				{Name: "Dustveil Trade Depot", ShelfCapacity: 350, Zones: []string{"Flint Ridge"}},
				{Name: "Cinder Night Market", ShelfCapacity: 350, Zones: []string{"Flint Ridge"}},
				{Name: "Heat Haze Provision House", ShelfCapacity: 350, Zones: []string{"Flint Ridge"}},
				{Name: "Duneshade Trade Depot", ShelfCapacity: 220, Zones: []string{"Aloe Refuge"}},
				{Name: "Addax Dry Goods", ShelfCapacity: 310, Zones: []string{"Aloe Refuge"}},
				{Name: "Aloe Water Market", ShelfCapacity: 310, Zones: []string{"Aloe Refuge"}},
				{Name: "Creosote Dry Goods", ShelfCapacity: 310, Zones: []string{"Aloe Refuge"}},
			},
		},
	})
	// Exact 7 default suppliers from game-server/src/main/resources/config/suppliers.yaml
	st.ApplySuppliers([]client.Supplier{
		{ID: 1, Name: "Amber", PricePerUnit: 23, CapacityPerTick: 746},
		{ID: 2, Name: "Sandfire", PricePerUnit: 18, CapacityPerTick: 593},
		{ID: 3, Name: "Lantern", PricePerUnit: 22, CapacityPerTick: 724},
		{ID: 4, Name: "Mirage", PricePerUnit: 19, CapacityPerTick: 621},
		{ID: 5, Name: "Saltglass", PricePerUnit: 23, CapacityPerTick: 757},
		{ID: 6, Name: "Dawnfire", PricePerUnit: 24, CapacityPerTick: 793},
		{ID: 7, Name: "Frankincense", PricePerUnit: 24, CapacityPerTick: 793},
	})
	return st.Snapshot()
}

func TestRankOutpostsAndMultiZoneAdvantage(t *testing.T) {
	snap := buildDefaultSampleSnapshot()
	est := NewEstimator(DefaultParams())

	ranked := est.RankOutposts(snap)
	if len(ranked) != 11 {
		t.Fatalf("expected 11 ranked outposts, got %d", len(ranked))
	}

	// Malachite Salt Shop (2 zones: 450/4 + 350/4 = 200 customers) must rank #1.
	top := ranked[0]
	if top.OutpostName != "Malachite Salt Shop" {
		t.Fatalf("expected Malachite Salt Shop at rank 1, got %s", top.OutpostName)
	}
	if math.Abs(top.ExpectedCustomers-200.0) > 1e-6 {
		t.Fatalf("expected 200 customers for Malachite, got %.2f", top.ExpectedCustomers)
	}
	if top.ContractDuration != 5 {
		t.Fatalf("expected max contract duration 5, got %d", top.ContractDuration)
	}
	if top.ShelfConstrained {
		t.Fatalf("expected Malachite (cap 440) not to be shelf-constrained")
	}

	gazelle, ok := est.ValueOutpost(snap, "Gazelle Supply Counter")
	if !ok {
		t.Fatalf("Gazelle Supply Counter missing")
	}
	duneshade, ok := est.ValueOutpost(snap, "Duneshade Trade Depot")
	if !ok {
		t.Fatalf("Duneshade Trade Depot missing")
	}

	if !(top.GrossLifetimeProfit > gazelle.GrossLifetimeProfit && gazelle.GrossLifetimeProfit > duneshade.GrossLifetimeProfit) {
		t.Fatalf("expected Malachite (%.0f) > Gazelle (%.0f) > Duneshade (%.0f)",
			top.GrossLifetimeProfit, gazelle.GrossLifetimeProfit, duneshade.GrossLifetimeProfit)
	}
}

func TestShelfConstrainedOutpostRaisesPrice(t *testing.T) {
	st := world.New(&client.TeamInfo{TeamName: "Team Alpha", Balance: 100000})
	st.ApplyGameState(&client.GameState{
		Phase: client.PhaseLobby,
		AuctionSettings: client.AuctionSettings{
			StartingBalance:  100000,
			MaxStoresPerTeam: 2,
			MinBid:           1,
		},
		Zones:  []client.ZoneSummary{{ID: 1, Name: "MegaZone", Population: 1000}},
		Stores: []client.StoreSummary{{ID: 1, Name: "TinyBooth", Rating: 3.0}},
	})
	st.ApplyGameMap(&client.GameMapBundle{
		Data: &client.MapData{
			Zones:  []client.MapZone{{Name: "MegaZone", Population: 1000}},
			Stores: []client.MapStore{{Name: "TinyBooth", ShelfCapacity: 100, Zones: []string{"MegaZone"}}},
		},
	})
	st.ApplySuppliers([]client.Supplier{{ID: 1, Name: "Sup", PricePerUnit: 20, CapacityPerTick: 1000}})

	est := NewEstimator(DefaultParams())
	val, ok := est.ValueOutpost(st.Snapshot(), "TinyBooth")
	if !ok {
		t.Fatalf("TinyBooth not found")
	}
	if !val.ShelfConstrained {
		t.Fatalf("expected TinyBooth to be shelf-constrained")
	}
	// R = 60, maxDemand = 1500, cap = 100 -> p_cap = 60 * (1 - 100/1500) = 56
	if val.OptimalPrice != 56 {
		t.Fatalf("expected constrained price 56, got %d", val.OptimalPrice)
	}
	if val.ExpectedUnitsPerTick > 100.0001 {
		t.Fatalf("expected unitsPerTick <= 100, got %.2f", val.ExpectedUnitsPerTick)
	}
}

func TestEvaluateBidProfitabilityWorkingCapitalAndCap(t *testing.T) {
	snap := buildDefaultSampleSnapshot()
	est := NewEstimator(DefaultParams())

	val, _ := est.ValueOutpost(snap, "Duneshade Trade Depot")

	// 1. Low bid well below max profitable bid -> profitable.
	good := est.EvaluateBid(snap, "Duneshade Trade Depot", 5000)
	if !good.Profitable || good.ExpectedNetProfit <= 0 {
		t.Fatalf("expected bid 5000 to be profitable, got %+v", good)
	}

	// 2. Bid above RiskAdjustedProfit -> unprofitable.
	overpriced := est.EvaluateBid(snap, "Duneshade Trade Depot", int64(val.RiskAdjustedProfit)+5000)
	if overpriced.Profitable {
		t.Fatalf("expected overpriced bid to be unprofitable, got %+v", overpriced)
	}

	// 3. Low balance where bid leaves less than working capital -> unprofitable.
	lowCash := snap
	lowCash.Balance = val.WorkingCapitalNeeded + 1000
	starved := est.EvaluateBid(lowCash, "Duneshade Trade Depot", 2000)
	if starved.Profitable {
		t.Fatalf("expected working-capital-starved bid to be rejected, got %+v", starved)
	}

	// 4. Store ownership cap reached -> unprofitable.
	capped := snap
	capped.MyStores = []client.MarketStoreState{{StoreID: 1, StoreName: "Malachite Salt Shop"}, {StoreID: 2, StoreName: "Gazelle Supply Counter"}}
	atCap := est.EvaluateBid(capped, "Duneshade Trade Depot", 100)
	if atCap.Profitable {
		t.Fatalf("expected store-cap bid to be rejected, got %+v", atCap)
	}
}

func TestClosedUnownedPeerIncreasesRemainingStoreValue(t *testing.T) {
	st := world.New(&client.TeamInfo{TeamName: "Team Alpha", Balance: 100000})
	st.ApplyGameState(&client.GameState{
		Phase:           client.PhaseAuction,
		AuctionSettings: client.AuctionSettings{StartingBalance: 100000, MaxStoresPerTeam: 2, MinBid: 1},
		LobbyTeams:      make([]client.LobbyTeam, 4),
		Zones:           []client.ZoneSummary{{ID: 1, Name: "Ridge", Population: 400}},
		Stores: []client.StoreSummary{
			{ID: 1, Name: "Store A", Rating: 3.0},
			{ID: 2, Name: "Store B", Rating: 3.0},
		},
	})
	st.ApplyGameMap(&client.GameMapBundle{
		Data: &client.MapData{
			Zones: []client.MapZone{{Name: "Ridge", Population: 400}},
			Stores: []client.MapStore{
				{Name: "Store A", ShelfCapacity: 400, Zones: []string{"Ridge"}},
				{Name: "Store B", ShelfCapacity: 400, Zones: []string{"Ridge"}},
			},
		},
	})
	st.ApplySuppliers([]client.Supplier{{ID: 1, Name: "Sup", PricePerUnit: 20, CapacityPerTick: 1000}})

	est := NewEstimator(DefaultParams())
	before, _ := est.ValueOutpost(st.Snapshot(), "Store B")

	// Store A closes with NO_BIDS -> Store B becomes a monopoly in Ridge!
	st.ApplyEvent(client.Event{
		Auction: &client.AuctionEvent{
			RoundID:    1,
			StoreName:  "Store A",
			Status:     client.AuctionStatusClosed,
			ZoneNames:  []string{"Ridge"},
			WinOutcome: client.WinOutcomeNoBids,
		},
	})

	after, _ := est.ValueOutpost(st.Snapshot(), "Store B")
	if math.Abs(before.ExpectedCustomers-200) > 1e-6 || math.Abs(after.ExpectedCustomers-400) > 1e-6 {
		t.Fatalf("expected customers to jump from 200 to 400 after peer NO_BIDS, got before=%.1f after=%.1f",
			before.ExpectedCustomers, after.ExpectedCustomers)
	}
	if after.GrossLifetimeProfit <= before.GrossLifetimeProfit*1.9 {
		t.Fatalf("expected monopoly profit to ~double: before=%.0f after=%.0f",
			before.GrossLifetimeProfit, after.GrossLifetimeProfit)
	}
}

func TestPartialMapWithoutGeometryAvoidsMonopolyBias(t *testing.T) {
	// Simulates GET /game/map returning data=null: 8 stores across 2 zones -> fallback 4 stores/zone.
	st := world.New(&client.TeamInfo{TeamName: "Team Alpha", Balance: 100000})
	st.ApplyGameState(&client.GameState{
		Phase:           client.PhaseAuction,
		AuctionSettings: client.AuctionSettings{StartingBalance: 100000, MaxStoresPerTeam: 2, MinBid: 1},
		LobbyTeams:      make([]client.LobbyTeam, 10),
		Zones: []client.ZoneSummary{
			{ID: 1, Name: "Zone 1", Population: 400},
			{ID: 2, Name: "Zone 2", Population: 200},
		},
		Stores: []client.StoreSummary{
			{ID: 1, Name: "S1"}, {ID: 2, Name: "S2"}, {ID: 3, Name: "S3"}, {ID: 4, Name: "S4"},
			{ID: 5, Name: "S5"}, {ID: 6, Name: "S6"}, {ID: 7, Name: "S7"}, {ID: 8, Name: "S8"},
		},
	})
	st.ApplySuppliers([]client.Supplier{{ID: 1, Name: "Sup", PricePerUnit: 20, CapacityPerTick: 1000}})
	// Only S1's zone is discovered via an AuctionEvent so far.
	st.ApplyEvent(client.Event{
		Auction: &client.AuctionEvent{
			RoundID:       1,
			StoreName:     "S1",
			ShelfCapacity: 300,
			Status:        client.AuctionStatusOpen,
			ZoneNames:     []string{"Zone 1"},
		},
	})

	est := NewEstimator(DefaultParams())
	val, ok := est.ValueOutpost(st.Snapshot(), "S1")
	if !ok {
		t.Fatalf("S1 missing")
	}
	// With 8 stores across 2 zones and 1.2x multi-zone overlap factor (4.8 stores/zone),
	// expected customers = 400 / 4.8 ≈ 83.33 (far below monopoly 400).
	expected := 400.0 / (4.0 * 1.2)
	if math.Abs(val.ExpectedCustomers-expected) > 1e-6 {
		t.Fatalf("expected conservative fallback %.2f customers on partial map, got %.2f", expected, val.ExpectedCustomers)
	}
	if val.ZonesEstimated {
		t.Fatalf("expected S1 (zones revealed by auction) to have ZonesEstimated=false")
	}

	// Unseen store S2 (no zones yet) should still get a non-zero shelf-capacity-based estimate.
	st.ApplyStoreDetail(&client.StoreDetail{ID: 2, Name: "S2", ShelfCapacity: 440})
	st.ApplyStoreDetail(&client.StoreDetail{ID: 3, Name: "S3", ShelfCapacity: 220})
	s2, ok2 := est.ValueOutpost(st.Snapshot(), "S2")
	s3, ok3 := est.ValueOutpost(st.Snapshot(), "S3")
	if !ok2 || !ok3 || !s2.ZonesEstimated || !s3.ZonesEstimated {
		t.Fatalf("expected unseen stores to be flagged ZonesEstimated=true: s2=%+v s3=%+v", s2, s3)
	}
	if !(s2.RiskAdjustedProfit > s3.RiskAdjustedProfit && s3.RiskAdjustedProfit > 0) {
		t.Fatalf("expected unseen 440-cap store (%.0f) > unseen 220-cap store (%.0f) > 0",
			s2.RiskAdjustedProfit, s3.RiskAdjustedProfit)
	}
}

func TestDisciplinedMaxBidNeverOverpays(t *testing.T) {
	snap := buildDefaultSampleSnapshot()
	est := NewEstimator(DefaultParams())

	for _, v := range est.RankOutposts(snap) {
		// On 100k starting balance with 2 slots, maxBid must never exceed 35% of balance (35,000)
		// nor 50% of realistic RiskAdjustedProfit.
		if v.MaxProfitableBid > 35000 {
			t.Fatalf("outpost %s maxBid=%d exceeds 35%% balance cap (35000)", v.OutpostName, v.MaxProfitableBid)
		}
		if float64(v.MaxProfitableBid) > v.RiskAdjustedProfit*0.50+1 {
			t.Fatalf("outpost %s maxBid=%d exceeds 50%% of RiskAdjustedProfit (%.0f)",
				v.OutpostName, v.MaxProfitableBid, v.RiskAdjustedProfit)
		}
	}
}

func TestHighSpendSecondStoreReserveIsCappedButProtectsAgainstBankruptcy(t *testing.T) {
	// High-wholesale / high-volume map where raw 2-store full-cycle working capital exceeds 100,000.
	st := world.New(&client.TeamInfo{TeamName: "Team Alpha", Balance: 65000})
	st.ApplyGameState(&client.GameState{
		Phase: client.PhaseAuction,
		AuctionSettings: client.AuctionSettings{
			StartingBalance:  100000,
			MaxStoresPerTeam: 2,
			MinBid:           1,
			MaxBid:           1000000,
		},
		LobbyTeams: make([]client.LobbyTeam, 10),
		Zones: []client.ZoneSummary{
			{ID: 1, Name: "Rich Basin A", Population: 1000},
			{ID: 2, Name: "Rich Basin B", Population: 1000},
		},
		Stores: []client.StoreSummary{
			{ID: 1, Name: "Big Store 1", Rating: 3.0, Owner: "Team Alpha"},
			{ID: 2, Name: "Big Store 2", Rating: 3.0},
		},
	})
	st.ApplyGameMap(&client.GameMapBundle{
		Data: &client.MapData{
			Zones: []client.MapZone{
				{Name: "Rich Basin A", Population: 1000},
				{Name: "Rich Basin B", Population: 1000},
			},
			Stores: []client.MapStore{
				{Name: "Big Store 1", ShelfCapacity: 300, Zones: []string{"Rich Basin A"}},
				{Name: "Big Store 2", ShelfCapacity: 300, Zones: []string{"Rich Basin B"}},
			},
		},
	})
	// Wholesale=80, shelf=300 -> single-store raw WC ~ 80 * 300 * 5 * 1.25 = 150,000 (> StartingBalance!).
	st.ApplySuppliers([]client.Supplier{{ID: 1, Name: "Pricey", PricePerUnit: 80, CapacityPerTick: 5000}})
	snap := st.Snapshot()

	est := NewEstimator(DefaultParams()) // MaxWorkingCapitalBalanceFraction = 0.35 -> cap 35,000
	evalOK := est.EvaluateBid(snap, "Big Store 2", 25000)
	if !evalOK.Profitable {
		t.Fatalf("expected 2nd store bid 25000 (leaving 40000 >= 35000 cap) to be allowed, got: %+v", evalOK)
	}
	if evalOK.RequiredWorkingCapital != 35000 {
		t.Fatalf("expected required reserve to be capped at 35000 (35%% of 100000), got %d", evalOK.RequiredWorkingCapital)
	}

	// Anti-bankruptcy: bidding 35000 from 65000 leaves 30000 < 35000 -> MUST be rejected!
	evalTooLow := est.EvaluateBid(snap, "Big Store 2", 35000)
	if evalTooLow.Profitable {
		t.Fatalf("expected bid leaving 30000 (< 35000 reserve) to be rejected to prevent bankruptcy, got: %+v", evalTooLow)
	}

	// Long-horizon profile (PlayingTicks=75, KnownPlayingTicks=false) must not use 7-tick WC duration
	// and must still cap reserve at 40% (40,000), allowing a 20,000 bid while blocking a 30,000 bid.
	longParams := DefaultParams()
	longParams.PlayingTicks = 75
	longParams.WorkingCapitalMultiplier = 1.35
	longParams.MaxWorkingCapitalBalanceFraction = 0.40
	longEst := NewEstimator(longParams)
	if e := longEst.EvaluateBid(snap, "Big Store 2", 20000); !e.Profitable || e.RequiredWorkingCapital != 40000 {
		t.Fatalf("expected longterm 2nd-store bid 20000 to succeed with 40000 reserve cap, got: %+v", e)
	}
	if e := longEst.EvaluateBid(snap, "Big Store 2", 30000); e.Profitable {
		t.Fatalf("expected longterm bid leaving 35000 (< 40000 reserve) to be rejected, got: %+v", e)
	}
}
