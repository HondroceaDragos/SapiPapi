package strategy

import (
	"testing"

	"github.com/hackathon/sapibot/internal/client"
	"github.com/hackathon/sapibot/internal/valuation"
	"github.com/hackathon/sapibot/internal/world"
)

func TestAllProfilesResolveAndDiffer(t *testing.T) {
	names := Names()
	if len(names) != 6 {
		t.Fatalf("expected 6 strategy profiles, got %d (%v)", len(names), names)
	}
	for _, n := range names {
		p, err := Get(n)
		if err != nil {
			t.Fatalf("Get(%q) failed: %v", n, err)
		}
		if p.Name != n {
			t.Fatalf("Get(%q).Name = %q", n, p.Name)
		}
		norm := p.Valuation.Normalized()
		if norm.MaxBidProfitShare <= 0 || norm.MaxBidProfitShare > 1 {
			t.Fatalf("%s invalid MaxBidProfitShare: %v", n, norm.MaxBidProfitShare)
		}
	}

	if _, err := Get("nonexistent"); err == nil {
		t.Fatalf("expected error for unknown strategy")
	}

	greedy, _ := Get("greedy")
	short, _ := Get("shortterm")
	long, _ := Get("longterm")
	sniper, _ := Get("sniper")
	mono, _ := Get("monopolist")

	if greedy.Valuation.MaxBidProfitShare <= short.Valuation.MaxBidProfitShare {
		t.Fatalf("expected greedy MaxBidProfitShare (%v) > shortterm (%v)", greedy.Valuation.MaxBidProfitShare, short.Valuation.MaxBidProfitShare)
	}
	if long.Valuation.PlayingTicks <= short.Valuation.PlayingTicks {
		t.Fatalf("expected longterm PlayingTicks (%d) > shortterm (%d)", long.Valuation.PlayingTicks, short.Valuation.PlayingTicks)
	}
	if !sniper.Bidding.SnipeMode {
		t.Fatalf("expected sniper SnipeMode=true")
	}
	if short.Trading.PreferredMaxDuration != 3 || !short.Trading.DisableRatingDefense {
		t.Fatalf("unexpected shortterm trading config: %+v", short.Trading)
	}
	if long.Trading.EarlyDiscountTicks <= 0 || long.Trading.EarlyDiscountFraction <= 0 {
		t.Fatalf("expected longterm early rating-building discount to be enabled")
	}
	if mono.Valuation.OwnZoneSynergy <= 1.0 || mono.Valuation.LowCompetitionBonus <= 1.0 || mono.Valuation.CrowdedZonePenalty >= 1.0 {
		t.Fatalf("expected monopolist strategic multipliers to be active: %+v", mono.Valuation)
	}
}

func TestMonopolistCoOwnershipSynergyBoostsValuation(t *testing.T) {
	st := world.New(&client.TeamInfo{TeamName: "Team Alpha", Balance: 100000})
	st.ApplyGameState(&client.GameState{
		Phase: client.PhaseAuction,
		AuctionSettings: client.AuctionSettings{
			StartingBalance:  100000,
			MaxStoresPerTeam: 2,
			MinBid:           1,
			MaxBid:           1000000,
		},
		Zones: []client.ZoneSummary{{ID: 1, Name: "Oasis", Population: 400}},
		Stores: []client.StoreSummary{
			{ID: 1, Name: "Oasis A", Rating: 3.0, Owner: "Team Alpha"},
			{ID: 2, Name: "Oasis B", Rating: 3.0},
		},
	})
	st.ApplyGameMap(&client.GameMapBundle{
		Data: &client.MapData{
			Zones: []client.MapZone{{Name: "Oasis", Population: 400}},
			Stores: []client.MapStore{
				{Name: "Oasis A", ShelfCapacity: 400, Zones: []string{"Oasis"}},
				{Name: "Oasis B", ShelfCapacity: 400, Zones: []string{"Oasis"}},
			},
		},
	})
	st.ApplySuppliers([]client.Supplier{{ID: 1, Name: "Sup", PricePerUnit: 20, CapacityPerTick: 1000}})

	balProf, _ := Get("balanced")
	monoProf, _ := Get("monopolist")

	balVal, _ := valuation.NewEstimator(balProf.Valuation).ValueOutpost(st.Snapshot(), "Oasis B")
	monoVal, _ := valuation.NewEstimator(monoProf.Valuation).ValueOutpost(st.Snapshot(), "Oasis B")

	if monoVal.RiskAdjustedProfit <= balVal.RiskAdjustedProfit*1.2 {
		t.Fatalf("expected monopolist synergy+low-comp bonus to significantly boost Oasis B valuation: mono=%.0f balanced=%.0f",
			monoVal.RiskAdjustedProfit, balVal.RiskAdjustedProfit)
	}
}
