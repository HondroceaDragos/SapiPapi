package strategy

import (
	"context"
	"math"
	"testing"

	"github.com/hackathon/playbot/internal/client"
	"github.com/hackathon/playbot/internal/game"
)

type mockActionClient struct {
	bids      []client.BidRequest
	contracts []client.ContractRequest
	cancels   []int64
	pricings  []client.PricingRequest
	suppliers []client.Supplier
	nowMs     int64
}

func (m *mockActionClient) PlaceBid(_ context.Context, roundId, amount int64) error {
	m.bids = append(m.bids, client.BidRequest{RoundId: roundId, Amount: amount})
	return nil
}
func (m *mockActionClient) SubmitContract(_ context.Context, req client.ContractRequest) error {
	m.contracts = append(m.contracts, req)
	return nil
}
func (m *mockActionClient) CancelContract(_ context.Context, contractId int64) error {
	m.cancels = append(m.cancels, contractId)
	return nil
}
func (m *mockActionClient) SetPricing(_ context.Context, _ int64, req client.PricingRequest) error {
	m.pricings = append(m.pricings, req)
	return nil
}
func (m *mockActionClient) GetStore(_ context.Context, id int64) (*client.StoreDetail, error) {
	return &client.StoreDetail{Id: id, ShelfCapacity: 100}, nil
}
func (m *mockActionClient) GetSuppliers(_ context.Context) ([]client.Supplier, error) {
	return m.suppliers, nil
}
func (m *mockActionClient) ServerNowMs() int64                         { return m.nowMs }
func (m *mockActionClient) RTTMs() int64                               { return 20 }
func (m *mockActionClient) BidCooldownMs() int64                       { return 500 }
func (m *mockActionClient) CanBidNow() bool                            { return true }
func (m *mockActionClient) ObserveRoundOpen(_ int64, _ int)            {}

func TestContractRefundExactJavaParity(t *testing.T) {
	// Theorem 2: contract submitted at t=0, dur=5, activated at t=1 (w=1), endTick=5.
	// At t=4 (endTick-1): elapsed = 4 - 1 = 3, remTicks = 5 - 3 = 2.
	// offeredPrice=20, qty=10 => remCost = 20*10*2 = 400, 20% penalty = 80 => refund = 320 (1.60 * 20 * 10)!
	st := int64(1)
	got := ContractRefund(20, 10, 5, &st, 5, 4, 20)
	if got != 320 {
		t.Fatalf("ContractRefund at endTick-1 = %d, want 320", got)
	}

	// Endgame d = L + 1: at t=500 (T), endTick=501, submitted at 496, dur=5, startTick=497:
	// elapsed = 500 - 497 = 3, remTicks = 2 => refund = 320!
	st2 := int64(497)
	got2 := ContractRefund(20, 10, 5, &st2, 501, 500, 20)
	if got2 != 320 {
		t.Fatalf("ContractRefund endgame d=L+1 = %d, want 320", got2)
	}

	// Unstarted QUEUED contract at currentTick >= endTick => 0 refund!
	got3 := ContractRefund(20, 10, 5, nil, 5, 5, 20)
	if got3 != 0 {
		t.Fatalf("ContractRefund expired queued = %d, want 0", got3)
	}
}

func TestAllocateStockHamiltonRemainders(t *testing.T) {
	// Stock=10, demand=[10, 10, 10] => 3,3,3 + 1 remainder tie to index 0 => [4, 3, 3]
	alloc := AllocateStock(10, []int{10, 10, 10})
	if alloc[0] != 4 || alloc[1] != 3 || alloc[2] != 3 {
		t.Fatalf("AllocateStock = %v, want [4 3 3]", alloc)
	}
}

