// Command analyze-round parses a round_N.jsonl SSE log produced by playbot --round-log
// and prints a between-round diagnostic report + optionally writes opponent_priors.json
// for Rounds 2 and 3.
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"sort"

	"github.com/hackathon/playbot/internal/client"
	"github.com/hackathon/playbot/internal/strategy"
)

type logRecord struct {
	TsMs      int64                  `json:"tsMs"`
	Tick      *client.TickEvent      `json:"tick,omitempty"`
	Auction   *client.AuctionEvent   `json:"auction,omitempty"`
	Market    *client.MarketEvent    `json:"market,omitempty"`
	Contracts *client.ContractsEvent `json:"contracts,omitempty"`
	ZoneStats *client.ZoneStatsEvent `json:"zoneStats,omitempty"`
}

type contractObs struct {
	SupplierId    int64
	OfferedPrice  int64
	DurationTicks int
	StartTick     *int64
	EndTick       int64
	EverQueued    bool
	EverActive    bool
	Cancelled     bool
	Expired       bool
}

type roundReport struct {
	MaxTick         int64
	ClosedAuctions  map[int64]*client.AuctionEvent
	AllWinBids      []int64
	FinalLB         []client.LeaderboardEntry
	WinBidsByTeam   map[string][]int64
	SnipeLeadsMs    map[string][]int64
	MaxObservedDur  int
	StockoutTicks   int
	QueuedExpired   int
	QueuedCancelled int
	StartingBalance int64
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func analyzeLog(r io.Reader) (roundReport, strategy.OpponentPriors) {
	rep := roundReport{
		ClosedAuctions: make(map[int64]*client.AuctionEvent),
		WinBidsByTeam:  make(map[string][]int64),
		SnipeLeadsMs:   make(map[string][]int64),
	}

	maxBidByTeam := make(map[string]int64)
	roundsBidByTeam := make(map[string]map[int64]bool)
	allTeams := make(map[string]bool)
	contractsById := make(map[int64]*contractObs)
	seenExpired := make(map[int64]bool)
	seenCancelled := make(map[int64]bool)

	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		var rec logRecord
		if err := json.Unmarshal(scanner.Bytes(), &rec); err != nil {
			continue
		}
		if rec.Tick != nil {
			if rec.Tick.Tick > rep.MaxTick {
				rep.MaxTick = rec.Tick.Tick
			}
			if len(rec.Tick.Leaderboard) > 0 {
				rep.FinalLB = rec.Tick.Leaderboard
				for _, e := range rec.Tick.Leaderboard {
					if e.TeamName != "" {
						allTeams[e.TeamName] = true
					}
					if (rec.Tick.Phase == "AUCTION" || rec.Tick.Phase == "LOBBY") && e.Balance > rep.StartingBalance {
						rep.StartingBalance = e.Balance
					}
				}
			}
		}
		if rec.Auction != nil {
			a := rec.Auction
			if a.CurrentLeader != "" {
				allTeams[a.CurrentLeader] = true
				if a.CurrentHighBid > maxBidByTeam[a.CurrentLeader] {
					maxBidByTeam[a.CurrentLeader] = a.CurrentHighBid
				}
				if roundsBidByTeam[a.CurrentLeader] == nil {
					roundsBidByTeam[a.CurrentLeader] = make(map[int64]bool)
				}
				roundsBidByTeam[a.CurrentLeader][a.RoundId] = true
			}
			if a.Status == "CLOSED" {
				rep.ClosedAuctions[a.RoundId] = a
				if a.CurrentLeader != "" && a.CurrentHighBid > 0 {
					rep.WinBidsByTeam[a.CurrentLeader] = append(rep.WinBidsByTeam[a.CurrentLeader], a.CurrentHighBid)
				}
			} else if a.CurrentLeader != "" && a.EndsAtEpochMs > 0 && rec.TsMs > 0 {
				lead := a.EndsAtEpochMs - rec.TsMs
				if lead >= 0 && lead <= 15000 {
					rep.SnipeLeadsMs[a.CurrentLeader] = append(rep.SnipeLeadsMs[a.CurrentLeader], lead)
				}
			}
		}
		if rec.Contracts != nil {
			for _, c := range rec.Contracts.Contracts {
				if c.DurationTicks > rep.MaxObservedDur {
					rep.MaxObservedDur = c.DurationTicks
				}
				obs, ok := contractsById[c.ContractId]
				if !ok {
					obs = &contractObs{
						SupplierId:    c.SupplierId,
						OfferedPrice:  c.OfferedPrice,
						DurationTicks: c.DurationTicks,
						EndTick:       c.EndTick,
					}
					contractsById[c.ContractId] = obs
				}
				if c.StartTick != nil {
					st := *c.StartTick
					obs.StartTick = &st
				}
				if c.Status == "QUEUED" {
					obs.EverQueued = true
				} else if c.Status == "ACTIVE" {
					obs.EverActive = true
				}
			}
			for _, id := range rec.Contracts.Expired {
				if !seenExpired[id] {
					seenExpired[id] = true
					rep.QueuedExpired++
				}
				if obs, ok := contractsById[id]; ok {
					obs.Expired = true
				}
			}
			for _, id := range rec.Contracts.Cancelled {
				if !seenCancelled[id] {
					seenCancelled[id] = true
					rep.QueuedCancelled++
				}
				if obs, ok := contractsById[id]; ok {
					obs.Cancelled = true
				}
			}
		}
		if rec.Market != nil {
			for _, st := range rec.Market.Stores {
				if st.UsedShelfSpace == 0 && rep.MaxTick >= 2 {
					rep.StockoutTicks++
				}
			}
		}
	}

	for _, a := range rep.ClosedAuctions {
		if a.CurrentHighBid > 0 {
			rep.AllWinBids = append(rep.AllWinBids, a.CurrentHighBid)
		}
	}
	sort.Slice(rep.AllWinBids, func(i, j int) bool { return rep.AllWinBids[i] < rep.AllWinBids[j] })

	priors := computeOpponentPriors(rep, allTeams, maxBidByTeam, roundsBidByTeam, contractsById)
	return rep, priors
}

