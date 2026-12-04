package world

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hackathon/sapibot/internal/client"
)

func TestLoadFromServerWithMapAndFallbackStoreDetail(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /game/state", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(client.GameState{
			Phase:    client.PhaseLobby,
			GameName: "Default Local",
			AuctionSettings: client.AuctionSettings{
				StartingBalance:  100000,
				MaxStoresPerTeam: 2,
				MinBid:           1,
				MaxBid:           1000000,
			},
			LobbyTeams: []client.LobbyTeam{
				{Name: "Team Alpha", Connected: true},
				{Name: "Team Beta", Connected: true},
			},
			Zones: []client.ZoneSummary{
				{ID: 1, Name: "Sandsong Ridge", Population: 450},
				{ID: 2, Name: "Flint Ridge", Population: 350},
			},
			Stores: []client.StoreSummary{
				{ID: 10, Name: "Malachite Salt Shop", Rating: 3.0},
				{ID: 11, Name: "Dustveil Trade Depot", Rating: 3.0},
			},
		})
	})
	mux.HandleFunc("GET /suppliers", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]client.Supplier{
			{ID: 1, Name: "Expensive", PricePerUnit: 24, CapacityPerTick: 700},
			{ID: 2, Name: "Cheap", PricePerUnit: 18, CapacityPerTick: 500},
		})
	})
	// Return map with geometry for store 10 only (missing capacity for store 11 -> triggers GET /stores/11).
	mux.HandleFunc("GET /game/map", func(w http.ResponseWriter, r *http.Request) {
		id := int64(1)
		_ = json.NewEncoder(w).Encode(client.GameMapBundle{
			MapID: &id,
			Data: &client.MapData{
				Zones: []client.MapZone{
					{Name: "Sandsong Ridge", Population: 450},
					{Name: "Flint Ridge", Population: 350},
				},
				Stores: []client.MapStore{
					{Name: "Malachite Salt Shop", ShelfCapacity: 440, Zones: []string{"Sandsong Ridge", "Flint Ridge"}},
				},
			},
		})
	})
	mux.HandleFunc("GET /stores/11", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(client.StoreDetail{
			ID:            11,
			Name:          "Dustveil Trade Depot",
			ShelfCapacity: 350,
			Rating:        3.0,
		})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	gc := client.NewGameClient(srv.URL, "key")
	state, err := LoadFromServer(context.Background(), gc, &client.TeamInfo{
		TeamName: "Team Alpha",
		Balance:  0, // LOBBY before auction start
	})
	if err != nil {
		t.Fatalf("LoadFromServer: %v", err)
	}

	snap := state.Snapshot()
	if snap.Balance != 100000 {
		t.Fatalf("expected lobby planning balance 100000, got %d", snap.Balance)
	}
	if snap.ParticipantCount != 2 {
		t.Fatalf("expected 2 participants, got %d", snap.ParticipantCount)
	}
	if snap.Supply.MinPrice != 18 || snap.Supply.MaxPrice != 24 || snap.Supply.AvgWholesale != 21 || snap.Supply.TotalCapacity != 1200 {
		t.Fatalf("unexpected supply metrics: %+v", snap.Supply)
	}
	malachite := snap.OutpostsByName["Malachite Salt Shop"]
	if malachite.ShelfCapacity != 440 || len(malachite.Zones) != 2 {
		t.Fatalf("unexpected Malachite outpost: %+v", malachite)
	}
	dustveil := snap.OutpostsByName["Dustveil Trade Depot"]
	if dustveil.ShelfCapacity != 350 {
		t.Fatalf("expected fallback GET /stores/11 shelfCapacity 350, got %d", dustveil.ShelfCapacity)
	}

	// Auction SSE event should dynamically link zones for Dustveil and update ownership on close.
	state.ApplyEvent(client.Event{
		Auction: &client.AuctionEvent{
			RoundID:        99,
			StoreName:      "Dustveil Trade Depot",
			ShelfCapacity:  350,
			CurrentHighBid: 12000,
			CurrentLeader:  "Team Alpha",
			Status:         client.AuctionStatusClosed,
			ZoneNames:      []string{"Flint Ridge"},
			WinOutcome:     client.WinOutcomeHighBidder,
		},
	})

	snap = state.Snapshot()
	dustveil = snap.OutpostsByName["Dustveil Trade Depot"]
	if !dustveil.AuctionClosed || dustveil.Owner != "Team Alpha" || len(dustveil.Zones) != 1 || dustveil.Zones[0] != "Flint Ridge" {
		t.Fatalf("unexpected Dustveil after closed auction: %+v", dustveil)
	}
	if snap.Balance != 88000 {
		t.Fatalf("expected balance debited to 88000, got %d", snap.Balance)
	}
}

