package bidding

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/hackathon/sapibot/internal/client"
	"github.com/hackathon/sapibot/internal/valuation"
	"github.com/hackathon/sapibot/internal/world"
)

type recordedBid struct {
	roundID int64
	amount  int64
	at      time.Time
}

type fakePlacer struct {
	mu      sync.Mutex
	bids    []recordedBid
	handler func(roundID, amount int64) error
	bidCh   chan recordedBid
}

func newFakePlacer(handler func(roundID, amount int64) error) *fakePlacer {
	return &fakePlacer{
		handler: handler,
		bidCh:   make(chan recordedBid, 32),
	}
}

func (f *fakePlacer) PlaceBid(_ context.Context, roundID, amount int64) error {
	rec := recordedBid{roundID: roundID, amount: amount, at: time.Now()}
	f.mu.Lock()
	f.bids = append(f.bids, rec)
	fn := f.handler
	f.mu.Unlock()
	f.bidCh <- rec
	if fn != nil {
		return fn(roundID, amount)
	}
	return nil
}

func (f *fakePlacer) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.bids)
}

func makeLobbyTeams(n int) []client.LobbyTeam {
	teams := make([]client.LobbyTeam, n)
	if n > 0 {
		teams[0] = client.LobbyTeam{Name: "Team Alpha", Connected: true}
	}
	for i := 1; i < n; i++ {
		teams[i] = client.LobbyTeam{Name: fmt.Sprintf("Rival %d", i), Connected: true}
	}
	return teams
}

func buildTestWorld(balance int64, maxStores int, cooldownMs int64) *world.State {
	st := world.New(&client.TeamInfo{TeamName: "Team Alpha", Balance: balance})
	st.ApplyGameState(&client.GameState{
		Phase: client.PhaseAuction,
		AuctionSettings: client.AuctionSettings{
			StartingBalance:      balance,
			RoundDurationSeconds: 10,
			BidCooldownMs:        cooldownMs,
			MaxStoresPerTeam:     maxStores,
			MinBid:               1,
			MaxBid:               1000000,
		},
		LobbyTeams: makeLobbyTeams(8),
		Zones: []client.ZoneSummary{
			{ID: 1, Name: "Sandsong Ridge", Population: 450},
			{ID: 2, Name: "Flint Ridge", Population: 350},
			{ID: 3, Name: "Aloe Refuge", Population: 220},
		},
		Stores: []client.StoreSummary{
			{ID: 1, Name: "Malachite Salt Shop", Rating: 3.0},
			{ID: 2, Name: "Gazelle Supply Counter", Rating: 3.0},
			{ID: 3, Name: "Duneshade Trade Depot", Rating: 3.0},
			{ID: 4, Name: "Sandfire Exchange", Rating: 3.0},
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
				{Name: "Duneshade Trade Depot", ShelfCapacity: 220, Zones: []string{"Aloe Refuge"}},
				{Name: "Sandfire Exchange", ShelfCapacity: 440, Zones: []string{"Sandsong Ridge"}},
			},
		},
	})
	st.ApplySuppliers([]client.Supplier{
		{ID: 1, Name: "Sandfire", PricePerUnit: 18, CapacityPerTick: 600},
		{ID: 2, Name: "Mirage", PricePerUnit: 20, CapacityPerTick: 600},
		{ID: 3, Name: "Amber", PricePerUnit: 24, CapacityPerTick: 600},
	})
	return st
}

func TestBidderObservesOpensProportionalToProfitAndRebids(t *testing.T) {
	st := buildTestWorld(100000, 2, 15)
	est := valuation.NewEstimator(valuation.DefaultParams())
	placer := newFakePlacer(nil)

	b := New(Config{
		InitialObserveDelay: 80 * time.Millisecond,
		OpeningBidFraction:  0.20,
		RebidStepFraction:   0.15,
		CooldownBuffer:      2 * time.Millisecond,
		Selectivity:         -1,
	}, placer, st, est)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go b.Run(ctx)

	openedAt := time.Now()
	st.ApplyEvent(client.Event{
		Auction: &client.AuctionEvent{
			RoundID:        10,
			StoreName:      "Malachite Salt Shop",
			ShelfCapacity:  440,
			CurrentHighBid: 0,
			Status:         client.AuctionStatusOpen,
			ZoneNames:      []string{"Sandsong Ridge", "Flint Ridge"},
		},
	})
	b.Notify()

	// Must wait through InitialObserveDelay before opening.
	select {
	case early := <-placer.bidCh:
		t.Fatalf("expected observation delay before opening bid, got bid at %s: %+v", time.Since(openedAt), early)
	case <-time.After(45 * time.Millisecond):
	}

	// Opening bid with 7 active rivals should be ~20% of maxBid (far above 1!).
	var openBid recordedBid
	select {
	case openBid = <-placer.bidCh:
		if openBid.roundID != 10 || openBid.amount <= 1000 {
			t.Fatalf("expected profit-proportional opening bid (>1000), got %+v", openBid)
		}
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for opening bid")
	}

	// Rival outbids us at openBid + 5000 -> bidder MUST rebid with a meaningful step (> +1)!
	rivalBid := openBid.amount + 5000
	st.ApplyEvent(client.Event{
		Auction: &client.AuctionEvent{
			RoundID:        10,
			StoreName:      "Malachite Salt Shop",
			ShelfCapacity:  440,
			CurrentHighBid: rivalBid,
			CurrentLeader:  "Rival 1",
			Status:         client.AuctionStatusOpen,
			ZoneNames:      []string{"Sandsong Ridge", "Flint Ridge"},
		},
	})
	b.Notify()

	select {
	case rebid := <-placer.bidCh:
		if rebid.roundID != 10 || rebid.amount <= rivalBid+100 {
			t.Fatalf("expected meaningful geometric rebid (> %d), got %+v", rivalBid+100, rebid)
		}
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for rebid after being outbid")
	}

	// Rival bids above maxBid -> bidder must pass.
	st.ApplyEvent(client.Event{
		Auction: &client.AuctionEvent{
			RoundID:        10,
			StoreName:      "Malachite Salt Shop",
			ShelfCapacity:  440,
			CurrentHighBid: 95000,
			CurrentLeader:  "Rival 2",
			Status:         client.AuctionStatusOpen,
			ZoneNames:      []string{"Sandsong Ridge", "Flint Ridge"},
		},
	})
	b.Notify()

	select {
	case extra := <-placer.bidCh:
		t.Fatalf("expected pass above maxBid, but placed %+v", extra)
	case <-time.After(80 * time.Millisecond):
	}
}

