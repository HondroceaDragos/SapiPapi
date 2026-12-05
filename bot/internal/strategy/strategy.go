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
		"scalper",
		"bully",
		"whale",
		"scavenger",
		"supplylord",
		"proxy",
		"inchworm",
		"shark",
		"shill",
		"patient",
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
	case "scalper", "luxury", "scarcity":
		return scalperProfile(), nil
	case "bully", "predator", "pricewar":
		return bullyProfile(), nil
	case "whale", "superstar", "anchor":
		return whaleProfile(), nil
	case "scavenger", "contrarian", "value":
		return scavengerProfile(), nil
	case "supplylord", "supply", "arbitrage":
		return supplyLordProfile(), nil
	case "proxy", "jump", "deterrent":
		return proxyProfile(), nil
	case "inchworm", "incremental", "vickrey":
		return inchwormProfile(), nil
	case "shark", "ambush", "buzzer":
		return sharkProfile(), nil
	case "shill", "pacesetter", "drainer":
		return shillProfile(), nil
	case "patient", "latewave", "wave":
		return patientProfile(), nil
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

// scalperProfile hunts shelf-constrained scarcity outposts where demand greatly exceeds shelf space,
// charging steep luxury margins (+3 bias) with lean inventory buffers to maximize profit per unit sold.
func scalperProfile() Profile {
	v := valuation.DefaultParams()
	v.MarginDiscount = 0.66
	v.MaxBidProfitShare = 0.48
	v.MaxBidBalanceFraction = 0.34
	v.WorkingCapitalMultiplier = 1.20
	v.MaxWorkingCapitalBalanceFraction = 0.32
	v.ShelfConstrainedBonus = 1.25
	v.MultiZoneBonus = 1.05

	return Profile{
		Name:        "scalper",
		Description: "Scarcity & luxury-margin specialist: prioritizes shelf-bottleneck outposts, charges steep +3 margins with lean shelves.",
		Valuation:   v,
		Bidding: bidding.Config{
			InitialObserveDelay:   1400 * time.Millisecond,
			OpeningBidFraction:    0.16,
			RebidStepFraction:     0.15,
			Selectivity:           0.88,
			AvoidDNQ:              true,
			BargainWindowFraction: 0.35,
			TopSnipeRank:          3,
		},
		Trading: trading.Config{
			SafetyBufferFraction: 0.18,
			QueuePremium:         2,
			MaxAdaptiveBump:      4,
			PriceBias:            3,
		},
	}
}

// bullyProfile targets busy contested zones, uses large early jump-bids to intimidate conservative
// rivals, and wages a price war (-2 bias + early rating undercut) backed by aggressive queue-jumping.
func bullyProfile() Profile {
	v := valuation.DefaultParams()
	v.MarginDiscount = 0.72
	v.MaxBidProfitShare = 0.58
	v.MaxBidBalanceFraction = 0.44
	v.WorkingCapitalMultiplier = 1.15
	v.MaxWorkingCapitalBalanceFraction = 0.32
	v.MultiZoneBonus = 1.15
	v.CrowdedZonePenalty = 1.15 // >1.0 intentionally seeks crowded contested zones to wage price wars

	return Profile{
		Name:        "bully",
		Description: "Contested-zone predator: heavy early jump-bids, aggressive -2 undercutting & early discount war, strong supplier queue-jumping.",
		Valuation:   v,
		Bidding: bidding.Config{
			InitialObserveDelay:   200 * time.Millisecond,
			OpeningBidFraction:    0.45,
			RebidStepFraction:     0.35,
			Selectivity:           0.60,
			AvoidDNQ:              true,
			BargainWindowFraction: 0.35,
		},
		Trading: trading.Config{
			SafetyBufferFraction:  0.45,
			QueuePremium:          4,
			ProactiveQueueBump:    2,
			MaxAdaptiveBump:       10,
			EarlyDiscountTicks:    15,
			EarlyDiscountFraction: 0.12,
			PriceBias:             -2,
		},
	}
}

// whaleProfile saves its firepower with extreme selectivity to lock down the #1-#2 crown-jewel
// multi-zone hub at high bid ceilings, then relies on bargain-hunting for any remaining slot while
// keeping 35% working capital intact to run its superstar hub at 100% capacity from Tick 0.
func whaleProfile() Profile {
	v := valuation.DefaultParams()
	v.MarginDiscount = 0.72
	v.MaxBidProfitShare = 0.70
	v.MaxBidBalanceFraction = 0.55
	v.WorkingCapitalMultiplier = 1.25
	v.MaxWorkingCapitalBalanceFraction = 0.35
	v.MultiZoneBonus = 1.25

	return Profile{
		Name:        "whale",
		Description: "Superstar-hub whale: extreme selectivity and high bid ceiling to guarantee #1-#2 anchor outposts, bargain-hunts leftovers.",
		Valuation:   v,
		Bidding: bidding.Config{
			InitialObserveDelay:   600 * time.Millisecond,
			OpeningBidFraction:    0.30,
			RebidStepFraction:     0.25,
			Selectivity:           0.98,
			AvoidDNQ:              true,
			BargainWindowFraction: 0.45,
			TopSnipeRank:          2,
		},
		Trading: trading.Config{
			SafetyBufferFraction: 0.38,
			QueuePremium:         3,
			ProactiveQueueBump:   1,
			MaxAdaptiveBump:      7,
		},
	}
}