func TestRivalPurchaseAndCompetitorTracking(t *testing.T) {
	st := New(&client.TeamInfo{TeamName: "Team Alpha", Balance: 100000})
	st.ApplyGameState(&client.GameState{
		Phase: client.PhaseAuction,
		AuctionSettings: client.AuctionSettings{
			StartingBalance:  100000,
			MaxStoresPerTeam: 2,
			MinBid:           1,
		},
		LobbyTeams: []client.LobbyTeam{
			{Name: "Team Alpha"},
			{Name: "Team Beta"},
			{Name: "Team Gamma"},
		},
		Stores: []client.StoreSummary{
			{ID: 1, Name: "S1"}, {ID: 2, Name: "S2"}, {ID: 3, Name: "S3"}, {ID: 4, Name: "S4"},
		},
	})

	snap := st.Snapshot()
	if snap.ActiveCompetitorCount() != 2 || snap.RemainingRivalSlots() != 4 {
		t.Fatalf("initial competitors=(%d, slots=%d), want (2, 4)",
			snap.ActiveCompetitorCount(), snap.RemainingRivalSlots())
	}

	// Team Beta buys 2 stores (reaches cap 2/2) -> drops out as an active competitor!
	st.ApplyEvent(client.Event{
		Auction: &client.AuctionEvent{
			RoundID: 1, StoreName: "S1", CurrentHighBid: 15000, CurrentLeader: "Team Beta",
			Status: client.AuctionStatusClosed, WinOutcome: client.WinOutcomeHighBidder,
		},
	})
	st.ApplyEvent(client.Event{
		Auction: &client.AuctionEvent{
			RoundID: 2, StoreName: "S2", CurrentHighBid: 25000, CurrentLeader: "Team Beta",
			Status: client.AuctionStatusClosed, WinOutcome: client.WinOutcomeHighBidder,
		},
	})

	snap = st.Snapshot()
	if snap.ActiveCompetitorCount() != 1 || snap.RemainingRivalSlots() != 2 {
		t.Fatalf("after Beta fills 2/2: competitors=(%d, slots=%d), want (1, 2)",
			snap.ActiveCompetitorCount(), snap.RemainingRivalSlots())
	}
	for _, r := range snap.Rivals() {
		if r.TeamName == "Team Beta" {
			if r.StillInMarket || r.OwnedStores != 2 || r.SpentCash != 40000 || r.EstCashLeft != 60000 {
				t.Fatalf("unexpected Team Beta rival status: %+v", r)
			}
		}
	}

	// Team Gamma spends all 100000 on S3 -> 0 cash left -> no longer in market!
	st.ApplyEvent(client.Event{
		Auction: &client.AuctionEvent{
			RoundID: 3, StoreName: "S3", CurrentHighBid: 100000, CurrentLeader: "Team Gamma",
			Status: client.AuctionStatusClosed, WinOutcome: client.WinOutcomeHighBidder,
		},
	})
	snap = st.Snapshot()
	if snap.ActiveCompetitorCount() != 0 || snap.RemainingRivalSlots() != 0 {
		t.Fatalf("after Gamma spends all cash: competitors=(%d, slots=%d), want (0, 0)",
			snap.ActiveCompetitorCount(), snap.RemainingRivalSlots())
	}
}