func TestBidderOpensAtMinBidWhenZeroActiveCompetitorsRemain(t *testing.T) {
	// 2 teams total (Team Alpha + Rival 1), maxStores=1. Rival 1 already owns Gazelle -> 0 active rivals!
	st := world.New(&client.TeamInfo{TeamName: "Team Alpha", Balance: 100000})
	st.ApplyGameState(&client.GameState{
		Phase: client.PhaseAuction,
		AuctionSettings: client.AuctionSettings{
			StartingBalance:  100000,
			BidCooldownMs:    15,
			MaxStoresPerTeam: 1,
			MinBid:           1,
			MaxBid:           1000000,
		},
		LobbyTeams: makeLobbyTeams(2),
		Zones:      []client.ZoneSummary{{ID: 1, Name: "Sandsong Ridge", Population: 450}},
		Stores: []client.StoreSummary{
			{ID: 1, Name: "Gazelle Supply Counter", Rating: 3.0, Owner: "Rival 1"},
			{ID: 2, Name: "Malachite Salt Shop", Rating: 3.0},
		},
	})
	st.ApplyGameMap(&client.GameMapBundle{
		Data: &client.MapData{
			Zones: []client.MapZone{{Name: "Sandsong Ridge", Population: 450}},
			Stores: []client.MapStore{
				{Name: "Gazelle Supply Counter", ShelfCapacity: 440, Zones: []string{"Sandsong Ridge"}},
				{Name: "Malachite Salt Shop", ShelfCapacity: 440, Zones: []string{"Sandsong Ridge"}},
			},
		},
	})
	st.ApplySuppliers([]client.Supplier{{ID: 1, Name: "Sup", PricePerUnit: 20, CapacityPerTick: 1000}})

	est := valuation.NewEstimator(valuation.DefaultParams())
	placer := newFakePlacer(nil)

	b := New(Config{
		InitialObserveDelay: -1,
		OpeningBidFraction:  0.25,
		CooldownBuffer:      2 * time.Millisecond,
	}, placer, st, est)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go b.Run(ctx)

	st.ApplyEvent(client.Event{
		Auction: &client.AuctionEvent{
			RoundID:        5,
			StoreName:      "Malachite Salt Shop",
			ShelfCapacity:  440,
			CurrentHighBid: 0,
			Status:         client.AuctionStatusOpen,
			ZoneNames:      []string{"Sandsong Ridge"},
		},
	})
	b.Notify()

	select {
	case bid := <-placer.bidCh:
		if bid.amount != 1 {
			t.Fatalf("expected minBid=1 when 0 active competitors remain, got %+v", bid)
		}
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for bid")
	}
}

func TestBidderRecoversFromRateLimitAndBidTooLow(t *testing.T) {
	st := buildTestWorld(100000, 2, 15)
	est := valuation.NewEstimator(valuation.DefaultParams())

	attempt := 0
	placer := newFakePlacer(func(roundID, amount int64) error {
		attempt++
		switch attempt {
		case 1:
			return &client.APIError{
				StatusCode: http.StatusTooManyRequests,
				Code:       client.ErrCodeBidRateLimited,
				Message:    "Wait before bidding again",
				RetryAfter: 20 * time.Millisecond,
			}
		case 2:
			return &client.APIError{
				StatusCode: http.StatusBadRequest,
				Code:       client.ErrCodeBidTooLow,
				Message:    "Bid must exceed current high bid of 25000",
			}
		default:
			return nil
		}
	})

	b := New(Config{
		InitialObserveDelay: -1,
		CooldownBuffer:      2 * time.Millisecond,
	}, placer, st, est)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go b.Run(ctx)

	st.ApplyEvent(client.Event{
		Auction: &client.AuctionEvent{
			RoundID:        20,
			StoreName:      "Malachite Salt Shop",
			ShelfCapacity:  440,
			CurrentHighBid: 5000,
			CurrentLeader:  "Rival 1",
			Status:         client.AuctionStatusOpen,
			ZoneNames:      []string{"Sandsong Ridge", "Flint Ridge"},
		},
	})
	b.Notify()

	var bids []recordedBid
	deadline := time.After(2 * time.Second)
	for len(bids) < 3 {
		select {
		case bid := <-placer.bidCh:
			bids = append(bids, bid)
		case <-deadline:
			t.Fatalf("expected 3 attempts (429 -> BID_TOO_LOW -> success), got %d (%+v)", len(bids), bids)
		}
	}

	if bids[2].amount <= 25000 {
		t.Fatalf("expected 3rd bid to exceed parsed server high bid 25000, got %+v", bids[2])
	}
}

