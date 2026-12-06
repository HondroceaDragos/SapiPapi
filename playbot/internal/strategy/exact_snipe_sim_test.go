package strategy

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"testing"

	"github.com/hackathon/playbot/internal/client"
	"github.com/hackathon/playbot/internal/game"
)

type netProfile struct {
	name      string
	medianRTT int64
	jitterMs  int64 // p95 - median
	tickMs    int64 // auctionTicker interval
}

type snipeSimClient struct {
	serverNowMs   int64
	clockOffsetMs int64
	rttMs         int64
	jitterMs      int64
	cooldownMs    int64
	lastBidAtMs   int64
	roundEndMs    int64
	rng           *rand.Rand

	bidsSent    int
	bidsLanded  int
	bids409     int
	landMargins []int64
}

func (c *snipeSimClient) sampleOneWay() int64 {
	// Half-normal-ish positive jitter tail around medianRTT/2 so p95 ≈ median/2 + jitter/2.
	base := float64(c.rttMs) / 2.0
	sigma := float64(c.jitterMs) / 3.3
	noise := math.Abs(c.rng.NormFloat64()) * sigma
	d := int64(math.Round(base + noise))
	if d < 1 {
		d = 1
	}
	return d
}

func (c *snipeSimClient) PlaceBid(_ context.Context, _ int64, _ int64) error {
	c.bidsSent++
	c.lastBidAtMs = c.serverNowMs
	arriveMs := c.serverNowMs + c.sampleOneWay()
	if arriveMs >= c.roundEndMs {
		c.bids409++
		return &client.APIError{StatusCode: 409, Code: "ROUND_EXPIRED", Message: "Auction round already closed"}
	}
	c.bidsLanded++
	c.landMargins = append(c.landMargins, c.roundEndMs-arriveMs)
	return nil
}

func (c *snipeSimClient) SubmitContract(_ context.Context, _ client.ContractRequest) error { return nil }
func (c *snipeSimClient) CancelContract(_ context.Context, _ int64) error                 { return nil }
func (c *snipeSimClient) SetPricing(_ context.Context, _ int64, _ client.PricingRequest) error {
	return nil
}
func (c *snipeSimClient) GetStore(_ context.Context, id int64) (*client.StoreDetail, error) {
	return &client.StoreDetail{Id: id, ShelfCapacity: 200}, nil
}
func (c *snipeSimClient) GetSuppliers(_ context.Context) ([]client.Supplier, error) { return nil, nil }
func (c *snipeSimClient) ServerNowMs() int64                                        { return c.serverNowMs + c.clockOffsetMs }
func (c *snipeSimClient) RTTMs() int64                                              { return c.rttMs }
func (c *snipeSimClient) RTTJitterMs() int64                                        { return c.jitterMs }
func (c *snipeSimClient) BidCooldownMs() int64                                      { return c.cooldownMs }
func (c *snipeSimClient) CanBidNow() bool {
	return c.lastBidAtMs == 0 || (c.serverNowMs-c.lastBidAtMs) >= c.cooldownMs
}
func (c *snipeSimClient) ObserveRoundOpen(endsAtEpochMs int64, roundDurationSec int) {
	// Mirror client.go ObserveRoundOpen with one-way SSE delay error.
	// True open was endsAtEpochMs - roundDurationSec*1000; SSE arrived after sampleOneWay().
	trueOpen := endsAtEpochMs - int64(roundDurationSec)*1000
	sseDelay := c.sampleOneWay()
	// Client thinks serverNow ≈ trueOpen + rtt/2 when real serverNow is trueOpen + sseDelay.
	// So clockOffset error = (rtt/2 - sseDelay).
	c.clockOffsetMs = c.rttMs/2 - sseDelay
	_ = trueOpen
}