func computeOpponentPriors(
	rep roundReport,
	allTeams map[string]bool,
	maxBidByTeam map[string]int64,
	roundsBidByTeam map[string]map[int64]bool,
	contractsById map[int64]*contractObs,
) strategy.OpponentPriors {
	priors := strategy.OpponentPriors{
		RivalAggression: make(map[string]float64, len(allTeams)),
	}

	// 1. Balance-normalized AuctionShadeAdjust.
	startBal := rep.StartingBalance
	if startBal <= 0 {
		startBal = 100_000
	}
	var fieldMedBid int64
	if len(rep.AllWinBids) > 0 {
		fieldMedBid = rep.AllWinBids[len(rep.AllWinBids)/2]
		ratio := float64(fieldMedBid) / float64(startBal)
		adj := clampFloat((ratio-0.35)*0.20, -0.06, 0.06)
		priors.AuctionShadeAdjust = math.Round(adj*1000) / 1000
	}

	// 2. Per-team RivalAggression fingerprinting (normalized around 1.0).
	refMed := float64(max(int64(1000), fieldMedBid))
	var allLateSnipes []int64
	for team := range allTeams {
		wins := rep.WinBidsByTeam[team]
		maxB := maxBidByTeam[team]
		roundsBid := len(roundsBidByTeam[team])

		if roundsBid == 0 && len(wins) == 0 && maxB == 0 {
			priors.RivalAggression[team] = 0.25
			continue
		}

		var refBid float64
		if len(wins) > 0 {
			var sum int64
			for _, b := range wins {
				sum += b
			}
			refBid = float64(sum) / float64(len(wins))
		} else {
			refBid = float64(maxB)
		}

		bidRatio := clampFloat(refBid/refMed, 0.25, 2.0)
		freqScore := clampFloat(float64(roundsBid)/2.0, 0.25, 1.5)
		snipeBonus := 0.0
		if leads := rep.SnipeLeadsMs[team]; len(leads) > 0 {
			cp := append([]int64(nil), leads...)
			sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
			medLead := cp[len(cp)/2]
			if medLead < 3000 {
				allLateSnipes = append(allLateSnipes, medLead)
			}
			if medLead < 900 {
				snipeBonus = 0.15
			}
		}

		agg := clampFloat(0.70*bidRatio+0.30*freqScore+snipeBonus, 0.25, 2.0)
		priors.RivalAggression[team] = math.Round(agg*1000) / 1000
	}

	// 3. SnipeWindowOffsetMs from observed rival snipe timings.
	if len(allLateSnipes) > 0 {
		sort.Slice(allLateSnipes, func(i, j int) bool { return allLateSnipes[i] < allLateSnipes[j] })
		medSnipe := allLateSnipes[len(allLateSnipes)/2]
		if medSnipe < 650 {
			priors.SnipeWindowOffsetMs = -100
		} else if medSnipe > 1500 {
			priors.SnipeWindowOffsetMs = 150
		}
	}

	// 4. InitialQueuePremium from observed supplier contract queue delays / rejections.
	minPriceBySup := make(map[int64]int64)
	for _, obs := range contractsById {
		if obs.OfferedPrice <= 0 {
			continue
		}
		if prev, ok := minPriceBySup[obs.SupplierId]; !ok || obs.OfferedPrice < prev {
			minPriceBySup[obs.SupplierId] = obs.OfferedPrice
		}
	}

	var supPremiums []int64
	premBySup := make(map[int64]int64)
	for _, obs := range contractsById {
		baseP := minPriceBySup[obs.SupplierId]
		if baseP <= 0 {
			continue
		}
		subTick := obs.EndTick - int64(obs.DurationTicks)
		delayed := obs.EverActive && obs.StartTick != nil && (*obs.StartTick-subTick) > 1
		stuckQueued := obs.EverQueued && !obs.EverActive && (obs.Cancelled || obs.Expired)

		var p int64
		if stuckQueued {
			p = (obs.OfferedPrice + 1) - baseP
		} else if delayed {
			p = obs.OfferedPrice - baseP
			if p < 1 {
				p = 1
			}
		} else {
			continue
		}
		if p > premBySup[obs.SupplierId] {
			premBySup[obs.SupplierId] = p
		}
	}
	for _, p := range premBySup {
		if p > 0 {
			supPremiums = append(supPremiums, p)
		}
	}
	if len(supPremiums) > 0 {
		sort.Slice(supPremiums, func(i, j int) bool { return supPremiums[i] < supPremiums[j] })
		medPrem := supPremiums[len(supPremiums)/2]
		if medPrem > 6 {
			medPrem = 6
		}
		priors.InitialQueuePremium = medPrem
	}

	return priors
}