func TestZoneParallelReservesSlotsAndPrioritizesBestOutpost(t *testing.T) {
	st := buildTestWorld(100000, 1, 15)
	est := valuation.NewEstimator(valuation.DefaultParams())
	placer := newFakePlacer(nil)

	b := New(Config{
		InitialObserveDelay: -1,
		CooldownBuffer:      2 * time.Millisecond,
	}, placer, st, est)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go b.Run(ctx)

	st.ApplyEvent(client.Event{
		Auction: &client.AuctionEvent{
			RoundID:        1,
			StoreName:      "Duneshade Trade Depot",
			ShelfCapacity:  220,
			CurrentHighBid: 0,
			Status:         client.AuctionStatusOpen,
			ZoneNames:      []string{"Aloe Refuge"},
		},
	})
	st.ApplyEvent(client.Event{
		Auction: &client.AuctionEvent{
			RoundID:        2,
			StoreName:      "Malachite Salt Shop",
			ShelfCapacity:  440,
			CurrentHighBid: 0,
			Status:         client.AuctionStatusOpen,
			ZoneNames:      []string{"Sandsong Ridge", "Flint Ridge"},
		},
	})
	b.Notify()

	select {
	case bid := <-placer.bidCh:
		if bid.roundID != 2 || bid.amount <= 1 {
			t.Fatalf("expected bidder to prioritize Malachite (round 2) with profit-scaled opening bid, got %+v", bid)
		}
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for prioritized bid")
	}

	select {
	case extra := <-placer.bidCh:
		t.Fatalf("expected no second bid while leading 1/1 max stores, got %+v", extra)
	case <-time.After(80 * time.Millisecond):
	}
}

func TestAvoidDNQRelaxesCapWithinProfitableBounds(t *testing.T) {
	st := world.New(&client.TeamInfo{TeamName: "Team Alpha", Balance: 200000})
	st.ApplyGameState(&client.GameState{
		Phase: client.PhaseAuction,
		AuctionSettings: client.AuctionSettings{
			StartingBalance:  200000,
			BidCooldownMs:    15,
			MaxStoresPerTeam: 2,
			MinBid:           1,
			MaxBid:           1000000,
		},
		LobbyTeams: makeLobbyTeams(4),
		Zones:      []client.ZoneSummary{{ID: 1, Name: "Aloe Refuge", Population: 220}},
		Stores:     []client.StoreSummary{{ID: 1, Name: "Last Store", Rating: 3.0}},
	})
	st.ApplyGameMap(&client.GameMapBundle{
		Data: &client.MapData{
			Zones:  []client.MapZone{{Name: "Aloe Refuge", Population: 220}},
			Stores: []client.MapStore{{Name: "Last Store", ShelfCapacity: 220, Zones: []string{"Aloe Refuge"}}},
		},
	})
	st.ApplySuppliers([]client.Supplier{{ID: 1, Name: "Sup", PricePerUnit: 20, CapacityPerTick: 1000}})

	est := valuation.NewEstimator(valuation.DefaultParams())
	val, _ := est.ValueOutpost(st.Snapshot(), "Last Store")
	// Set rival bid between the normal 50% disciplined maxBid and the 75% AvoidDNQ cap.
	dnqCap := int64(val.RiskAdjustedProfit * 0.75)
	midBid := val.MaxProfitableBid + (dnqCap-val.MaxProfitableBid)/2

	st.ApplyEvent(client.Event{
		Auction: &client.AuctionEvent{
			RoundID:        77,
			StoreName:      "Last Store",
			ShelfCapacity:  220,
			CurrentHighBid: midBid,
			CurrentLeader:  "Rival 1",
			Status:         client.AuctionStatusOpen,
			ZoneNames:      []string{"Aloe Refuge"},
		},
	})

	placer := newFakePlacer(nil)
	b := New(Config{
		InitialObserveDelay: -1,
		AvoidDNQ:            true,
		CooldownBuffer:      2 * time.Millisecond,
	}, placer, st, est)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go b.Run(ctx)
	b.Notify()

	select {
	case bid := <-placer.bidCh:
		if bid.roundID != 77 || bid.amount <= midBid || bid.amount > dnqCap {
			t.Fatalf("expected AvoidDNQ bid in (%d, %d], got %+v", midBid, dnqCap, bid)
		}
	case <-time.After(time.Second):
		t.Fatalf("expected AvoidDNQ bid to be placed, but none arrived (count=%d)", placer.count())
	}
}

