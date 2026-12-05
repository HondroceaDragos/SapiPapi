package sim

import (
	"context"
	"math"
	"math/rand"
	"sort"

	"github.com/hackathon/playbot/internal/client"
	"github.com/hackathon/playbot/internal/game"
	"github.com/hackathon/playbot/internal/strategy"
)

// ExactAgent wraps our real strategy.ExactStrategy inside the headless simulator.
type ExactAgent struct {
	label  string
	params strategy.ExactParams
	priors strategy.OpponentPriors
	strat  *strategy.ExactStrategy
}

func NewExactAgent(label string, params strategy.ExactParams, priors strategy.OpponentPriors) *ExactAgent {
	return &ExactAgent{label: label, params: params, priors: priors}
}

func (a *ExactAgent) Name() string { return a.label }

func (a *ExactAgent) Init(_ string, state *game.State, ac strategy.ActionClient, cfg MatchConfig) {
	a.strat = strategy.NewExact(cfg.GameParams, a.params, a.priors, ac, state)
}

func (a *ExactAgent) OnStep(ctx context.Context) {
	a.strat.OnTick(ctx)
}

// ArchetypeAgent implements diverse rival & adversarial archetypes from Section 4.2:
// - "legacy_playbot": mimics old playbot (40-tick bid cap, dur=ticksLeft, endgame dump, fixed queue_premium=2)
// - "whale_sniper": bids up to 0.90*V_gross in final 300ms
// - "drill_hoarder": locks cheap drills on Tick 1 at pricePerUnit + random(1..6) for maxDuration
// - "undercutter": aggressive price slasher (p = c_min + 2..5)
// - "greedy_muncher": high prices, high markup, big contracts
// - "steady_grower": conservative bidding, medium pricing, long contracts
// - "predatory_spoofer": alternates c_min+1 and 1_000_000 at zero stock
type ArchetypeAgent struct {
	kind         string
	rng          *rand.Rand
	state        *game.State
	ac           strategy.ActionClient
	cfg          MatchConfig
	lastTick     int64
	hoardPremium int64
}

func NewArchetypeAgent(kind string, seed int64) *ArchetypeAgent {
	r := rand.New(rand.NewSource(seed))
	return &ArchetypeAgent{
		kind:         kind,
		rng:          r,
		hoardPremium: int64(1 + r.Intn(6)),
	}
}

func (a *ArchetypeAgent) Name() string { return a.kind }

func (a *ArchetypeAgent) Init(_ string, state *game.State, ac strategy.ActionClient, cfg MatchConfig) {
	a.state = state
	a.ac = ac
	a.cfg = cfg
}

func (a *ArchetypeAgent) OnStep(ctx context.Context) {
	snap := a.state.Snapshot()
	switch snap.Phase {
	case "LOBBY":
		for id, ws := range snap.WorldStores {
			if ws.ShelfCapacity == 0 {
				if d, err := a.ac.GetStore(ctx, id); err == nil {
					a.state.ApplyStoreDetail(d)
				}
			}
		}
	case "AUCTION":
		a.onAuction(ctx, snap)
	case "PLAYING":
		if snap.Tick <= a.lastTick {
			return
		}
		a.lastTick = snap.Tick
		a.onPlaying(ctx, snap)
	}
}

