// Package strategy defines distinct, fully optimized bot strategy profiles built on
// the shared valuation, bidding, and trading engines.
package strategy

import (
	"fmt"
	"strings"
	"time"

	"github.com/hackathon/sapibot/internal/bidding"
	"github.com/hackathon/sapibot/internal/trading"
	"github.com/hackathon/sapibot/internal/valuation"
)

// Profile bundles coherent Valuation, Bidding, and Trading parameters for one bot archetype.
type Profile struct {
	Name        string
	Description string
	Valuation   valuation.Params
	Bidding     bidding.Config
	Trading     trading.Config
}

// Names returns all supported strategy profile names in deterministic order.
func Names() []string {
	return []string{
		"balanced",
		"greedy",
		"longterm",
		"shortterm",
		"sniper",
		"monopolist",
	}
}

// Get returns a copy of the named strategy Profile (case-insensitive).
func Get(name string) (Profile, error) {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		key = "balanced"
	}

	switch key {
	case "balanced", "default":
		return balancedProfile(), nil
	case "greedy":
		return greedyProfile(), nil
	case "longterm", "long-term", "long":
		return longTermProfile(), nil
	case "shortterm", "short-term", "short":
		return shortTermProfile(), nil
	case "sniper", "value-sniper", "bargain":
		return sniperProfile(), nil
	case "monopolist", "niche", "cartel":
		return monopolistProfile(), nil
	default:
		return Profile{}, fmt.Errorf("unknown strategy %q (valid: %s)", name, strings.Join(Names(), ", "))
	}
}

// balancedProfile is the original baseline smart bot.
func balancedProfile() Profile {
	return Profile{
		Name:        "balanced",
		Description: "Balanced disciplined bidder and steady-state p* / adaptive-queue trader.",
		Valuation:   valuation.DefaultParams(),
		Bidding: bidding.Config{
			InitialObserveDelay:   1500 * time.Millisecond,
			OpeningBidFraction:    0.20,
			RebidStepFraction:     0.15,
			Selectivity:           0.90,
			AvoidDNQ:              true,
			BargainWindowFraction: 0.35,
		},
		Trading: trading.Config{
			SafetyBufferFraction: 0.30,
			QueuePremium:         2,
			MaxAdaptiveBump:      6,
		},
	}
}

// greedyProfile aggressively locks top outposts early and bids proactively on supply queues
// to maximize sales volume and market dominance.
func greedyProfile() Profile {
	v := valuation.DefaultParams()
	v.MarginDiscount = 0.78
	v.MaxBidProfitShare = 0.65
	v.MaxBidBalanceFraction = 0.48
	v.WorkingCapitalMultiplier = 1.10
	v.MaxWorkingCapitalBalanceFraction = 0.30
	v.MultiZoneBonus = 1.12

	return Profile{
		Name:        "greedy",
		Description: "Aggressive early bidder (high ROI ceiling, fast jumps) + proactive queue-jumping & volume-biased pricing.",
		Valuation:   v,
		Bidding: bidding.Config{
			InitialObserveDelay:   300 * time.Millisecond,
			OpeningBidFraction:    0.35,
			RebidStepFraction:     0.25,
			Selectivity:           0.55,
			AvoidDNQ:              true,
			BargainWindowFraction: 0.40,
		},
		Trading: trading.Config{
			SafetyBufferFraction: 0.45,
			QueuePremium:         3,
			ProactiveQueueBump:   1,
			MaxAdaptiveBump:      8,
			PriceBias:            -1,
		},
	}
}

// longTermProfile invests early in compounding store ratings (discounting slightly in contested
// zones during early ticks with strong shelf buffers), then harvests higher margins on the
// expanded customer share over a longer horizon.
func longTermProfile() Profile {
	v := valuation.DefaultParams()
	v.PlayingTicks = 75
	v.MarginDiscount = 0.65
	v.MaxBidProfitShare = 0.46
	v.MaxBidBalanceFraction = 0.32
	v.WorkingCapitalMultiplier = 1.35
	v.MaxWorkingCapitalBalanceFraction = 0.40
	v.MultiZoneBonus = 1.18

	return Profile{
		Name:        "longterm",
		Description: "Long-horizon compounder: protects working capital, favors multi-zone hubs, invests early in rating growth, harvests late.",
		Valuation:   v,
		Bidding: bidding.Config{
			InitialObserveDelay:   2000 * time.Millisecond,
			OpeningBidFraction:    0.15,
			RebidStepFraction:     0.12,
			Selectivity:           0.95,
			AvoidDNQ:              true,
			BargainWindowFraction: 0.35,
		},
		Trading: trading.Config{
			SafetyBufferFraction:  0.40,
			QueuePremium:          2,
			MaxAdaptiveBump:       6,
			EarlyDiscountTicks:    20,
			EarlyDiscountFraction: 0.10,
		},
	}
}