func buildLargerMapWorld(withGeometry bool, participants int) *world.State {
	st := world.New(&client.TeamInfo{TeamName: "Team Alpha", Balance: 100000})
	stores := []client.StoreSummary{
		{ID: 1, Name: "Malachite Salt Shop", Rating: 3.0},
		{ID: 2, Name: "Badlands Spice Vault", Rating: 3.0},
		{ID: 3, Name: "Gazelle Supply Counter", Rating: 3.0},
		{ID: 4, Name: "Sandfire Exchange", Rating: 3.0},
		{ID: 5, Name: "Ginger Salt Shop", Rating: 3.0},
		{ID: 6, Name: "Dustveil Trade Depot", Rating: 3.0},
		{ID: 7, Name: "Cinder Night Market", Rating: 3.0},
		{ID: 8, Name: "Heat Haze Provision House", Rating: 3.0},
		{ID: 9, Name: "Duneshade Trade Depot", Rating: 3.0},
		{ID: 10, Name: "Aloe Water Market", Rating: 3.0},
		{ID: 11, Name: "Creosote Dry Goods", Rating: 3.0},
		{ID: 12, Name: "Goldsand Trading Post", Rating: 3.0},
	}
	st.ApplyGameState(&client.GameState{
		Phase: client.PhaseAuction,
		AuctionSettings: client.AuctionSettings{
			StartingBalance:  100000,
			BidCooldownMs:    15,
			MaxStoresPerTeam: 2,
			MinBid:           1,
			MaxBid:           1000000,
		},
		LobbyTeams: makeLobbyTeams(participants),
		Zones: []client.ZoneSummary{
			{ID: 1, Name: "Sandsong Ridge", Population: 450},
			{ID: 2, Name: "Flint Ridge", Population: 350},
			{ID: 3, Name: "Aloe Refuge", Population: 220},
		},
		Stores: stores,
	})
	caps := map[string]int{
		"Malachite Salt Shop":       440,
		"Badlands Spice Vault":      440,
		"Gazelle Supply Counter":    440,
		"Sandfire Exchange":         440,
		"Ginger Salt Shop":          440,
		"Dustveil Trade Depot":      350,
		"Cinder Night Market":       350,
		"Heat Haze Provision House": 350,
		"Duneshade Trade Depot":     220,
		"Aloe Water Market":         310,
		"Creosote Dry Goods":        310,
		"Goldsand Trading Post":     310,
	}
	for _, s := range stores {
		st.ApplyStoreDetail(&client.StoreDetail{ID: s.ID, Name: s.Name, ShelfCapacity: caps[s.Name], Rating: 3.0})
	}
	if withGeometry {
		st.ApplyGameMap(&client.GameMapBundle{
			Data: &client.MapData{
				Zones: []client.MapZone{
					{Name: "Sandsong Ridge", Population: 450},
					{Name: "Flint Ridge", Population: 350},
					{Name: "Aloe Refuge", Population: 220},
				},
				Stores: []client.MapStore{
					{Name: "Malachite Salt Shop", ShelfCapacity: 440, Zones: []string{"Sandsong Ridge", "Flint Ridge"}},
					{Name: "Badlands Spice Vault", ShelfCapacity: 440, Zones: []string{"Sandsong Ridge", "Flint Ridge"}},
					{Name: "Gazelle Supply Counter", ShelfCapacity: 440, Zones: []string{"Sandsong Ridge"}},
					{Name: "Sandfire Exchange", ShelfCapacity: 440, Zones: []string{"Sandsong Ridge"}},
					{Name: "Ginger Salt Shop", ShelfCapacity: 440, Zones: []string{"Sandsong Ridge"}},
					{Name: "Dustveil Trade Depot", ShelfCapacity: 350, Zones: []string{"Flint Ridge"}},
					{Name: "Cinder Night Market", ShelfCapacity: 350, Zones: []string{"Flint Ridge"}},
					{Name: "Heat Haze Provision House", ShelfCapacity: 350, Zones: []string{"Flint Ridge"}},
					{Name: "Duneshade Trade Depot", ShelfCapacity: 220, Zones: []string{"Aloe Refuge"}},
					{Name: "Aloe Water Market", ShelfCapacity: 310, Zones: []string{"Aloe Refuge"}},
					{Name: "Creosote Dry Goods", ShelfCapacity: 310, Zones: []string{"Aloe Refuge"}},
					{Name: "Goldsand Trading Post", ShelfCapacity: 310, Zones: []string{"Aloe Refuge"}},
				},
			},
		})
	}
	st.ApplySuppliers([]client.Supplier{
		{ID: 1, Name: "Sandfire", PricePerUnit: 18, CapacityPerTick: 600},
		{ID: 2, Name: "Mirage", PricePerUnit: 20, CapacityPerTick: 600},
		{ID: 3, Name: "Amber", PricePerUnit: 24, CapacityPerTick: 600},
	})
	return st
}