func main() {
	logPath := flag.String("log", "", "Path to round_N.jsonl recorded by playbot --round-log")
	priorsOut := flag.String("write-priors", "", "Optional output path for opponent_priors.json")
	flag.Parse()

	if *logPath == "" {
		fmt.Fprintln(os.Stderr, "usage: analyze-round --log round_1.jsonl [--write-priors opponent_priors.json]")
		os.Exit(1)
	}

	f, err := os.Open(*logPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "open %s: %v\n", *logPath, err)
		os.Exit(1)
	}
	defer f.Close()

	rep, priors := analyzeLog(f)

	fmt.Printf("=== ROUND TELEMETRY SUMMARY (%s) ===\n", *logPath)
	fmt.Printf("Observed playingTicks: %d | Closed auction rounds: %d | Max contract dur seen: %d\n",
		rep.MaxTick, len(rep.ClosedAuctions), rep.MaxObservedDur)
	fmt.Printf("Our store-ticks with 0 shelf: %d | Expired contract IDs seen: %d | Cancelled IDs seen: %d\n\n",
		rep.StockoutTicks, rep.QueuedExpired, rep.QueuedCancelled)

	if len(rep.AllWinBids) > 0 {
		med := rep.AllWinBids[len(rep.AllWinBids)/2]
		fmt.Printf("Auction winning bids (%d sold): min=%d median=%d max=%d\n\n",
			len(rep.AllWinBids), rep.AllWinBids[0], med, rep.AllWinBids[len(rep.AllWinBids)-1])
	}

	if len(rep.FinalLB) > 0 {
		fmt.Println("Final Leaderboard (Top 10):")
		limit := min(10, len(rep.FinalLB))
		for i := 0; i < limit; i++ {
			e := rep.FinalLB[i]
			var spent int64
			for _, b := range rep.WinBidsByTeam[e.TeamName] {
				spent += b
			}
			medLead := int64(-1)
			if leads := rep.SnipeLeadsMs[e.TeamName]; len(leads) > 0 {
				cp := append([]int64(nil), leads...)
				sort.Slice(cp, func(a, b int) bool { return cp[a] < cp[b] })
				medLead = cp[len(cp)/2]
			}
			agg := priors.RivalAggression[e.TeamName]
			fmt.Printf("  #%2d %-22s score=%-9d bal=%-9d rev=%-9d aucSpent=%-8d medSnipeMs=%-5d agg=%.2f\n",
				i+1, e.TeamName, e.Score, e.Balance, e.TotalRevenue, spent, medLead, agg)
		}
	}

	if *priorsOut != "" {
		raw, _ := json.MarshalIndent(priors, "", "  ")
		if err := os.WriteFile(*priorsOut, raw, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "write priors %s: %v\n", *priorsOut, err)
			os.Exit(1)
		}
		fmt.Printf("\nWrote between-round priors to %s (initQueuePrem=%d shadeAdj=%+.3f snipeOff=%dms rivals=%d)\n",
			*priorsOut, priors.InitialQueuePremium, priors.AuctionShadeAdjust, priors.SnipeWindowOffsetMs, len(priors.RivalAggression))
	}
}