func TestAlgebraicZonePriceInversion(t *testing.T) {
	// Suppose we sold at p=40, 100% fulfillment (+0.004), and true zone avg price was 35.0.
	// priceDelta = 0.05 * (35 - 40) / 35 = -0.007142857
	// total delta = +0.004 - 0.007142857 = -0.003142857
	gp := DefaultExprConfig().Game
	suppliers := []client.Supplier{{Id: 1, ProductCategory: "SPICE", QualityTier: "STD", PricePerUnit: 20, CapacityPerTick: 500}}
	gs := game.New("alpha", 100000, suppliers)
	gs.Apply(client.Event{ZoneStats: &client.ZoneStatsEvent{Zones: []client.ZoneStat{{
		ZoneId: 1, ZoneName: "Z1", Population: 200,
		Stores: []client.StoreStat{
			{StoreId: 1, StoreName: "S1", Rating: 3.0, OwnerTeam: "alpha"},
			{StoreId: 2, StoreName: "S2", Rating: 3.0, OwnerTeam: "beta"},
		},
	}}}})
	gs.Apply(client.Event{Market: &client.MarketEvent{Stores: []client.StoreState{{StoreId: 1, StoreName: "S1", Rating: 3.0, ShelfCapacity: 200, UsedShelfSpace: 100}}}})
	newR := 3.0 + 0.004 + 0.05*(35.0-40.0)/35.0
	gs.Apply(client.Event{Market: &client.MarketEvent{Stores: []client.StoreState{{StoreId: 1, StoreName: "S1", Rating: newR, ShelfCapacity: 200, UsedShelfSpace: 50}}}})

	opp := NewOpponentTracker()
	opp.InvertZonePricesFromRating(gs.Snapshot(), map[int64]int64{1: 40}, map[int64]int{1: 50}, map[int64]int{1: 50}, gp)
	got := opp.InferredZonePrice(1)
	if math.Abs(got-35.0) > 0.01 {
		t.Fatalf("InferredZonePrice = %.4f, want 35.0000", got)
	}
}

func TestExactPricingFinalTickNeverDumpsBelowOptimal(t *testing.T) {
	gp := DefaultExprConfig().Game
	gp.PlayingTicks = 100
	suppliers := []client.Supplier{{Id: 1, ProductCategory: "SPICE", QualityTier: "STD", PricePerUnit: 20, CapacityPerTick: 500}}
	mc := &mockActionClient{suppliers: suppliers, nowMs: 10000}
	gs := game.New("alpha", 100000, suppliers)
	gs.Apply(client.Event{Tick: &client.TickEvent{Tick: 99, Phase: "PLAYING"}})
	gs.Apply(client.Event{ZoneStats: &client.ZoneStatsEvent{Zones: []client.ZoneStat{{
		ZoneId: 1, ZoneName: "Z1", Population: 200,
		Stores: []client.StoreStat{{StoreId: 1, StoreName: "S1", Rating: 3.0, OwnerTeam: "alpha"}},
	}}}})
	gs.Apply(client.Event{Market: &client.MarketEvent{Stores: []client.StoreState{{StoreId: 1, StoreName: "S1", Rating: 3.0, ShelfCapacity: 500, UsedShelfSpace: 500}}}})

	strat := NewExact(gp, DefaultExactParams(), OpponentPriors{}, mc, gs)
	strat.OnTick(context.Background())

	if len(mc.pricings) == 0 {
		t.Fatalf("expected pricing call on final tick")
	}
	// pRes = 3.0 * 20 = 60, cMin = 20 => optimal final-tick price is (60+20)/2 = 40!
	gotP := mc.pricings[len(mc.pricings)-1].Price
	if gotP < 38 || gotP > 42 {
		t.Fatalf("final tick price = %d, want ~40 (must not dump near cMin=20!)", gotP)
	}
}

func TestSequentialAuctionAntiDNQAndSnipeWindow(t *testing.T) {
	gp := DefaultExprConfig().Game
	suppliers := []client.Supplier{{Id: 1, ProductCategory: "SPICE", QualityTier: "STD", PricePerUnit: 20, CapacityPerTick: 500}}
	mc := &mockActionClient{suppliers: suppliers, nowMs: 10000}
	gs := game.New("alpha", 100000, suppliers)
	gs.ApplyGameState(&client.GameStateInfo{
		Phase: "AUCTION",
		AuctionSettings: &client.AuctionSettings{
			StartingBalance:      100000,
			RoundDurationSeconds: 10,
			BidCooldownMs:        500,
			MaxStoresPerTeam:     2,
			MinBid:               100,
			MaxBid:               100000,
		},
		Stores: []client.StoreSummary{{Id: 1, Name: "S1", Rating: 3.0}},
		Zones:  []client.ZoneSummary{{Id: 1, Name: "Z1", Population: 300, StoreIds: []int64{1}}},
	})
	gs.ApplyStoreDetail(&client.StoreDetail{Id: 1, Name: "S1", ShelfCapacity: 200})

	// Round ends in 5000ms => outside snipe window => should hold fire!
	gs.Apply(client.Event{Auction: &client.AuctionEvent{
		RoundId: 1, StoreName: "S1", ShelfCapacity: 200, CurrentHighBid: 0, EndsAtEpochMs: 15000, Status: "OPEN",
	}})
	strat := NewExact(gp, DefaultExactParams(), OpponentPriors{}, mc, gs)
	strat.OnTick(context.Background())
	if len(mc.bids) != 0 {
		t.Fatalf("expected bot to hold fire outside snipe window, got %v", mc.bids)
	}

	// Advance clock to 400ms before close => inside snipe window => should bid!
	mc.nowMs = 14600
	strat.OnTick(context.Background())
	if len(mc.bids) != 1 {
		t.Fatalf("expected 1 snipe bid inside window, got %d", len(mc.bids))
	}
}