func TestHeuristicPassesOnWeakOutpostAndBidsOnTopOutpost(t *testing.T) {
	for _, tc := range []struct {
		name         string
		withGeometry bool
		participants int
	}{
		{name: "full_map_solo", withGeometry: true, participants: 1},
		{name: "full_map_multiplayer", withGeometry: true, participants: 8},
		{name: "no_geometry_local_solo", withGeometry: false, participants: 1},
		{name: "no_geometry_local_multiplayer", withGeometry: false, participants: 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := buildLargerMapWorld(tc.withGeometry, tc.participants)
			est := valuation.NewEstimator(valuation.DefaultParams())
			placer := newFakePlacer(nil)

			b := New(Config{
				InitialObserveDelay: -1,
				CooldownBuffer:      2 * time.Millisecond,
				Selectivity:         0.90,
			}, placer, st, est)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go b.Run(ctx)

			// 1. Weak outpost opens -> must PASS.
			st.ApplyEvent(client.Event{
				Auction: &client.AuctionEvent{
					RoundID:        1,
					StoreName:      "Duneshade Trade Depot",
					ShelfCapacity:  220,
					CurrentHighBid: 0,
					Status:         client.AuctionStatusOpen,
					ZoneNames:      []string{"Aloe Refuge"},
				},
			})
			b.Notify()

			select {
			case bid := <-placer.bidCh:
				t.Fatalf("expected heuristic to PASS on weak outpost Duneshade, but placed %+v", bid)
			case <-time.After(70 * time.Millisecond):
			}

			// 2. Top 2-zone outpost opens -> must BID (minBid if solo, profit-scaled if multiplayer).
			st.ApplyEvent(client.Event{
				Auction: &client.AuctionEvent{
					RoundID:    1,
					StoreName:  "Duneshade Trade Depot",
					Status:     client.AuctionStatusClosed,
					ZoneNames:  []string{"Aloe Refuge"},
					WinOutcome: client.WinOutcomeNoBids,
				},
			})
			st.ApplyEvent(client.Event{
				Auction: &client.AuctionEvent{
					RoundID:        2,
					StoreName:      "Malachite Salt Shop",
					ShelfCapacity:  440,
					CurrentHighBid: 0,
					Status:         client.AuctionStatusOpen,
					ZoneNames:      []string{"Sandsong Ridge", "Flint Ridge"},
				},
			})
			b.Notify()

			select {
			case bid := <-placer.bidCh:
				if bid.roundID != 2 {
					t.Fatalf("expected bid on Malachite (round 2), got %+v", bid)
				}
				if tc.participants == 1 && bid.amount != 1 {
					t.Fatalf("expected minBid=1 with 0 rivals, got %+v", bid)
				}
				if tc.participants > 1 && bid.amount <= 1000 {
					t.Fatalf("expected profit-scaled opening bid (>1000) with rivals, got %+v", bid)
				}
			case <-time.After(time.Second):
				t.Fatalf("timed out waiting for bid on top outpost Malachite")
			}
		})
	}
}

func TestHeuristicRelaxesWhenFewOutpostsRemain(t *testing.T) {
	st := buildLargerMapWorld(true, 4)
	est := valuation.NewEstimator(valuation.DefaultParams())
	placer := newFakePlacer(nil)

	soldNames := []string{
		"Malachite Salt Shop", "Badlands Spice Vault", "Gazelle Supply Counter",
		"Sandfire Exchange", "Ginger Salt Shop", "Dustveil Trade Depot",
		"Cinder Night Market", "Heat Haze Provision House", "Aloe Water Market", "Creosote Dry Goods",
	}
	for i, name := range soldNames {
		st.ApplyEvent(client.Event{
			Auction: &client.AuctionEvent{
				RoundID:        int64(i + 1),
				StoreName:      name,
				CurrentHighBid: 10000,
				CurrentLeader:  fmt.Sprintf("Rival %d", (i%3)+1),
				Status:         client.AuctionStatusClosed,
				WinOutcome:     client.WinOutcomeHighBidder,
			},
		})
	}

	b := New(Config{
		InitialObserveDelay: -1,
		CooldownBuffer:      2 * time.Millisecond,
		Selectivity:         0.90,
	}, placer, st, est)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go b.Run(ctx)

	st.ApplyEvent(client.Event{
		Auction: &client.AuctionEvent{
			RoundID:        11,
			StoreName:      "Duneshade Trade Depot",
			ShelfCapacity:  220,
			CurrentHighBid: 0,
			Status:         client.AuctionStatusOpen,
			ZoneNames:      []string{"Aloe Refuge"},
		},
	})
	b.Notify()

	select {
	case bid := <-placer.bidCh:
		if bid.roundID != 11 || bid.amount < 1 {
			t.Fatalf("expected heuristic to relax and bid on Duneshade when only 2 outposts remain, got %+v", bid)
		}
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for late-auction bid on Duneshade")
	}
}

