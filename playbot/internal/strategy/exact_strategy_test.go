package strategy

import (
	"context"
	"errors"
	"math"
	"testing"

	"github.com/hackathon/playbot/internal/client"
	"github.com/hackathon/playbot/internal/game"
)

type mockActionClient struct {
	bids          []client.BidRequest
	contracts     []client.ContractRequest
	cancels       []int64
	pricings      []client.PricingRequest
	suppliers     []client.Supplier
	nowMs         int64
	submitErr     error
	submitAttempt int
}

func (m *mockActionClient) PlaceBid(_ context.Context, roundId, amount int64) error {
	m.bids = append(m.bids, client.BidRequest{RoundId: roundId, Amount: amount})
	return nil
}
func (m *mockActionClient) SubmitContract(_ context.Context, req client.ContractRequest) error {
	m.submitAttempt++
	if m.submitErr != nil {
		return m.submitErr
	}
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
func (m *mockActionClient) RTTJitterMs() int64                         { return 0 }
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

func TestMPCTightShelfClearsRoomBeforeIncomingDelivery(t *testing.T) {
	gp := DefaultExprConfig().Game
	gp.PlayingTicks = 100
	suppliers := []client.Supplier{{Id: 1, ProductCategory: "SPICE", QualityTier: "STD", PricePerUnit: 20, CapacityPerTick: 500}}
	mc := &mockActionClient{suppliers: suppliers, nowMs: 10000}
	gs := game.New("alpha", 100000, suppliers)
	gs.Apply(client.Event{Tick: &client.TickEvent{Tick: 10, Phase: "PLAYING"}})
	gs.Apply(client.Event{ZoneStats: &client.ZoneStatsEvent{Zones: []client.ZoneStat{{
		ZoneId: 1, ZoneName: "Z1", Population: 100,
		Stores: []client.StoreStat{{StoreId: 1, StoreName: "S1", Rating: 3.0, OwnerTeam: "alpha"}},
	}}}})
	// ShelfCapacity=50, UsedShelfSpace=50, and a large active contract delivers 45/tick on ticks 11..18.
	// Single-step A2 prices around (60+20)/2 = 40 (selling ~50 units or fewer); if it leaves stock on shelf,
	// next tick's 45-unit delivery overflows!
	// Compare MPC price with incoming 45/tick delivery vs 0 incoming delivery:
	// with 45/tick incoming, MPC must price strictly lower (sell more) to avoid t+2 shelf overflow.
	st := int64(5)
	gs.Apply(client.Event{Market: &client.MarketEvent{Stores: []client.StoreState{{
		StoreId: 1, StoreName: "S1", Rating: 3.0, ShelfCapacity: 50, UsedShelfSpace: 50,
	}}}})
	gs.Apply(client.Event{Contracts: &client.ContractsEvent{Contracts: []client.ContractState{{
		ContractId: 1, SupplierId: 1, StoreId: 1, QuantityPerTick: 45, OfferedPrice: 20,
		DurationTicks: 20, StartTick: &st, EndTick: 25, Status: "ACTIVE",
	}}}})

	strat := NewExact(gp, DefaultExactParams(), OpponentPriors{}, mc, gs)
	snap := gs.Snapshot()
	zones := buildStoreZoneContexts(snap, 1, 3.0, gp, strat.opp)
	planWithDeliv := strat.solveStoreMPC(snap, snap.MyStores[0], zones, 90, 60.0, 20.0, 22.0, gp)
	if !planWithDeliv.Valid {
		t.Fatalf("expected valid MPC plan with incoming delivery")
	}
	if planWithDeliv.BestOrderQty > 10 {
		t.Fatalf("expected low/zero new order qty when 45/50 shelf already filled by active contract, got %d", planWithDeliv.BestOrderQty)
	}

	// Now remove active deliveries and prevent new orders (supply cliff): MPC should price higher to conserve stock!
	gs.Apply(client.Event{Contracts: &client.ContractsEvent{Contracts: nil}})
	strat.contractLimitHit = true
	snapNoDeliv := gs.Snapshot()
	planCliff := strat.solveStoreMPC(snapNoDeliv, snapNoDeliv.MyStores[0], zones, 5, 60.0, 20.0, 22.0, gp)
	if !planCliff.Valid {
		t.Fatalf("expected valid MPC plan on supply cliff")
	}
	if planWithDeliv.BestPrice >= planCliff.BestPrice {
		t.Fatalf("expected MPC to price lower with incoming shelf-filling delivery (%d) than on supply cliff (%d)",
			planWithDeliv.BestPrice, planCliff.BestPrice)
	}
}

func TestO2RemainingRivalCashCapsAuctionBid(t *testing.T) {
	gp := DefaultExprConfig().Game
	suppliers := []client.Supplier{{Id: 1, ProductCategory: "SPICE", QualityTier: "STD", PricePerUnit: 20, CapacityPerTick: 500}}
	mc := &mockActionClient{suppliers: suppliers, nowMs: 14700} // lastShot (msLeft=300 <= cooldown+rtt+120)
	gs := game.New("alpha", 100000, suppliers)

	gs.ApplyGameState(&client.GameStateInfo{
		Phase:            "AUCTION",
		TeamDisplayNames: map[string]string{"alpha": "Alpha", "beta": "Beta", "gamma": "Gamma"},
		AuctionSettings: &client.AuctionSettings{
			StartingBalance:      100000,
			RoundDurationSeconds: 10,
			BidCooldownMs:        500,
			MaxStoresPerTeam:     2,
			MinBid:               100,
			MaxBid:               100000,
		},
		Stores: []client.StoreSummary{
			{Id: 1, Name: "S1", Rating: 3.0, Owner: "beta"},
			{Id: 2, Name: "S2", Rating: 3.0, Owner: "gamma"},
			{Id: 3, Name: "S3", Rating: 3.0, Owner: "gamma"},
			{Id: 4, Name: "S4", Rating: 3.0},
		},
		Zones: []client.ZoneSummary{{Id: 1, Name: "Z1", Population: 600, StoreIds: []int64{1, 2, 3, 4}}},
	})
	for i := int64(1); i <= 4; i++ {
		gs.ApplyStoreDetail(&client.StoreDetail{Id: i, Name: "S" + string(rune('0'+i)), ShelfCapacity: 300})
	}
	// Beta spent 85,000 on S1 (15,000 cash left, 1 slot left).
	// Gamma spent 20,000 on S2 and 20,000 on S3 (2 stores => capped out!).
	gs.Apply(client.Event{Auction: &client.AuctionEvent{RoundId: 1, StoreName: "S1", CurrentLeader: "beta", CurrentHighBid: 85000, Status: "CLOSED", WinOutcome: "HIGH_BIDDER"}})
	gs.Apply(client.Event{Auction: &client.AuctionEvent{RoundId: 2, StoreName: "S2", CurrentLeader: "gamma", CurrentHighBid: 20000, Status: "CLOSED", WinOutcome: "HIGH_BIDDER"}})
	gs.Apply(client.Event{Auction: &client.AuctionEvent{RoundId: 3, StoreName: "S3", CurrentLeader: "gamma", CurrentHighBid: 20000, Status: "CLOSED", WinOutcome: "HIGH_BIDDER"}})
	// Round 4 opens for S4 with beta leading at 10,000.
	gs.Apply(client.Event{Auction: &client.AuctionEvent{
		RoundId: 4, StoreName: "S4", ShelfCapacity: 300, CurrentLeader: "beta", CurrentHighBid: 10000, EndsAtEpochMs: 15000, Status: "OPEN",
	}})

	strat := NewExact(gp, DefaultExactParams(), OpponentPriors{}, mc, gs)
	strat.OnTick(context.Background())

	remBeta, ok := strat.opp.RivalRemainingCash(gs.Snapshot(), "beta")
	if !ok || remBeta != 15000 {
		t.Fatalf("RivalRemainingCash(beta) = %d (%v), want 15000 (true)", remBeta, ok)
	}
	if len(mc.bids) != 1 {
		t.Fatalf("expected 1 bid on S4, got %d", len(mc.bids))
	}
	// Because beta only has 15,000 remaining cash and gamma is capped at 2 stores,
	// our bid must be capped at <= 15,001 instead of jumping to ~60,000+!
	if mc.bids[0].Amount > 15001 || mc.bids[0].Amount <= 10000 {
		t.Fatalf("expected O2 cash-capped bid in (10000, 15001], got %d", mc.bids[0].Amount)
	}
}

func TestO2RivalAggressionScalesSnipeBid(t *testing.T) {
	runBidWithAgg := func(agg float64) int64 {
		gp := DefaultExprConfig().Game
		suppliers := []client.Supplier{{Id: 1, ProductCategory: "SPICE", QualityTier: "STD", PricePerUnit: 20, CapacityPerTick: 500}}
		mc := &mockActionClient{suppliers: suppliers, nowMs: 14350} // inside snipe window (690ms), not lastShot (570ms)
		gs := game.New("alpha", 100000, suppliers)
		gs.ApplyGameState(&client.GameStateInfo{
			Phase:            "AUCTION",
			TeamDisplayNames: map[string]string{"alpha": "Alpha", "beta": "Beta"},
			AuctionSettings: &client.AuctionSettings{
				StartingBalance:      100000,
				RoundDurationSeconds: 10,
				BidCooldownMs:        500,
				MaxStoresPerTeam:     2,
				MinBid:               100,
				MaxBid:               100000,
			},
			Stores: []client.StoreSummary{
				{Id: 1, Name: "S1", Rating: 3.0},
				{Id: 2, Name: "S2", Rating: 3.0},
				{Id: 3, Name: "S3", Rating: 3.0},
				{Id: 4, Name: "S4", Rating: 3.0},
				{Id: 5, Name: "S5", Rating: 3.0},
				{Id: 6, Name: "S6", Rating: 3.0},
			},
			Zones: []client.ZoneSummary{{Id: 1, Name: "Z1", Population: 500, StoreIds: []int64{1, 2, 3, 4, 5, 6}}},
		})
		for i := int64(1); i <= 6; i++ {
			cap := 100
			if i == 1 {
				cap = 300 // S1 is top-tier so selectivity gate passes it
			}
			gs.ApplyStoreDetail(&client.StoreDetail{Id: i, Name: "S" + string(rune('0'+i)), ShelfCapacity: cap})
		}
		gs.Apply(client.Event{Auction: &client.AuctionEvent{
			RoundId: 1, StoreName: "S1", ShelfCapacity: 300, CurrentLeader: "beta", CurrentHighBid: 10000, EndsAtEpochMs: 15000, Status: "OPEN",
		}})

		priors := OpponentPriors{RivalAggression: map[string]float64{"beta": agg}}
		strat := NewExact(gp, DefaultExactParams(), priors, mc, gs)
		strat.OnTick(context.Background())
		if len(mc.bids) != 1 {
			t.Fatalf("agg=%.2f: expected 1 bid, got %d", agg, len(mc.bids))
		}
		return mc.bids[0].Amount
	}

	bidPassive := runBidWithAgg(0.4)
	bidWhale := runBidWithAgg(1.8)
	if bidWhale <= bidPassive {
		t.Fatalf("expected higher snipe bid against aggressive whale (%.0d) than passive rival (%.0d)", bidWhale, bidPassive)
	}
}

func TestMidGameOverflowGuardDoesNotCancelLongContractOnTransientSpike(t *testing.T) {
	gp := DefaultExprConfig().Game
	gp.PlayingTicks = 500
	suppliers := []client.Supplier{{Id: 1, ProductCategory: "SPICE", QualityTier: "STD", PricePerUnit: 20, CapacityPerTick: 500}}
	mc := &mockActionClient{suppliers: suppliers, nowMs: 10000}
	gs := game.New("alpha", 100000, suppliers)
	gs.Apply(client.Event{Tick: &client.TickEvent{Tick: 20, Phase: "PLAYING"}})
	gs.Apply(client.Event{ZoneStats: &client.ZoneStatsEvent{Zones: []client.ZoneStat{{
		ZoneId: 1, ZoneName: "Z1", Population: 200,
		Stores: []client.StoreStat{{StoreId: 1, StoreName: "S1", Rating: 3.0, OwnerTeam: "alpha"}},
	}}}})
	// ShelfCapacity=100, UsedShelfSpace=95 (1-tick transient spike!), active contract delivers 40/tick for 18 more ticks.
	// Cancelling burns 20% * 20 * 40 * 18 = 2,880, while 1-tick transient overflow is only 35 * 20 = 700 (chronic=0).
	// Must NOT cancel!
	st := int64(18)
	gs.Apply(client.Event{Market: &client.MarketEvent{Stores: []client.StoreState{{
		StoreId: 1, StoreName: "S1", Rating: 3.0, ShelfCapacity: 100, UsedShelfSpace: 95,
	}}}})
	gs.Apply(client.Event{Contracts: &client.ContractsEvent{Contracts: []client.ContractState{{
		ContractId: 101, SupplierId: 1, StoreId: 1, QuantityPerTick: 40, OfferedPrice: 20,
		DurationTicks: 20, StartTick: &st, EndTick: 38, Status: "ACTIVE",
	}}}})

	strat := NewExact(gp, DefaultExactParams(), OpponentPriors{}, mc, gs)
	strat.OnTick(context.Background())

	if len(mc.cancels) != 0 {
		t.Fatalf("expected 0 cancels on 1-tick transient shelf spike, got cancels=%v", mc.cancels)
	}
}

func TestInsufficientBalanceStopsRetryStorm(t *testing.T) {
	gp := DefaultExprConfig().Game
	gp.PlayingTicks = 500
	// 6 suppliers with free capacity, all returning Insufficient balance.
	var suppliers []client.Supplier
	for i := int64(1); i <= 6; i++ {
		suppliers = append(suppliers, client.Supplier{Id: i, ProductCategory: "SPICE", QualityTier: "STD", PricePerUnit: 18 + i, CapacityPerTick: 500})
	}
	mc := &mockActionClient{
		suppliers: suppliers,
		nowMs:     10000,
		submitErr: errors.New("Insufficient balance: need 50000"),
	}
	gs := game.New("alpha", 100000, suppliers)
	gs.Apply(client.Event{Tick: &client.TickEvent{Tick: 20, Phase: "PLAYING"}})
	gs.Apply(client.Event{ZoneStats: &client.ZoneStatsEvent{Zones: []client.ZoneStat{{
		ZoneId: 1, ZoneName: "Z1", Population: 300,
		Stores: []client.StoreStat{{StoreId: 1, StoreName: "S1", Rating: 3.0, OwnerTeam: "alpha"}},
	}}}})
	gs.Apply(client.Event{Market: &client.MarketEvent{Stores: []client.StoreState{{
		StoreId: 1, StoreName: "S1", Rating: 3.0, ShelfCapacity: 200, UsedShelfSpace: 0,
	}}}})

	strat := NewExact(gp, DefaultExactParams(), OpponentPriors{}, mc, gs)
	strat.OnTick(context.Background())

	if mc.submitAttempt > 2 {
		t.Fatalf("expected at most 2 SubmitContract attempts on Insufficient balance, got %d", mc.submitAttempt)
	}
}

func TestPredictiveAntiSnipePreemptsSilentTopOutpostAndLearnsSnipes(t *testing.T) {
	buildCrowdedWorld := func() (*game.State, *mockActionClient, GameParams) {
		gp := DefaultExprConfig().Game
		gp.PlayingTicks = 100
		suppliers := []client.Supplier{{Id: 1, ProductCategory: "SPICE", QualityTier: "STD", PricePerUnit: 20, CapacityPerTick: 2000}}
		mc := &mockActionClient{suppliers: suppliers, nowMs: 14600} // msLeft = 400ms
		gs := game.New("alpha", 100000, suppliers)

		teamNames := map[string]string{"alpha": "Alpha"}
		for i := 1; i <= 10; i++ {
			k := "rival" + string(rune('A'+i-1))
			teamNames[k] = k
		}
		var stores []client.StoreSummary
		var zones []client.ZoneSummary
		for i := int64(1); i <= 16; i++ {
			name := "Outpost-" + string(rune('A'+i-1))
			stores = append(stores, client.StoreSummary{Id: i, Name: name, Rating: 3.0})
			zones = append(zones, client.ZoneSummary{Id: i, Name: "Z-" + name, Population: int(200 + i*50), StoreIds: []int64{i}})
		}
		gs.ApplyGameState(&client.GameStateInfo{
			Phase:            "AUCTION",
			TeamDisplayNames: teamNames,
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
		for i := int64(1); i <= 16; i++ {
			gs.ApplyStoreDetail(&client.StoreDetail{Id: i, Name: stores[i-1].Name, ShelfCapacity: 300})
		}
		return gs, mc, gp
	}

	// 1. Silent Round on the #1 best store (Outpost-P, id=16) with 10 solvent rivals:
	//    Must NOT bid defenseless minBid=1; must place a predictive anti-snipe wall >= 15,000!
	gs1, mc1, gp1 := buildCrowdedWorld()
	strat1 := NewExact(gp1, DefaultExactParams(), OpponentPriors{}, mc1, gs1)
	mc1.nowMs = 14600
	gs1.Apply(client.Event{Auction: &client.AuctionEvent{
		RoundId: 1, StoreName: "Outpost-P", ShelfCapacity: 300, CurrentHighBid: 0, EndsAtEpochMs: 15000, Status: "OPEN",
	}})
	strat1.OnTick(context.Background())
	if len(mc1.bids) != 1 {
		t.Fatalf("expected 1 predictive anti-snipe bid at msLeft=400ms, got %d", len(mc1.bids))
	}
	coldBid := mc1.bids[0].Amount
	if coldBid < 15000 {
		t.Fatalf("expected substantial predictive anti-snipe bid on #1 store with 10 solvent rivals, got %d", coldBid)
	}

	// 2. Online learning: after observing 2 heavy late snipes (earlyHigh=0 -> finalBid=55,000),
	//    predicted snipe & pre-emptive bid on the next #1 store must adapt UPWARD!
	gs2, mc2, gp2 := buildCrowdedWorld()
	strat2 := NewExact(gp2, DefaultExactParams(), OpponentPriors{}, mc2, gs2)
	for r := int64(1); r <= 2; r++ {
		sName := "Outpost-" + string(rune('A'+r-1))
		// Observe early round at msLeft=4000ms with highBid=0.
		mc2.nowMs = 11000
		gs2.Apply(client.Event{Auction: &client.AuctionEvent{
			RoundId: r, StoreName: sName, ShelfCapacity: 300, CurrentHighBid: 0, EndsAtEpochMs: 15000, Status: "OPEN",
		}})
		strat2.OnTick(context.Background())
		// Round closes with a late 55,000 sniper strike!
		gs2.Apply(client.Event{Auction: &client.AuctionEvent{
			RoundId: r, StoreName: sName, CurrentLeader: "rival" + string(rune('A'+r-1)), CurrentHighBid: 55000,
			Status: "CLOSED", WinOutcome: "HIGH_BIDDER",
		}})
	}
	mc2.nowMs = 14600
	gs2.Apply(client.Event{Auction: &client.AuctionEvent{
		RoundId: 3, StoreName: "Outpost-P", ShelfCapacity: 300, CurrentHighBid: 0, EndsAtEpochMs: 15000, Status: "OPEN",
	}})
	strat2.OnTick(context.Background())
	if len(mc2.bids) != 1 {
		t.Fatalf("expected 1 adapted anti-snipe bid, got %d", len(mc2.bids))
	}
	if mc2.bids[0].Amount <= coldBid {
		t.Fatalf("expected online-adapted anti-snipe bid (%d) > cold prior bid (%d) after 55k snipes", mc2.bids[0].Amount, coldBid)
	}

	// 3. Zero solvent rivals remaining -> must NOT waste cash; bids exact minBid=1!
	gs3, mc3, gp3 := buildCrowdedWorld()
	// Mark all 10 rivals as having spent 100,000 (0 cash left).
	for i := 1; i <= 10; i++ {
		rName := "rival" + string(rune('A'+i-1))
		gs3.Apply(client.Event{Auction: &client.AuctionEvent{
			RoundId: int64(100 + i), StoreName: "Closed-" + rName, CurrentLeader: rName, CurrentHighBid: 100000,
			Status: "CLOSED", WinOutcome: "HIGH_BIDDER",
		}})
	}
	strat3 := NewExact(gp3, DefaultExactParams(), OpponentPriors{}, mc3, gs3)
	mc3.nowMs = 14600
	gs3.Apply(client.Event{Auction: &client.AuctionEvent{
		RoundId: 200, StoreName: "Outpost-P", ShelfCapacity: 300, CurrentHighBid: 0, EndsAtEpochMs: 15000, Status: "OPEN",
	}})
	strat3.OnTick(context.Background())
	if len(mc3.bids) != 1 || mc3.bids[0].Amount != 1 {
		t.Fatalf("expected exact minBid=1 when 0 solvent rivals remain, got %+v", mc3.bids)
	}
}

func TestPredictiveAntiSnipeBeatsLastMillisecondSniper(t *testing.T) {
	// Simulate a realistic last-millisecond sniper (striking at msLeft=200ms with 32,000 on the #1 store)
	// against both baseline ExactStrategy (AntiSnipeAggression=-1) and predictive anti-snipe ExactStrategy (1.0).
	const sniperStrikeBid = int64(32000)

	runAgainstSniper := func(antiAgg float64) (ourBid int64, beatSniper bool) {
		gp := DefaultExprConfig().Game
		gp.PlayingTicks = 100
		suppliers := []client.Supplier{{Id: 1, ProductCategory: "SPICE", QualityTier: "STD", PricePerUnit: 20, CapacityPerTick: 2000}}
		mc := &mockActionClient{suppliers: suppliers, nowMs: 14600} // msLeft=400ms (lastShot before buzzer)
		gs := game.New("alpha", 100000, suppliers)

		teamNames := map[string]string{"alpha": "Alpha"}
		for i := 1; i <= 10; i++ {
			k := "sniper" + string(rune('A'+i-1))
			teamNames[k] = k
		}
		var stores []client.StoreSummary
		var zones []client.ZoneSummary
		for i := int64(1); i <= 16; i++ {
			name := "Outpost-" + string(rune('A'+i-1))
			stores = append(stores, client.StoreSummary{Id: i, Name: name, Rating: 3.0})
			zones = append(zones, client.ZoneSummary{Id: i, Name: "Z-" + name, Population: int(200 + i*50), StoreIds: []int64{i}})
		}
		gs.ApplyGameState(&client.GameStateInfo{
			Phase:            "AUCTION",
			TeamDisplayNames: teamNames,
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
		for i := int64(1); i <= 16; i++ {
			gs.ApplyStoreDetail(&client.StoreDetail{Id: i, Name: stores[i-1].Name, ShelfCapacity: 300})
		}

		params := DefaultExactParams()
		params.AntiSnipeAggression = antiAgg
		strat := NewExact(gp, params, OpponentPriors{}, mc, gs)
		gs.Apply(client.Event{Auction: &client.AuctionEvent{
			RoundId: 1, StoreName: "Outpost-P", ShelfCapacity: 300, CurrentHighBid: 0, EndsAtEpochMs: 15000, Status: "OPEN",
		}})
		strat.OnTick(context.Background())
		if len(mc.bids) != 1 {
			t.Fatalf("antiAgg=%.1f: expected 1 bid, got %d", antiAgg, len(mc.bids))
		}
		return mc.bids[0].Amount, mc.bids[0].Amount > sniperStrikeBid
	}

	baseBid, baseWon := runAgainstSniper(-1)
	antiBid, antiWon := runAgainstSniper(1.0)
	if baseWon {
		t.Fatalf("expected baseline (bid=%d) to lose to 32k last-ms sniper", baseBid)
	}
	if !antiWon {
		t.Fatalf("expected predictive anti-snipe (bid=%d) to beat 32k last-ms sniper (baseline bid=%d)", antiBid, baseBid)
	}
}

func TestSecondStoreWorkingCapitalCappedAt35PercentAndQueuedBreakEven(t *testing.T) {
	gp := DefaultExprConfig().Game
	gp.PlayingTicks = 100
	// High wholesale=90 -> raw 2-store working cap would easily exceed 100,000 without the 35% cap!
	queued := int64(2000)
	suppliers := []client.Supplier{
		{Id: 1, Name: "Jammed", ProductCategory: "SPICE", QualityTier: "STD", PricePerUnit: 88, CapacityPerTick: 2000, UsedCapacity: 0, QueuedQuantity: &queued},
		{Id: 2, Name: "Open", ProductCategory: "SPICE", QualityTier: "STD", PricePerUnit: 90, CapacityPerTick: 2000, UsedCapacity: 0},
	}
	mc := &mockActionClient{suppliers: suppliers, nowMs: 14600}
	gs := game.New("alpha", 65000, suppliers)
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
		Stores: []client.StoreSummary{
			{Id: 1, Name: "S1", Rating: 3.0, Owner: "alpha"},
			{Id: 2, Name: "S2", Rating: 3.0},
		},
		Zones: []client.ZoneSummary{
			{Id: 1, Name: "Z1", Population: 1000, StoreIds: []int64{1}},
			{Id: 2, Name: "Z2", Population: 1000, StoreIds: []int64{2}},
		},
	})
	gs.ApplyStoreDetail(&client.StoreDetail{Id: 1, Name: "S1", ShelfCapacity: 300})
	gs.ApplyStoreDetail(&client.StoreDetail{Id: 2, Name: "S2", ShelfCapacity: 300})

	strat := NewExact(gp, DefaultExactParams(), OpponentPriors{}, mc, gs)
	wc := strat.requiredWorkingCapital(gs.Snapshot(), []int64{1}, 2, 300, false)
	if wc != 35000 {
		t.Fatalf("expected 2nd-store working capital to be capped at 35000 (35%% of 100000), got %d", wc)
	}

	// Verify QueuedQuantity shifts Pass 1 away from Jammed Sup 1 to Open Sup 2, and viable QUEUED contract
	// is NOT prematurely cancelled at age=2 when dMaxDeliv*estRetail >= 0.80*dur*offeredPrice!
	gsPlay := game.New("alpha", 80000, suppliers)
	gsPlay.Apply(client.Event{Tick: &client.TickEvent{Tick: 12, Phase: "PLAYING"}})
	gsPlay.Apply(client.Event{ZoneStats: &client.ZoneStatsEvent{Zones: []client.ZoneStat{{
		ZoneId: 1, ZoneName: "Z1", Population: 400,
		Stores: []client.StoreStat{{StoreId: 1, StoreName: "S1", Rating: 3.0, OwnerTeam: "alpha"}},
	}}}})
	gsPlay.Apply(client.Event{Market: &client.MarketEvent{Stores: []client.StoreState{{
		StoreId: 1, StoreName: "S1", Rating: 3.0, ShelfCapacity: 200, UsedShelfSpace: 0,
	}}}})
	// Submitted tick 10, dur=8, endTick=18 => at tick 12: age=2, dMaxDeliv=5 deliveries left (5*180=900 >> 0.8*8*88=563)!
	gsPlay.Apply(client.Event{Contracts: &client.ContractsEvent{Contracts: []client.ContractState{{
		ContractId: 901, SupplierId: 1, StoreId: 1, QuantityPerTick: 50, OfferedPrice: 88,
		DurationTicks: 8, StartTick: nil, EndTick: 18, Status: "QUEUED",
	}}}})

	mcPlay := &mockActionClient{suppliers: suppliers, nowMs: 10000}
	stratPlay := NewExact(gp, DefaultExactParams(), OpponentPriors{}, mcPlay, gsPlay)
	stratPlay.OnTick(context.Background())

	if len(mcPlay.cancels) != 0 {
		t.Fatalf("expected viable QUEUED contract (5 deliveries left) NOT to be prematurely cancelled, got %v", mcPlay.cancels)
	}
	for _, c := range mcPlay.contracts {
		if c.SupplierId == 1 {
			t.Fatalf("expected QueuedQuantity-jammed Supplier 1 to be skipped in favor of open Supplier 2, got %+v", c)
		}
	}

	// Verify unbounded continuation when game runs past configured PlayingTicks=100 (e.g. tick 105).
	if effT := stratPlay.effectivePlayingTicks(105); effT <= 105 {
		t.Fatalf("expected effectivePlayingTicks(105) > 105 so bot never freezes past configured horizon, got %d", effT)
	}
}

func TestAntiPriceWarFloorResistsKamikazeUndercutterAndSpoofer(t *testing.T) {
	gp := DefaultExprConfig().Game
	gp.PlayingTicks = 100
	suppliers := []client.Supplier{{Id: 1, ProductCategory: "SPICE", QualityTier: "STD", PricePerUnit: 20, CapacityPerTick: 500}}
	mc := &mockActionClient{suppliers: suppliers, nowMs: 10000}
	gs := game.New("alpha", 100000, suppliers)
	gs.ApplyGameState(&client.GameStateInfo{
		Phase: "PLAYING",
		Stores: []client.StoreSummary{
			{Id: 1, Name: "S1", Rating: 3.0, Owner: "alpha"},
			{Id: 2, Name: "Kamikaze", Rating: 3.0, Owner: "rival", Pricing: []client.StorePrice{{ProductCategory: "SPICE", QualityTier: "STD", Price: 1}}},
		},
		Zones: []client.ZoneSummary{{Id: 1, Name: "Z1", Population: 300, StoreIds: []int64{1, 2}}},
	})
	gs.Apply(client.Event{Tick: &client.TickEvent{Tick: 10, Phase: "PLAYING"}})
	gs.Apply(client.Event{ZoneStats: &client.ZoneStatsEvent{Zones: []client.ZoneStat{{
		ZoneId: 1, ZoneName: "Z1", Population: 300,
		Stores: []client.StoreStat{
			{StoreId: 1, StoreName: "S1", Rating: 3.0, OwnerTeam: "alpha"},
			{StoreId: 2, StoreName: "Kamikaze", Rating: 3.0, OwnerTeam: "rival"},
		},
	}}}})
	gs.Apply(client.Event{Market: &client.MarketEvent{Stores: []client.StoreState{{
		StoreId: 1, StoreName: "S1", Rating: 3.0, ShelfCapacity: 250, UsedShelfSpace: 100,
	}}}})

	strat := NewExact(gp, DefaultExactParams(), OpponentPriors{}, mc, gs)
	strat.OnTick(context.Background())

	if len(mc.pricings) == 0 {
		t.Fatalf("expected pricing update")
	}
	gotP := mc.pricings[len(mc.pricings)-1].Price
	// Effective wholesale cost is >= 22; bot must NEVER follow a price=1 kamikaze below profitable margin!
	if gotP < 26 {
		t.Fatalf("expected anti-price-war floor to hold price >= 26 against kamikaze price=1, got %d", gotP)
	}
}

func TestSequentialAuctionHailMaryWithTinyMsLeft(t *testing.T) {
	gp := DefaultExprConfig().Game
	suppliers := []client.Supplier{{Id: 1, ProductCategory: "SPICE", QualityTier: "STD", PricePerUnit: 20, CapacityPerTick: 500}}
	// msLeft = 30ms (previously aborted by msLeft < rtt+120), CanBidNow = true -> must fire hail-mary bid!
	mc := &mockActionClient{suppliers: suppliers, nowMs: 14970}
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
	gs.Apply(client.Event{Auction: &client.AuctionEvent{
		RoundId: 1, StoreName: "S1", ShelfCapacity: 200, CurrentLeader: "beta", CurrentHighBid: 10000, EndsAtEpochMs: 15000, Status: "OPEN",
	}})

	strat := NewExact(gp, DefaultExactParams(), OpponentPriors{}, mc, gs)
	strat.OnTick(context.Background())
	if len(mc.bids) != 1 {
		t.Fatalf("expected 1 hail-mary bid at msLeft=30ms, got %d", len(mc.bids))
	}
	if mc.bids[0].Amount <= 10000 {
		t.Fatalf("expected hail-mary bid > 10000, got %d", mc.bids[0].Amount)
	}
}

func TestSkewAwareMultiSlotReservation(t *testing.T) {
	gp := DefaultExprConfig().Game
	suppliers := []client.Supplier{{Id: 1, ProductCategory: "SPICE", QualityTier: "STD", PricePerUnit: 20, CapacityPerTick: 500}}
	mc := &mockActionClient{suppliers: suppliers, nowMs: 14700} // lastShot
	gs := game.New("alpha", 100000, suppliers)

	var stores []client.StoreSummary
	var zones []client.ZoneSummary
	for i := int64(1); i <= 10; i++ {
		name := "S" + string(rune('A'+i-1))
		stores = append(stores, client.StoreSummary{Id: i, Name: name, Rating: 3.0})
		pop := 500
		if i == 1 {
			pop = 1200 // Skewed crown jewel SA!
		}
		zones = append(zones, client.ZoneSummary{Id: i, Name: "Z-" + name, Population: pop, StoreIds: []int64{i}})
	}
	gs.ApplyGameState(&client.GameStateInfo{
		Phase:            "AUCTION",
		TeamDisplayNames: map[string]string{"alpha": "Alpha", "beta": "Beta", "gamma": "Gamma"},
		AuctionSettings: &client.AuctionSettings{
			StartingBalance:      100000,
			RoundDurationSeconds: 10,
			BidCooldownMs:        500,
			MaxStoresPerTeam:     2,
			MinBid:               100,
			MaxBid:               100000,
		},
		Stores: stores,
		Zones:  zones,
	})
	for i := int64(1); i <= 10; i++ {
		cap := 300
		if i == 1 {
			cap = 600
		}
		gs.ApplyStoreDetail(&client.StoreDetail{Id: i, Name: stores[i-1].Name, ShelfCapacity: cap})
	}

	// On balanced Store SB (non-crown-jewel), rival bid 58,000 must be passed to preserve Store #2 budget.
	gs.Apply(client.Event{Auction: &client.AuctionEvent{
		RoundId: 1, StoreName: "SB", ShelfCapacity: 300, CurrentLeader: "beta", CurrentHighBid: 58000, EndsAtEpochMs: 15000, Status: "OPEN",
	}})
	strat := NewExact(gp, DefaultExactParams(), OpponentPriors{}, mc, gs)
	strat.OnTick(context.Background())
	if len(mc.bids) != 0 {
		t.Fatalf("expected bot to pass at 58,000 on non-crown-jewel SB, got bids=%v", mc.bids)
	}

	// On skewed crown jewel SA (candRank=0, skewRatio >= 1.45), bot unlocks up to 78% of auction budget
	// (~58.5k) and outbids 50,000!
	gs.Apply(client.Event{Auction: &client.AuctionEvent{
		RoundId: 1, StoreName: "SB", CurrentLeader: "beta", CurrentHighBid: 58000, Status: "CLOSED", WinOutcome: "HIGH_BIDDER",
	}})
	gs.Apply(client.Event{Auction: &client.AuctionEvent{
		RoundId: 2, StoreName: "SA", ShelfCapacity: 600, CurrentLeader: "beta", CurrentHighBid: 50000, EndsAtEpochMs: 15000, Status: "OPEN",
	}})
	strat.OnTick(context.Background())
	if len(mc.bids) != 1 || mc.bids[0].Amount <= 50000 {
		t.Fatalf("expected bot to outbid 50,000 on skewed crown jewel SA, got bids=%v", mc.bids)
	}
}