// scavengerProfile refuses early bidding wars (no top-2 snipe override, strict 32% ROI ceiling,
// late 25% snipe window) to scoop overlooked mid-tier stores at rock-bottom prices and enter PLAYING
// with huge cash reserves and zero auction overpayment.
func scavengerProfile() Profile {
	v := valuation.DefaultParams()
	v.MarginDiscount = 0.58
	v.MaxBidProfitShare = 0.32
	v.MaxBidBalanceFraction = 0.22
	v.WorkingCapitalMultiplier = 1.20
	v.MaxWorkingCapitalBalanceFraction = 0.35
	v.LowCompetitionBonus = 1.12

	return Profile{
		Name:        "scavenger",
		Description: "Deep-value contrarian: avoids bidding wars (no maxBid snipe override), scoops late uncontested bargains, enters PLAYING flush with cash.",
		Valuation:   v,
		Bidding: bidding.Config{
			InitialObserveDelay:   1800 * time.Millisecond,
			OpeningBidFraction:    0.08,
			RebidStepFraction:     0.20,
			Selectivity:           0.70,
			AvoidDNQ:              true,
			SnipeMode:             true,
			SnipeWindowFraction:   0.25,
			BargainWindowFraction: 0.50,
			TopSnipeRank:          -1, // Never overpay in a top-2 bidding war
		},
		Trading: trading.Config{
			SafetyBufferFraction: 0.42,
			QueuePremium:         3,
			ProactiveQueueBump:   1,
			MaxAdaptiveBump:      6,
		},
	}
}

// supplyLordProfile wins PLAYING via supply-chain dominance: targets high-capacity unconstrained
// stores, uses agile 4-tick contracts, proactively outbids rivals on cheap drills, and maintains
// deep 50% shelf buffers to stay stocked through supply crunches.
func supplyLordProfile() Profile {
	v := valuation.DefaultParams()
	v.MarginDiscount = 0.66
	v.MaxBidProfitShare = 0.48
	v.MaxBidBalanceFraction = 0.34
	v.WorkingCapitalMultiplier = 1.30
	v.MaxWorkingCapitalBalanceFraction = 0.38
	v.HighCapacityBonus = 1.18

	return Profile{
		Name:        "supplylord",
		Description: "Supply-chain dominator: favors high-capacity unconstrained stores, agile 4-tick contracts, proactive +2 queue priority, deep 50% shelf buffers.",
		Valuation:   v,
		Bidding: bidding.Config{
			InitialObserveDelay:   1200 * time.Millisecond,
			OpeningBidFraction:    0.18,
			RebidStepFraction:     0.15,
			Selectivity:           0.85,
			AvoidDNQ:              true,
			BargainWindowFraction: 0.35,
			TopSnipeRank:          2,
		},
		Trading: trading.Config{
			SafetyBufferFraction: 0.50,
			QueuePremium:         4,
			ProactiveQueueBump:   2,
			MaxAdaptiveBump:      9,
			PreferredMaxDuration: 4,
		},
	}
}

// proxyProfile uses deterrence jump-bidding: leaps straight to ~88% of its disciplined maxBid
// on opening to knock out lower-ceiling rivals in one shot without wasting cooldown cycles.
func proxyProfile() Profile {
	v := valuation.DefaultParams()
	v.MarginDiscount = 0.68
	v.MaxBidProfitShare = 0.52
	v.MaxBidBalanceFraction = 0.38
	v.WorkingCapitalMultiplier = 1.25
	v.MaxWorkingCapitalBalanceFraction = 0.35

	return Profile{
		Name:        "proxy",
		Description: "Deterrence jump-bidder: leaps straight to 88% of disciplined maxBid on open to knock out rivals in one shot, steady optimized trading.",
		Valuation:   v,
		Bidding: bidding.Config{
			InitialObserveDelay:   700 * time.Millisecond,
			Selectivity:           0.88,
			AvoidDNQ:              true,
			BargainWindowFraction: 0.35,
			TopSnipeRank:          2,
			BidStyle:              bidding.BidStyleProxy,
			ProxyJumpFraction:     0.88,
		},
		Trading: trading.Config{
			SafetyBufferFraction: 0.32,
			QueuePremium:         2,
			ProactiveQueueBump:   1,
			MaxAdaptiveBump:      6,
		},
	}
}