func TestCrowded20PlayerAuctionBidsOnMidTierOutpost(t *testing.T) {
	// 20 players (maxStores=3 -> 60 total slots) on a 40-outpost map:
	// Mid-tier outpost (#20/40) must receive a bid instead of closing NO_BIDS.
	st := world.New(&client.TeamInfo{TeamName: "Team Alpha", Balance: 100000})
	zones := make([]client.ZoneSummary, 10)
	mapZones := make([]client.MapZone, 10)
	for z := 0; z < 10; z++ {
		pop := 240 + z*25 // 240..465
		name := fmt.Sprintf("Zone %02d", z+1)
		zones[z] = client.ZoneSummary{ID: int64(z + 1), Name: name, Population: pop}
		mapZones[z] = client.MapZone{Name: name, Population: pop}
	}
	stores := make([]client.StoreSummary, 40)
	mapStores := make([]client.MapStore, 40)
	for i := 0; i < 40; i++ {
		name := fmt.Sprintf("Outpost %02d", i+1)
		z := i % 10
		capVal := 240 + z*25
		zList := []string{zones[z].Name}
		if i < 8 {
			zList = append(zList, zones[(z+1)%10].Name) // top 8 are 2-zone hubs
		}
		stores[i] = client.StoreSummary{ID: int64(i + 1), Name: name, Rating: 3.0}
		mapStores[i] = client.MapStore{Name: name, ShelfCapacity: capVal, Zones: zList}
	}

	st.ApplyGameState(&client.GameState{
		Phase: client.PhaseAuction,
		AuctionSettings: client.AuctionSettings{
			StartingBalance:      100000,
			RoundDurationSeconds: 8,
			BidCooldownMs:        15,
			MaxStoresPerTeam:     3,
			MinBid:               1,
			MaxBid:               1000000,
		},
		LobbyTeams: makeLobbyTeams(20),
		Zones:      zones,
		Stores:     stores,
	})
	st.ApplyGameMap(&client.GameMapBundle{
		Data: &client.MapData{Zones: mapZones, Stores: mapStores},
	})
	st.ApplySuppliers([]client.Supplier{
		{ID: 1, Name: "Sup1", PricePerUnit: 18, CapacityPerTick: 3000},
		{ID: 2, Name: "Sup2", PricePerUnit: 22, CapacityPerTick: 3000},
	})

	est := valuation.NewEstimator(valuation.DefaultParams())
	placer := newFakePlacer(nil)
	b := New(Config{
		InitialObserveDelay: -1,
		CooldownBuffer:      2 * time.Millisecond,
		Selectivity:         0.90,
		AvoidDNQ:            true,
	}, placer, st, est)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go b.Run(ctx)

	// Mid-tier single-zone outpost (Zone 06, pop 365) opens with 0 bids.
	st.ApplyEvent(client.Event{
		Auction: &client.AuctionEvent{
			RoundID:        20,
			StoreName:      "Outpost 26",
			ShelfCapacity:  365,
			CurrentHighBid: 0,
			EndsAtEpochMs:  time.Now().Add(7 * time.Second).UnixMilli(),
			Status:         client.AuctionStatusOpen,
			ZoneNames:      []string{"Zone 06"},
		},
	})
	b.Notify()

	select {
	case bid := <-placer.bidCh:
		if bid.roundID != 20 || bid.amount < 1 {
			t.Fatalf("expected bid on mid-tier outpost in crowded 20-player auction, got %+v", bid)
		}
	case <-time.After(time.Second):
		t.Fatalf("expected bidder to bid on mid-tier outpost in 20-player auction, but it passed")
	}
}

func TestClosingBargainSnipesUncontestedWeakOutpostAtMinBid(t *testing.T) {
	st := buildLargerMapWorld(true, 8)
	est := valuation.NewEstimator(valuation.DefaultParams())
	placer := newFakePlacer(nil)

	b := New(Config{
		InitialObserveDelay: -1,
		CooldownBuffer:      2 * time.Millisecond,
		Selectivity:         0.90,
	}, placer, st, est)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go b.Run(ctx)

	// Dead-last weak outpost Duneshade opens with 0 bids and only 1s remaining (< 35% of 10s round).
	// Must snipe at minBid=1 instead of letting it expire NO_BIDS!
	st.ApplyEvent(client.Event{
		Auction: &client.AuctionEvent{
			RoundID:        99,
			StoreName:      "Duneshade Trade Depot",
			ShelfCapacity:  220,
			CurrentHighBid: 0,
			EndsAtEpochMs:  time.Now().Add(1000 * time.Millisecond).UnixMilli(),
			Status:         client.AuctionStatusOpen,
			ZoneNames:      []string{"Aloe Refuge"},
		},
	})
	b.Notify()

	select {
	case bid := <-placer.bidCh:
		if bid.roundID != 99 || bid.amount != 1 {
			t.Fatalf("expected closing bargain snipe at minBid=1 on round 99, got %+v", bid)
		}
	case <-time.After(time.Second):
		t.Fatalf("expected closing bargain snipe on uncontested Duneshade, but got no bid")
	}
}

func TestTop2EndOfRoundSnipeOverridesMaxBidWithPlusOne(t *testing.T) {
	st := buildTestWorld(100000, 2, 15)
	est := valuation.NewEstimator(valuation.DefaultParams())

	// Malachite Salt Shop is rank #1/4. Compute its normal disciplined maxBid (~35000).
	val, ok := est.ValueOutpost(st.Snapshot(), "Malachite Salt Shop")
	if !ok {
		t.Fatalf("missing Malachite Salt Shop")
	}
	// Rival bids above normal maxBid (35000), while still leaving working capital and positive profit.
	overMaxBid := val.MaxProfitableBid + 8000
	if overMaxBid+1 > 100000-val.WorkingCapitalNeeded {
		t.Fatalf("test setup error: overMaxBid %d leaves insufficient WC %d", overMaxBid, val.WorkingCapitalNeeded)
	}

	placer := newFakePlacer(nil)
	b := New(Config{
		InitialObserveDelay: -1,
		CooldownBuffer:      2 * time.Millisecond,
		TopSnipeRank:        2,
		TopSnipeWindow:      150 * time.Millisecond,
	}, placer, st, est)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go b.Run(ctx)

	// Open with 220ms left (> 150ms snipe window): must pass initially, then wake up and snipe +1!
	st.ApplyEvent(client.Event{
		Auction: &client.AuctionEvent{
			RoundID:        42,
			StoreName:      "Malachite Salt Shop",
			ShelfCapacity:  440,
			CurrentHighBid: overMaxBid,
			CurrentLeader:  "Rival 1",
			EndsAtEpochMs:  time.Now().Add(220 * time.Millisecond).UnixMilli(),
			Status:         client.AuctionStatusOpen,
			ZoneNames:      []string{"Sandsong Ridge", "Flint Ridge"},
		},
	})
	b.Notify()

	// Should NOT fire before the snipe window opens (~70ms).
	select {
	case early := <-placer.bidCh:
		t.Fatalf("expected top-2 snipe to wait for closing window, got early bid %+v", early)
	case <-time.After(40 * time.Millisecond):
	}

	// Must wake up inside the closing window and bid exact overMaxBid + 1!
	select {
	case bid := <-placer.bidCh:
		if bid.roundID != 42 || bid.amount != overMaxBid+1 {
			t.Fatalf("expected top-2 +1 snipe at %d, got %+v", overMaxBid+1, bid)
		}
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for top-2 end-of-round +1 snipe")
	}
}