func (a *ArchetypeAgent) onAuction(ctx context.Context, snap game.Snapshot) {
	ev := snap.ActiveAuction()
	if ev == nil || ev.Status == "CLOSED" || ev.CurrentLeader == snap.TeamName {
		return
	}
	if snap.WonStores >= a.cfg.MaxStoresPerTeam || !a.ac.CanBidNow() {
		return
	}
	msLeft := ev.EndsAtEpochMs - a.ac.ServerNowMs()
	if msLeft < 150 {
		return
	}
	// Sniper/whale waits until last 500ms; others bid within last 2500ms (or immediately on 0 bid for legacy).
	if a.kind == "whale_sniper" && msLeft > 500 {
		return
	}
	if a.kind != "legacy_playbot" && msLeft > 2500 {
		return
	}

	gp := a.cfg.GameParams
	avgCost := avgCostOf(snap.Suppliers)
	pRes := gp.DemandElasticityK * avgCost
	pStar := (pRes + avgCost) / 2.0
	margin := math.Max(1.0, pStar-avgCost)

	// Estimate per-tick profit of this store.
	sid := snap.StoresByName[ev.StoreName]
	var popShare float64
	for _, z := range snap.Zones {
		for _, st := range z.Stores {
			if st.StoreId == sid {
				popShare += float64(z.Population) / math.Max(1.0, float64(len(z.Stores)))
				break
			}
		}
	}
	estDemand := popShare * gp.DemandPerCustomer * math.Max(0, 1.0-pStar/pRes)
	if ev.ShelfCapacity > 0 && estDemand > float64(ev.ShelfCapacity) {
		estDemand = float64(ev.ShelfCapacity)
	}

	var maxVal float64
	switch a.kind {
	case "legacy_playbot":
		// Legacy bug: min(playingTicks, 40) * 0.35 cap!
		maxVal = estDemand * margin * math.Min(float64(gp.PlayingTicks), 40.0) * 0.35
	case "whale_sniper":
		maxVal = estDemand * margin * float64(gp.PlayingTicks-2) * 0.88
	case "greedy_muncher":
		maxVal = estDemand * margin * float64(gp.PlayingTicks-2) * 0.65
	case "drill_hoarder":
		maxVal = estDemand * margin * float64(gp.PlayingTicks-2) * 0.55
	case "steady_grower":
		maxVal = estDemand * margin * float64(gp.PlayingTicks-2) * 0.45
	default:
		maxVal = estDemand * margin * float64(gp.PlayingTicks-2) * 0.50
	}

	// Reserve some working capital.
	reserve := int64(math.Ceil(estDemand * avgCost * 4.0))
	if a.kind == "whale_sniper" {
		reserve = int64(math.Ceil(estDemand * avgCost * 2.0))
	}
	afford := snap.Balance - reserve
	val := int64(math.Floor(maxVal))
	if val > afford {
		val = afford
	}
	if val < a.cfg.MinBid || ev.CurrentHighBid >= val {
		return
	}
	bid := ev.CurrentHighBid + max(int64(1), (val-ev.CurrentHighBid)/5)
	if bid < a.cfg.MinBid {
		bid = a.cfg.MinBid
	}
	if bid > val {
		bid = val
	}
	_ = a.ac.PlaceBid(ctx, ev.RoundId, bid)
}

