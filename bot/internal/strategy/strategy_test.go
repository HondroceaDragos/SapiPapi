package strategy

import (
	"testing"

	"github.com/hackathon/sapibot/internal/bidding"
	"github.com/hackathon/sapibot/internal/client"
	"github.com/hackathon/sapibot/internal/valuation"
	"github.com/hackathon/sapibot/internal/world"
)

func TestAllProfilesResolveAndDiffer(t *testing.T) {
	names := Names()
	if len(names) != 16 {
		t.Fatalf("expected 16 strategy profiles, got %d (%v)", len(names), names)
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

	scalper, _ := Get("scalper")
	bully, _ := Get("bully")
	whale, _ := Get("whale")
	scavenger, _ := Get("scavenger")
	supply, _ := Get("supplylord")

	if scalper.Valuation.ShelfConstrainedBonus <= 1.0 || scalper.Trading.PriceBias < 3 {
		t.Fatalf("unexpected scalper config: val=%+v trade=%+v", scalper.Valuation, scalper.Trading)
	}
	if bully.Valuation.CrowdedZonePenalty <= 1.0 || bully.Trading.PriceBias >= 0 || bully.Trading.ProactiveQueueBump < 2 {
		t.Fatalf("unexpected bully config: val=%+v trade=%+v", bully.Valuation, bully.Trading)
	}
	if whale.Valuation.MaxBidProfitShare <= greedy.Valuation.MaxBidProfitShare || whale.Bidding.Selectivity < 0.95 {
		t.Fatalf("unexpected whale config: val=%+v bid=%+v", whale.Valuation, whale.Bidding)
	}
	if scavenger.Bidding.TopSnipeRank >= 0 || !scavenger.Bidding.SnipeMode || scavenger.Valuation.MaxBidProfitShare >= sniper.Valuation.MaxBidProfitShare {
		t.Fatalf("unexpected scavenger config: val=%+v bid=%+v", scavenger.Valuation, scavenger.Bidding)
	}
	if supply.Valuation.HighCapacityBonus <= 1.0 || supply.Trading.PreferredMaxDuration != 4 || supply.Trading.SafetyBufferFraction < 0.45 {
		t.Fatalf("unexpected supplylord config: val=%+v trade=%+v", supply.Valuation, supply.Trading)
	}

	proxy, _ := Get("proxy")
	inchworm, _ := Get("inchworm")
	shark, _ := Get("shark")
	shill, _ := Get("shill")
	patient, _ := Get("patient")

	if proxy.Bidding.BidStyle != bidding.BidStyleProxy || proxy.Bidding.ProxyJumpFraction < 0.80 {
		t.Fatalf("unexpected proxy bidding config: %+v", proxy.Bidding)
	}
	if inchworm.Bidding.BidStyle != bidding.BidStyleIncremental || inchworm.Bidding.InitialObserveDelay >= 0 {
		t.Fatalf("unexpected inchworm bidding config: %+v", inchworm.Bidding)
	}
	if shark.Bidding.BidStyle != bidding.BidStyleAmbush || shark.Bidding.TopSnipeRank != 3 {
		t.Fatalf("unexpected shark bidding config: %+v", shark.Bidding)
	}
	if shill.Bidding.InitialObserveDelay >= 0 || shill.Bidding.OpeningBidFraction < 0.45 || shill.Bidding.TopSnipeRank >= 0 {
		t.Fatalf("unexpected shill bidding config: %+v", shill.Bidding)
	}
	if patient.Bidding.BidStyle != bidding.BidStyleLateWave {
		t.Fatalf("unexpected patient bidding config: %+v", patient.Bidding)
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

func TestScalperAndSupplyLordDivergeOnShelfConstrainedVsHighCapacityStores(t *testing.T) {
	st := world.New(&client.TeamInfo{TeamName: "Team Alpha", Balance: 100000})
	st.ApplyGameState(&client.GameState{
		Phase: client.PhaseAuction,
		AuctionSettings: client.AuctionSettings{
			StartingBalance:  100000,
			MaxStoresPerTeam: 2,
			MinBid:           1,
			MaxBid:           1000000,
		},
		Zones: []client.ZoneSummary{
			{ID: 1, Name: "Tight Zone", Population: 1000},
			{ID: 2, Name: "Open Zone", Population: 400},
		},
		Stores: []client.StoreSummary{
			{ID: 1, Name: "Tight Stall", Rating: 3.0},
			{ID: 2, Name: "Wide Depot", Rating: 3.0},
		},
	})
	st.ApplyGameMap(&client.GameMapBundle{
		Data: &client.MapData{
			Zones: []client.MapZone{
				{Name: "Tight Zone", Population: 1000},
				{Name: "Open Zone", Population: 400},
			},
			Stores: []client.MapStore{
				{Name: "Tight Stall", ShelfCapacity: 100, Zones: []string{"Tight Zone"}},
				{Name: "Wide Depot", ShelfCapacity: 500, Zones: []string{"Open Zone"}},
			},
		},
	})
	st.ApplySuppliers([]client.Supplier{{ID: 1, Name: "Sup", PricePerUnit: 20, CapacityPerTick: 2000}})
	snap := st.Snapshot()

	balProf, _ := Get("balanced")
	scalperProf, _ := Get("scalper")
	supplyProf, _ := Get("supplylord")

	balTight, _ := valuation.NewEstimator(balProf.Valuation).ValueOutpost(snap, "Tight Stall")
	scalperTight, _ := valuation.NewEstimator(scalperProf.Valuation).ValueOutpost(snap, "Tight Stall")
	if !scalperTight.ShelfConstrained || scalperTight.RiskAdjustedProfit <= balTight.RiskAdjustedProfit*1.2 {
		t.Fatalf("expected scalper to boost shelf-constrained Tight Stall: scalper=%.0f balanced=%.0f",
			scalperTight.RiskAdjustedProfit, balTight.RiskAdjustedProfit)
	}

	balWide, _ := valuation.NewEstimator(balProf.Valuation).ValueOutpost(snap, "Wide Depot")
	supplyWide, _ := valuation.NewEstimator(supplyProf.Valuation).ValueOutpost(snap, "Wide Depot")
	if supplyWide.ShelfConstrained || supplyWide.RiskAdjustedProfit <= balWide.RiskAdjustedProfit*1.15 {
		t.Fatalf("expected supplylord to boost unconstrained Wide Depot: supply=%.0f balanced=%.0f",
			supplyWide.RiskAdjustedProfit, balWide.RiskAdjustedProfit)
	}
}