func TestSequentialAuctionSkipsWeakStoreWhenQuietAndBidsTopStore(t *testing.T) {
	gp := DefaultExprConfig().Game
	suppliers := []client.Supplier{{Id: 1, ProductCategory: "SPICE", QualityTier: "STD", PricePerUnit: 20, CapacityPerTick: 500}}
	mc := &mockActionClient{suppliers: suppliers, nowMs: 14600}
	gs := game.New("alpha", 100000, suppliers)

	// Surplus map: 10 stores for 2 teams (maxStores=2 => 4 total team slots < 10 stores).
	// Store 1 is weak (pop=50, cap=40), Stores 2..10 are strong (pop=400..800, cap=300).
	var stores []client.StoreSummary
	var zones []client.ZoneSummary
	for i := int64(1); i <= 10; i++ {
		name := "Strong-" + string(rune('A'+i-1))
		pop := int(300 + i*50)
		if i == 1 {
			name = "Weak-1"
			pop = 50
		}
		stores = append(stores, client.StoreSummary{Id: i, Name: name, Rating: 3.0})
		zones = append(zones, client.ZoneSummary{Id: i, Name: "Z-" + name, Population: pop, StoreIds: []int64{i}})
	}
	gs.ApplyGameState(&client.GameStateInfo{
		Phase:            "AUCTION",
		TeamDisplayNames: map[string]string{"alpha": "Alpha", "beta": "Beta"},
		AuctionSettings: &client.AuctionSettings{
			StartingBalance:      100000,
			RoundDurationSeconds: 10,
			BidCooldownMs:        500,
			MaxStoresPerTeam:     2,
			MinBid:               1,
			MaxBid:               100000,
		},
		Stores: stores,
		Zones:  zones,
	})
	for i := int64(1); i <= 10; i++ {
		cap := 300
		if i == 1 {
			cap = 40
		}
		gs.ApplyStoreDetail(&client.StoreDetail{Id: i, Name: stores[i-1].Name, ShelfCapacity: cap})
	}

	strat := NewExact(gp, DefaultExactParams(), OpponentPriors{}, mc, gs)

	// Round 1: Weak-1 opens with CurrentHighBid == 0 inside snipe window => must PASS!
	gs.Apply(client.Event{Auction: &client.AuctionEvent{
		RoundId: 1, StoreName: "Weak-1", ShelfCapacity: 40, CurrentHighBid: 0, EndsAtEpochMs: 15000, Status: "OPEN",
	}})
	strat.OnTick(context.Background())
	if len(mc.bids) != 0 {
		t.Fatalf("expected bot to pass on weak early store even at highBid=0, got bids=%v", mc.bids)
	}

	// Close Round 1 unbid, open Round 2 with the best store (Strong-J, id=10) => must BID!
	gs.Apply(client.Event{Auction: &client.AuctionEvent{
		RoundId: 1, StoreName: "Weak-1", Status: "CLOSED", WinOutcome: "NO_BIDS",
	}})
	gs.Apply(client.Event{Auction: &client.AuctionEvent{
		RoundId: 2, StoreName: "Strong-J", ShelfCapacity: 300, CurrentHighBid: 0, EndsAtEpochMs: 15000, Status: "OPEN",
	}})
	strat.OnTick(context.Background())
	if len(mc.bids) != 1 || mc.bids[0].RoundId != 2 {
		t.Fatalf("expected bot to bid on top-tier store Strong-J, got bids=%v", mc.bids)
	}
}