func (a *ArchetypeAgent) onPlaying(ctx context.Context, snap game.Snapshot) {
	if len(snap.MyStores) == 0 || len(snap.Suppliers) == 0 {
		return
	}
	gp := a.cfg.GameParams
	T := gp.PlayingTicks
	L := T - snap.Tick
	avgCost := avgCostOf(snap.Suppliers)
	minCost := minCostOf(snap.Suppliers)
	pRes := gp.DemandElasticityK * avgCost
	pStar := (pRes + avgCost) / 2.0
	sku := client.PricingRequest{
		ProductCategory: snap.Suppliers[0].ProductCategory,
		QualityTier:     snap.Suppliers[0].QualityTier,
	}

	// 1. Pricing
	for _, ms := range snap.MyStores {
		var p int64
		if ms.UsedShelfSpace <= 0 && a.kind == "predatory_spoofer" {
			p = 1_000_000
		} else if ms.UsedShelfSpace <= 0 && a.kind == "legacy_playbot" {
			p = int64(math.Ceil(pRes))
		} else {
			switch a.kind {
			case "undercutter":
				p = minCost + 3 + int64(a.rng.Intn(4))
			case "predatory_spoofer":
				p = minCost + 1
			case "greedy_muncher":
				p = int64(math.Round(pStar + 4))
			case "legacy_playbot":
				if L <= 3 {
					// Legacy bug: dumps inventory near minCost + 2!
					p = minCost + 2
				} else {
					p = int64(math.Round(pStar))
					if float64(snap.Tick) > 0.70*float64(T) {
						p += 3
					}
				}
			default:
				p = int64(math.Round(pStar))
			}
		}
		if p < 1 {
			p = 1
		}
		sku.Price = p
		_ = a.ac.SetPricing(ctx, ms.StoreId, sku)
	}

	// 2. Contracts
	if L <= 1 {
		return
	}
	fracCap := int(math.Floor(float64(T) * gp.MaxContractDurationFraction))
	dMax := max(1, min(int(T), fracCap))

	// Cancel stuck queued contracts for legacy/others.
	for _, c := range snap.Contracts {
		if c.Status == "QUEUED" && (c.EndTick <= snap.Tick+1 || snap.Tick-(c.EndTick-int64(c.DurationTicks)) >= 3) {
			_ = a.ac.CancelContract(ctx, c.ContractId)
		}
	}

	sups := append([]client.Supplier{}, snap.Suppliers...)
	sort.Slice(sups, func(i, j int) bool { return sups[i].PricePerUnit < sups[j].PricePerUnit })

	cash := snap.Balance
	for _, ms := range snap.MyStores {
		// Check incoming active+queued.
		incoming := 0
		for _, c := range snap.Contracts {
			if c.StoreId == ms.StoreId && (c.Status == "ACTIVE" || c.Status == "QUEUED") && c.EndTick >= snap.Tick+2 {
				incoming += c.QuantityPerTick
			}
		}
		target := ms.ShelfCapacity / 2
		if target < 10 {
			target = 10
		}
		need := target - incoming
		if ms.UsedShelfSpace > target {
			need -= (ms.UsedShelfSpace - target) / 2
		}
		if need <= 0 {
			continue
		}

		// Legacy uses dur = min(dMax, L) (bug #8!), others use dMax or L.
		dur := min(dMax, int(L))
		if a.kind == "steady_grower" && dur > 10 {
			dur = 10
		}
		if dur < 2 {
			dur = 2
		}

		for _, sup := range sups {
			if need <= 0 {
				break
			}
			free := sup.CapacityPerTick - sup.UsedCapacity
			var offer int64
			var qty int
			if free > 0 {
				qty = min(need, free)
				offer = sup.PricePerUnit
				if a.kind == "drill_hoarder" && snap.Tick <= 2 {
					offer = sup.PricePerUnit + a.hoardPremium
				}
			} else if a.kind == "drill_hoarder" || a.kind == "legacy_playbot" || a.kind == "greedy_muncher" {
				qty = min(need, sup.CapacityPerTick/2)
				if qty <= 0 {
					continue
				}
				switch a.kind {
				case "drill_hoarder":
					offer = sup.PricePerUnit + a.hoardPremium
				case "legacy_playbot":
					offer = sup.PricePerUnit + 2 // Fixed queue_premium: 2!
				default:
					offer = sup.PricePerUnit + 3
				}
			} else {
				continue
			}
			if offer*int64(qty)*int64(dur) > cash {
				qty = int(cash / max(int64(1), offer*int64(dur)))
			}
			if qty <= 0 {
				continue
			}
			if err := a.ac.SubmitContract(ctx, client.ContractRequest{
				SupplierId:      sup.Id,
				StoreId:         ms.StoreId,
				QuantityPerTick: qty,
				OfferedPrice:    offer,
				DurationTicks:   dur,
			}); err == nil {
				cash -= offer * int64(qty) * int64(dur)
				need -= qty
			}
		}
	}
}

func avgCostOf(sups []client.Supplier) float64 {
	if len(sups) == 0 {
		return 20
	}
	var sum int64
	for _, s := range sups {
		sum += s.PricePerUnit
	}
	return float64(sum) / float64(len(sups))
}

func minCostOf(sups []client.Supplier) int64 {
	if len(sups) == 0 {
		return 10
	}
	m := sups[0].PricePerUnit
	for _, s := range sups[1:] {
		if s.PricePerUnit < m {
			m = s.PricePerUnit
		}
	}
	return m
}

// Build20HouseField creates a diverse 19-opponent field (Section 4.2) for seat 2..20,
// capping self-copies at <= 3 seats so tuning never overfits to self-play!
func Build20HouseField(seed int64, seat1 Agent, frozenParams strategy.ExactParams) []Agent {
	rng := rand.New(rand.NewSource(seed))
	agents := make([]Agent, 0, 20)
	agents = append(agents, seat1)

	// 3 frozen copies of ExactStrategy (<= 15% of field)
	for i := 0; i < 3; i++ {
		agents = append(agents, NewExactAgent("frozen_exact", frozenParams, strategy.OpponentPriors{}))
	}
	// 4 adversarial exploiters
	agents = append(agents, NewArchetypeAgent("whale_sniper", rng.Int63()))
	agents = append(agents, NewArchetypeAgent("whale_sniper", rng.Int63()))
	agents = append(agents, NewArchetypeAgent("drill_hoarder", rng.Int63()))
	agents = append(agents, NewArchetypeAgent("predatory_spoofer", rng.Int63()))
	// 12 mixed scripted archetypes
	pool := []string{"legacy_playbot", "undercutter", "greedy_muncher", "steady_grower", "drill_hoarder"}
	for len(agents) < 20 {
		kind := pool[rng.Intn(len(pool))]
		agents = append(agents, NewArchetypeAgent(kind, rng.Int63()))
	}
	return agents
}