// shortTermProfile optimizes for fast payback and high immediate cash flow: strict low auction
// spend, immediate high-margin pricing from tick 1, lean shelves, and shorter contract durations
// so little cash is ever trapped in prepaid contracts.
func shortTermProfile() Profile {
	v := valuation.DefaultParams()
	v.PlayingTicks = 30
	v.MarginDiscount = 0.60
	v.MaxBidProfitShare = 0.42
	v.MaxBidBalanceFraction = 0.24
	v.WorkingCapitalMultiplier = 1.15
	v.MaxWorkingCapitalBalanceFraction = 0.30

	return Profile{
		Name:        "shortterm",
		Description: "Fast-payback cash harvester: low auction cap, high immediate margin (+2 bias, no rating discounting), lean 3-tick contracts.",
		Valuation:   v,
		Bidding: bidding.Config{
			InitialObserveDelay:   800 * time.Millisecond,
			OpeningBidFraction:    0.12,
			RebidStepFraction:     0.15,
			Selectivity:           0.75,
			AvoidDNQ:              true,
			BargainWindowFraction: 0.40,
		},
		Trading: trading.Config{
			SafetyBufferFraction: 0.12,
			QueuePremium:         2,
			MaxAdaptiveBump:      4,
			PreferredMaxDuration: 3,
			PriceBias:            2,
			DisableRatingDefense: true,
		},
	}
}

// sniperProfile avoids early bidding wars by holding bids until the final window of each round,
// hunts undervalued bargains at deep discounts, and minimizes wholesale queue overpayments.
func sniperProfile() Profile {
	v := valuation.DefaultParams()
	v.MarginDiscount = 0.62
	v.MaxBidProfitShare = 0.40
	v.MaxBidBalanceFraction = 0.28
	v.WorkingCapitalMultiplier = 1.25
	v.MaxWorkingCapitalBalanceFraction = 0.35

	return Profile{
		Name:        "sniper",
		Description: "Late-window auction sniper & bargain hunter: waits for final 35% of round timer, deep ROI cap, strict wholesale discipline.",
		Valuation:   v,
		Bidding: bidding.Config{
			InitialObserveDelay:   1500 * time.Millisecond,
			OpeningBidFraction:    0.10,
			RebidStepFraction:     0.30,
			Selectivity:           0.85,
			AvoidDNQ:              true,
			SnipeMode:             true,
			SnipeWindowFraction:   0.35,
			BargainWindowFraction: 0.45,
		},
		Trading: trading.Config{
			SafetyBufferFraction: 0.22,
			QueuePremium:         1,
			MaxAdaptiveBump:      2,
		},
	}
}

// monopolistProfile targets low-competition zones (monopolies/duopolies), penalizes crowded
// zones, and strongly values buying a second store in a zone it already owns (co-ownership synergy).
func monopolistProfile() Profile {
	v := valuation.DefaultParams()
	v.MarginDiscount = 0.70
	v.MaxBidProfitShare = 0.55
	v.MaxBidBalanceFraction = 0.38
	v.WorkingCapitalMultiplier = 1.25
	v.MaxWorkingCapitalBalanceFraction = 0.35
	v.LowCompetitionBonus = 1.25
	v.CrowdedZonePenalty = 0.78
	v.OwnZoneSynergy = 1.35

	return Profile{
		Name:        "monopolist",
		Description: "Niche zone-control specialist: avoids crowded zones, targets monopolies/duopolies and co-ownership synergy, charges monopoly margins.",
		Valuation:   v,
		Bidding: bidding.Config{
			InitialObserveDelay:   1200 * time.Millisecond,
			OpeningBidFraction:    0.22,
			RebidStepFraction:     0.18,
			Selectivity:           0.85,
			AvoidDNQ:              true,
			BargainWindowFraction: 0.35,
		},
		Trading: trading.Config{
			SafetyBufferFraction: 0.30,
			QueuePremium:         2,
			MaxAdaptiveBump:      5,
			PriceBias:            1,
		},
	}
}
