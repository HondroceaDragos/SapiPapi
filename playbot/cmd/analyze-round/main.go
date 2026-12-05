// Command analyze-round parses a round_N.jsonl SSE log produced by playbot --round-log
// and prints a between-round diagnostic report + optionally writes opponent_priors.json
// for Rounds 2 and 3.
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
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

	var maxTick int64
	var finalLB []client.LeaderboardEntry
	closedAuctions := make(map[int64]*client.AuctionEvent)
	snipeLeadsMs := make(map[string][]int64) // team -> ms before close of leading bids
	winBidsByTeam := make(map[string][]int64)
	queuedExpired := 0
	queuedCancelled := 0
	maxObservedDur := 0
	stockoutTicks := 0

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		var rec logRecord
		if err := json.Unmarshal(scanner.Bytes(), &rec); err != nil {
			continue
		}
		if rec.Tick != nil {
			if rec.Tick.Tick > maxTick {
				maxTick = rec.Tick.Tick
			}
			if len(rec.Tick.Leaderboard) > 0 {
				finalLB = rec.Tick.Leaderboard
			}
		}
		if rec.Auction != nil {
			a := rec.Auction
			if a.Status == "CLOSED" {
				closedAuctions[a.RoundId] = a
				if a.CurrentLeader != "" && a.CurrentHighBid > 0 {
					winBidsByTeam[a.CurrentLeader] = append(winBidsByTeam[a.CurrentLeader], a.CurrentHighBid)
				}
			} else if a.CurrentLeader != "" && a.EndsAtEpochMs > 0 && rec.TsMs > 0 {
				lead := a.EndsAtEpochMs - rec.TsMs
				if lead >= 0 && lead <= 15000 {
					snipeLeadsMs[a.CurrentLeader] = append(snipeLeadsMs[a.CurrentLeader], lead)
				}
			}
		}
		if rec.Contracts != nil {
			for _, c := range rec.Contracts.Contracts {
				if c.DurationTicks > maxObservedDur {
					maxObservedDur = c.DurationTicks
				}
			}
			queuedExpired += len(rec.Contracts.Expired)
			queuedCancelled += len(rec.Contracts.Cancelled)
		}
		if rec.Market != nil {
			for _, st := range rec.Market.Stores {
				if st.UsedShelfSpace == 0 && maxTick >= 2 {
					stockoutTicks++
				}
			}
		}
	}

	fmt.Printf("=== ROUND TELEMETRY SUMMARY (%s) ===\n", *logPath)
	fmt.Printf("Observed playingTicks: %d | Closed auction rounds: %d | Max contract dur seen: %d\n",
		maxTick, len(closedAuctions), maxObservedDur)
	fmt.Printf("Our store-ticks with 0 shelf: %d | Expired contract IDs seen: %d | Cancelled IDs seen: %d\n\n",
		stockoutTicks, queuedExpired, queuedCancelled)

	// Auction clearing price statistics
	var allWinBids []int64
	for _, a := range closedAuctions {
		if a.CurrentHighBid > 0 {
			allWinBids = append(allWinBids, a.CurrentHighBid)
		}
	}
	sort.Slice(allWinBids, func(i, j int) bool { return allWinBids[i] < allWinBids[j] })
	if len(allWinBids) > 0 {
		med := allWinBids[len(allWinBids)/2]
		fmt.Printf("Auction winning bids (%d sold): min=%d median=%d max=%d\n\n",
			len(allWinBids), allWinBids[0], med, allWinBids[len(allWinBids)-1])
	}

	// Per-house leaderboard & auction spend
	if len(finalLB) > 0 {
		fmt.Println("Final Leaderboard (Top 10):")
		limit := min(10, len(finalLB))
		for i := 0; i < limit; i++ {
			e := finalLB[i]
			var spent int64
			for _, b := range winBidsByTeam[e.TeamName] {
				spent += b
			}
			medLead := int64(-1)
			if leads := snipeLeadsMs[e.TeamName]; len(leads) > 0 {
				sort.Slice(leads, func(a, b int) bool { return leads[a] < leads[b] })
				medLead = leads[len(leads)/2]
			}
			fmt.Printf("  #%2d %-22s score=%-9d bal=%-9d rev=%-9d aucSpent=%-8d medSnipeMs=%d\n",
				i+1, e.TeamName, e.Score, e.Balance, e.TotalRevenue, spent, medLead)
		}
	}

	if *priorsOut != "" {
		priors := strategy.OpponentPriors{
			RivalAggression: make(map[string]float64),
		}
		if len(allWinBids) > 0 {
			med := allWinBids[len(allWinBids)/2]
			if med > 70_000 {
				priors.AuctionShadeAdjust = 0.04
			} else if med < 25_000 {
				priors.AuctionShadeAdjust = -0.04
			}
		}
		raw, _ := json.MarshalIndent(priors, "", "  ")
		if err := os.WriteFile(*priorsOut, raw, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "write priors %s: %v\n", *priorsOut, err)
			os.Exit(1)
		}
		fmt.Printf("\nWrote between-round priors to %s\n", *priorsOut)
	}
}