// inchwormProfile is a strict +1 Vickrey penny-pincher: starts at 0ms with no observe delay,
// opens at minBid, and counters by strictly +1 coin so it never overpays by a single coin.
func inchwormProfile() Profile {
	v := valuation.DefaultParams()
	v.MarginDiscount = 0.68
	v.MaxBidProfitShare = 0.54
	v.MaxBidBalanceFraction = 0.38
	v.WorkingCapitalMultiplier = 1.25
	v.MaxWorkingCapitalBalanceFraction = 0.35

	return Profile{
		Name:        "inchworm",
		Description: "Strict +1 penny-pincher: 0ms observe delay, opens at minBid, counters by exact +1 to pay true second-price + 1 on every win.",
		Valuation:   v,
		Bidding: bidding.Config{
			InitialObserveDelay:   -1, // Instant 0ms start to maximize +1 cycles per round
			Selectivity:           0.85,
			AvoidDNQ:              true,
			BargainWindowFraction: 0.35,
			TopSnipeRank:          2,
			BidStyle:              bidding.BidStyleIncremental,
		},
		Trading: trading.Config{
			SafetyBufferFraction: 0.30,
			QueuePremium:         2,
			MaxAdaptiveBump:      6,
		},
	}
}

// sharkProfile stays completely silent until the final buzzer window (~1.5s), giving rivals
// zero price signal, then strikes sharply (35% of remaining headroom) to steal rounds cleanly.
func sharkProfile() Profile {
	v := valuation.DefaultParams()
	v.MarginDiscount = 0.68
	v.MaxBidProfitShare = 0.56
	v.MaxBidBalanceFraction = 0.40
	v.WorkingCapitalMultiplier = 1.25
	v.MaxWorkingCapitalBalanceFraction = 0.35
	v.MultiZoneBonus = 1.10

	return Profile{
		Name:        "shark",
		Description: "Last-second ambush striker: silent for ~80% of each round, then strikes sharply inside the final ~1.5s buzzer window.",
		Valuation:   v,
		Bidding: bidding.Config{
			Selectivity:           0.82,
			AvoidDNQ:              true,
			BargainWindowFraction: 0.30,
			TopSnipeRank:          3,
			BidStyle:              bidding.BidStyleAmbush,
		},
		Trading: trading.Config{
			SafetyBufferFraction: 0.32,
			QueuePremium:         3,
			MaxAdaptiveBump:      6,
		},
	}
}

// shillProfile is an immediate 0ms pace-setter & rival budget drainer: contests almost every
// profitable store fast up to a strict 44% ROI ceiling (no top-snipe overpay) to force aggressive
// rivals to burn cash early while winning any uncontested store at high ROI.
func shillProfile() Profile {
	v := valuation.DefaultParams()
	v.MarginDiscount = 0.65
	v.MaxBidProfitShare = 0.44
	v.MaxBidBalanceFraction = 0.34
	v.WorkingCapitalMultiplier = 1.25
	v.MaxWorkingCapitalBalanceFraction = 0.35

	return Profile{
		Name:        "shill",
		Description: "0ms pace-setter & budget drainer: opens fast at 48% of cap on profitable stores to drain rival cash early, hard-stops at 44% ROI.",
		Valuation:   v,
		Bidding: bidding.Config{
			InitialObserveDelay:   -1, // Instant 0ms pace-setting bid
			OpeningBidFraction:    0.48,
			RebidStepFraction:     0.30,
			Selectivity:           0.35,
			AvoidDNQ:              true,
			BargainWindowFraction: 0.40,
			TopSnipeRank:          -1, // Never overpay past disciplined 44% ROI cap
		},
		Trading: trading.Config{
			SafetyBufferFraction: 0.30,
			QueuePremium:         2,
			MaxAdaptiveBump:      6,
		},
	}
}

// patientProfile uses a dynamic auction-progress wave curve: stingy 0.72x cap during the noisy
// first 35% of rounds, normal 1.0x mid-auction, and a 1.15x late-auction surge once rivals have
// exhausted their slots and cash (always preserving working capital and positive profit).
func patientProfile() Profile {
	v := valuation.DefaultParams()
	v.MarginDiscount = 0.68
	v.MaxBidProfitShare = 0.50
	v.MaxBidBalanceFraction = 0.36
	v.WorkingCapitalMultiplier = 1.25
	v.MaxWorkingCapitalBalanceFraction = 0.35
	v.MultiZoneBonus = 1.08

	return Profile{
		Name:        "patient",
		Description: "Dynamic late-wave bidder: stingy 0.72x cap in first 35% of auction, 1.0x mid-auction, 1.15x late surge once rivals fill up.",
		Valuation:   v,
		Bidding: bidding.Config{
			InitialObserveDelay:   1500 * time.Millisecond,
			OpeningBidFraction:    0.18,
			RebidStepFraction:     0.18,
			Selectivity:           0.85,
			AvoidDNQ:              true,
			BargainWindowFraction: 0.40,
			TopSnipeRank:          1,
			BidStyle:              bidding.BidStyleLateWave,
		},
		Trading: trading.Config{
			SafetyBufferFraction: 0.32,
			QueuePremium:         2,
			MaxAdaptiveBump:      6,
		},
	}
}