func TestSnipe409RateAcrossNetworkProfiles(t *testing.T) {
	profiles := []netProfile{
		{"LAN (10ms RTT, 5ms jit) @ 100ms tick", 10, 5, 100},
		{"LAN (10ms RTT, 5ms jit) @  25ms tick", 10, 5, 25},
		{"Regional WAN (60ms RTT, 20ms jit) @ 100ms tick", 60, 20, 100},
		{"Regional WAN (60ms RTT, 20ms jit) @  25ms tick", 60, 20, 25},
		{"Cross-WAN (140ms RTT, 45ms jit) @ 100ms tick", 140, 45, 100},
		{"Cross-WAN (140ms RTT, 45ms jit) @  25ms tick", 140, 45, 25},
		{"Noisy WAN (120ms RTT, 100ms jit) @ 100ms tick", 120, 100, 100},
		{"Noisy WAN (120ms RTT, 100ms jit) @  25ms tick", 120, 100, 25},
	}

	const trials = 1000
	gp := DefaultExprConfig().Game
	suppliers := []client.Supplier{{Id: 1, ProductCategory: "SPICE", QualityTier: "STD", PricePerUnit: 20, CapacityPerTick: 500}}

	fmt.Printf("\n%-46s | %7s | %7s | %8s | %8s | %9s\n",
		"Profile", "Shot1%", "409%", "Shot2OK%", "Shot2409", "AvgMargin")
	fmt.Println("---------------------------------------------------------------------------------------------------------")

	for pi, prof := range profiles {
		rng := rand.New(rand.NewSource(int64(9000 + pi)))
		var shot1Land, shot1_409, shot2Land, shot2_409, shot2NoFire int
		var marginSum int64
		var marginCnt int

		for tr := 0; tr < trials; tr++ {
			roundStart := int64(10_000)
			roundEnd := roundStart + 4_000

			sc := &snipeSimClient{
				rttMs:      prof.medianRTT,
				jitterMs:   prof.jitterMs,
				cooldownMs: 500,
				roundEndMs: roundEnd,
				rng:        rng,
			}
			gs := game.New("alpha", 100000, suppliers)
			gs.ApplyGameState(&client.GameStateInfo{
				Phase:            "AUCTION",
				TeamDisplayNames: map[string]string{"alpha": "Alpha", "beta": "Beta"},
				AuctionSettings: &client.AuctionSettings{
					StartingBalance:      100000,
					RoundDurationSeconds: 4,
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
				RoundId: 1, StoreName: "S1", ShelfCapacity: 200,
				CurrentLeader: "beta", CurrentHighBid: 1000, EndsAtEpochMs: roundEnd, Status: "OPEN",
			}})

			strat := NewExact(gp, DefaultExactParams(), OpponentPriors{}, sc, gs)
			// Random ticker phase offset in [0, prof.tickMs)
			phase := rng.Int63n(prof.tickMs)
			shot1Done := false

			for now := roundStart + phase; now < roundEnd+50; now += prof.tickMs {
				sc.serverNowMs = now
				beforeSent := sc.bidsSent
				before409 := sc.bids409
				strat.OnTick(context.Background())

				if sc.bidsSent > beforeSent {
					is409 := sc.bids409 > before409
					if !shot1Done {
						shot1Done = true
						if is409 {
							shot1_409++
						} else {
							shot1Land++
							// Simulate rival counter-bidding immediately after Shot 1 so Shot 2 is needed!
							gs.Apply(client.Event{Auction: &client.AuctionEvent{
								RoundId: 1, StoreName: "S1", ShelfCapacity: 200,
								CurrentLeader: "beta", CurrentHighBid: 5000, EndsAtEpochMs: roundEnd, Status: "OPEN",
							}})
						}
					} else {
						if is409 {
							shot2_409++
						} else {
							shot2Land++
						}
						break
					}
				}
			}
			if shot1Done && shot2Land+shot2_409 < shot1Land {
				shot2NoFire++
			}
			for _, m := range sc.landMargins {
				marginSum += m
				marginCnt++
			}
		}

		totalBids := shot1Land + shot1_409 + shot2Land + shot2_409
		rate409 := 100.0 * float64(shot1_409+shot2_409) / float64(max(1, totalBids))
		s1Pct := 100.0 * float64(shot1Land) / float64(trials)
		s2OkPct := 100.0 * float64(shot2Land) / float64(max(1, shot1Land))
		s2_409Pct := 100.0 * float64(shot2_409) / float64(max(1, shot1Land))
		avgM := float64(marginSum) / float64(max(1, marginCnt))
		fmt.Printf("%-46s | %6.1f%% | %6.2f%% | %7.1f%% | %7.2f%% | %7.1fms\n",
			prof.name, s1Pct, rate409, s2OkPct, s2_409Pct, avgM)
	}
}
