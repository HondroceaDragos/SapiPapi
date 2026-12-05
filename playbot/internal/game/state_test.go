package game

import (
	"slices"
	"testing"

	"github.com/hackathon/playbot/internal/client"
)

func TestApplyGameStatePopulatesZoneStoreRelations(t *testing.T) {
	s := New("alpha", 10000, nil)

	s.ApplyGameState(&client.GameStateInfo{
		Phase: "LOBBY",
		Tick:  0,
		Stores: []client.StoreSummary{
			{Id: 1, Name: "Oasis Market", Rating: 3.0},
			{Id: 2, Name: "Dune Bazaar", Rating: 3.5},
		},
		Zones: []client.ZoneSummary{
			{Id: 10, Name: "North", Population: 500, StoreIds: []int64{1, 2}},
			{Id: 20, Name: "South", Population: 300, StoreIds: []int64{1}},
		},
	})

	snap := s.Snapshot()

	if got := snap.WorldStores[1].ZoneNames; !slices.Equal(got, []string{"North", "South"}) {
		t.Fatalf("store 1 ZoneNames = %v, want [North South]", got)
	}
	if got := snap.WorldStores[2].ZoneNames; !slices.Equal(got, []string{"North"}) {
		t.Fatalf("store 2 ZoneNames = %v, want [North]", got)
	}

	north := snap.Zones[10]
	if len(north.Stores) != 2 {
		t.Fatalf("North zone stores = %d, want 2", len(north.Stores))
	}
	if north.Stores[0].StoreId != 1 || north.Stores[0].StoreName != "Oasis Market" {
		t.Fatalf("unexpected first store in North: %+v", north.Stores[0])
	}

	south := snap.Zones[20]
	if len(south.Stores) != 1 || south.Stores[0].StoreId != 1 {
		t.Fatalf("South zone stores = %+v, want [store 1]", south.Stores)
	}
}

func TestApplyClosedAuctionDeductsBalanceOnce(t *testing.T) {
	s := New("alpha", 100000, nil)
	s.ApplyGameState(&client.GameStateInfo{
		Phase: "AUCTION",
		Stores: []client.StoreSummary{
			{Id: 1, Name: "S1", Rating: 3.0},
			{Id: 2, Name: "S2", Rating: 3.0},
		},
	})

	// Winning round 10 for 41233 deducts balance immediately.
	ev := client.Event{Auction: &client.AuctionEvent{
		RoundId: 10, StoreName: "S1", CurrentLeader: "alpha", CurrentHighBid: 41233, Status: "CLOSED", WinOutcome: "HIGH_BIDDER",
	}}
	s.Apply(ev)
	if got := s.Snapshot().Balance; got != 58767 {
		t.Fatalf("Balance after winning round 10 = %d, want 58767", got)
	}

	// Duplicate CLOSED event for the same round must not double-deduct.
	s.Apply(ev)
	if got := s.Snapshot().Balance; got != 58767 {
		t.Fatalf("Balance after duplicate CLOSED round 10 = %d, want 58767", got)
	}

	// Rival winning round 11 must not deduct our balance.
	s.Apply(client.Event{Auction: &client.AuctionEvent{
		RoundId: 11, StoreName: "S2", CurrentLeader: "beta", CurrentHighBid: 30000, Status: "CLOSED", WinOutcome: "HIGH_BIDDER",
	}})
	if got := s.Snapshot().Balance; got != 58767 {
		t.Fatalf("Balance after rival win = %d, want 58767", got)
	}
}