func TestRank3DoesNotOverrideMaxBidOnEndOfRoundSnipe(t *testing.T) {
	st := buildLargerMapWorld(true, 8)
	est := valuation.NewEstimator(valuation.DefaultParams())

	// Duneshade Trade Depot is rank #11/12 (outside top 2).
	val, _ := est.ValueOutpost(st.Snapshot(), "Duneshade Trade Depot")
	overMaxBid := val.MaxProfitableBid + 5000

	placer := newFakePlacer(nil)
	b := New(Config{
		InitialObserveDelay: -1,
		CooldownBuffer:      2 * time.Millisecond,
		TopSnipeRank:        2,
		TopSnipeWindow:      500 * time.Millisecond,
	}, placer, st, est)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go b.Run(ctx)

	st.ApplyEvent(client.Event{
		Auction: &client.AuctionEvent{
			RoundID:        43,
			StoreName:      "Duneshade Trade Depot",
			ShelfCapacity:  220,
			CurrentHighBid: overMaxBid,
			CurrentLeader:  "Rival 1",
			EndsAtEpochMs:  time.Now().Add(200 * time.Millisecond).UnixMilli(),
			Status:         client.AuctionStatusOpen,
			ZoneNames:      []string{"Aloe Refuge"},
		},
	})
	b.Notify()

	select {
	case bid := <-placer.bidCh:
		t.Fatalf("expected rank #11 outpost NOT to override maxBid, got %+v", bid)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestProxyBidStyleJumpsDirectlyNearMaxBid(t *testing.T) {
	st := buildTestWorld(100000, 2, 15)
	est := valuation.NewEstimator(valuation.DefaultParams())
	placer := newFakePlacer(nil)

	b := New(Config{
		InitialObserveDelay: -1,
		CooldownBuffer:      2 * time.Millisecond,
		Selectivity:         -1,
		BidStyle:            BidStyleProxy,
		ProxyJumpFraction:   0.88,
	}, placer, st, est)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go b.Run(ctx)

	val, _ := est.ValueOutpost(st.Snapshot(), "Malachite Salt Shop")
	st.ApplyEvent(client.Event{
		Auction: &client.AuctionEvent{
			RoundID:        50,
			StoreName:      "Malachite Salt Shop",
			ShelfCapacity:  440,
			CurrentHighBid: 0,
			EndsAtEpochMs:  time.Now().Add(8 * time.Second).UnixMilli(),
			Status:         client.AuctionStatusOpen,
			ZoneNames:      []string{"Sandsong Ridge", "Flint Ridge"},
		},
	})
	b.Notify()

	select {
	case bid := <-placer.bidCh:
		expected := int64(float64(val.MaxProfitableBid) * 0.88)
		if bid.amount < expected-5 || bid.amount > val.MaxProfitableBid {
			t.Fatalf("expected proxy jump bid near %d (88%% of %d), got %d", expected, val.MaxProfitableBid, bid.amount)
		}
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for proxy jump bid")
	}
}

func TestIncrementalBidStyleBidsStrictPlusOne(t *testing.T) {
	st := buildTestWorld(100000, 2, 15)
	est := valuation.NewEstimator(valuation.DefaultParams())
	placer := newFakePlacer(nil)

	b := New(Config{
		InitialObserveDelay: -1,
		CooldownBuffer:      2 * time.Millisecond,
		Selectivity:         -1,
		BidStyle:            BidStyleIncremental,
	}, placer, st, est)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go b.Run(ctx)

	st.ApplyEvent(client.Event{
		Auction: &client.AuctionEvent{
			RoundID:        51,
			StoreName:      "Malachite Salt Shop",
			ShelfCapacity:  440,
			CurrentHighBid: 12000,
			CurrentLeader:  "Rival 1",
			EndsAtEpochMs:  time.Now().Add(8 * time.Second).UnixMilli(),
			Status:         client.AuctionStatusOpen,
			ZoneNames:      []string{"Sandsong Ridge", "Flint Ridge"},
		},
	})
	b.Notify()

	select {
	case bid := <-placer.bidCh:
		if bid.amount != 12001 {
			t.Fatalf("expected strict +1 incremental bid of 12001, got %d", bid.amount)
		}
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for incremental bid")
	}
}

func TestAmbushBidStyleWaitsForFinalWindowThenStrikes(t *testing.T) {
	st := buildTestWorld(100000, 2, 15)
	est := valuation.NewEstimator(valuation.DefaultParams())
	placer := newFakePlacer(nil)

	b := New(Config{
		CooldownBuffer: 2 * time.Millisecond,
		Selectivity:    -1,
		BidStyle:       BidStyleAmbush,
		AmbushWindow:   120 * time.Millisecond,
	}, placer, st, est)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go b.Run(ctx)

	st.ApplyEvent(client.Event{
		Auction: &client.AuctionEvent{
			RoundID:        52,
			StoreName:      "Malachite Salt Shop",
			ShelfCapacity:  440,
			CurrentHighBid: 10000,
			CurrentLeader:  "Rival 1",
			EndsAtEpochMs:  time.Now().Add(200 * time.Millisecond).UnixMilli(),
			Status:         client.AuctionStatusOpen,
			ZoneNames:      []string{"Sandsong Ridge", "Flint Ridge"},
		},
	})
	b.Notify()

	select {
	case early := <-placer.bidCh:
		t.Fatalf("expected ambush bidder to stay silent until final 120ms, got early bid %+v", early)
	case <-time.After(45 * time.Millisecond):
	}

	select {
	case bid := <-placer.bidCh:
		// 35% of headroom (35000 - 10000 = 25000 -> +8750 => 18750).
		if bid.amount <= 15000 || bid.amount > 35000 {
			t.Fatalf("expected sharp ambush strike well above 10000 (around 18750), got %d", bid.amount)
		}
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for ambush strike")
	}
}

func TestLateWaveBidStyleRestrainsEarlyAndSurgesLate(t *testing.T) {
	est := valuation.NewEstimator(valuation.DefaultParams())

	// Early auction (0/12 closed = 0% progress): 0.72x cap should reject a bid at 0.85 * baseMaxBid.
	stEarly := buildLargerMapWorld(true, 8)
	val, _ := est.ValueOutpost(stEarly.Snapshot(), "Malachite Salt Shop")
	earlyTestBid := int64(float64(val.MaxProfitableBid) * 0.85)

	placerEarly := newFakePlacer(nil)
	bEarly := New(Config{
		InitialObserveDelay: -1,
		CooldownBuffer:      2 * time.Millisecond,
		Selectivity:         -1,
		TopSnipeRank:        -1,
		BidStyle:            BidStyleLateWave,
	}, placerEarly, stEarly, est)
	stEarly.ApplyEvent(client.Event{
		Auction: &client.AuctionEvent{
			RoundID:        60,
			StoreName:      "Malachite Salt Shop",
			ShelfCapacity:  440,
			CurrentHighBid: earlyTestBid,
			CurrentLeader:  "Rival 1",
			EndsAtEpochMs:  time.Now().Add(8 * time.Second).UnixMilli(),
			Status:         client.AuctionStatusOpen,
			ZoneNames:      []string{"Sandsong Ridge", "Flint Ridge"},
		},
	})
	if _, ready, _ := bEarly.pickBestReadyBid(stEarly.Snapshot(), time.Now()); ready {
		t.Fatalf("expected late-wave bidder to pass early at bid %d (> 0.72x of maxBid %d)", earlyTestBid, val.MaxProfitableBid)
	}

	// Late auction (9/12 closed = 75% progress): 1.15x surge should allow bidding at 1.08 * baseMaxBid.
	stLate := buildLargerMapWorld(true, 8)
	for i, name := range []string{
		"Gazelle Supply Counter", "Sandfire Exchange", "Ginger Salt Shop",
		"Dustveil Trade Depot", "Cinder Night Market", "Heat Haze Provision House",
		"Duneshade Trade Depot", "Creosote Dry Goods", "Aloe Water Market",
	} {
		stLate.ApplyEvent(client.Event{
			Auction: &client.AuctionEvent{
				RoundID:    int64(100 + i),
				StoreName:  name,
				Status:        client.AuctionStatusClosed,
				WinOutcome:    client.WinOutcomeHighBidder,
				CurrentLeader: fmt.Sprintf("Rival %d", (i%7)+1),
			},
		})
	}
	lateVal, _ := est.ValueOutpost(stLate.Snapshot(), "Malachite Salt Shop")
	lateHighBid := int64(float64(lateVal.MaxProfitableBid) * 1.05)

	placerLate := newFakePlacer(nil)
	bLate := New(Config{
		InitialObserveDelay: -1,
		CooldownBuffer:      2 * time.Millisecond,
		Selectivity:         -1,
		TopSnipeRank:        -1,
		BidStyle:            BidStyleLateWave,
	}, placerLate, stLate, est)
	stLate.ApplyEvent(client.Event{
		Auction: &client.AuctionEvent{
			RoundID:        61,
			StoreName:      "Malachite Salt Shop",
			ShelfCapacity:  440,
			CurrentHighBid: lateHighBid,
			CurrentLeader:  "Rival 1",
			EndsAtEpochMs:  time.Now().Add(8 * time.Second).UnixMilli(),
			Status:         client.AuctionStatusOpen,
			ZoneNames:      []string{"Sandsong Ridge", "Flint Ridge"},
		},
	})
	dec, ready, _ := bLate.pickBestReadyBid(stLate.Snapshot(), time.Now())
	if !ready || dec.BidAmount <= lateHighBid {
		t.Fatalf("expected late-wave bidder to surge at 75%% auction progress above %d (baseMaxBid=%d), got ready=%v dec=%+v",
			lateHighBid, lateVal.MaxProfitableBid, ready, dec)
	}
}
