package sim

import (
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/hackathon/playbot/internal/strategy"
)

func init() {
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError})))
}

func TestLoadGeneratedMapAndRun20HouseMatch(t *testing.T) {
	m, err := LoadMap(filepath.Join("..", "..", "..", "maps", "great-spice-basin.zip"))
	if err != nil {
		t.Fatalf("LoadMap great-spice-basin: %v", err)
	}
	if len(m.Zones) == 0 || len(m.Stores) == 0 || len(m.Suppliers) == 0 {
		t.Fatalf("empty map loaded: zones=%d stores=%d sups=%d", len(m.Zones), len(m.Stores), len(m.Suppliers))
	}

	cfg := DefaultMatchConfig(42)
	cfg.GameParams.PlayingTicks = 120
	params := strategy.DefaultExactParams()
	agents := Build20HouseField(42, NewExactAgent("exact_cand", params, strategy.OpponentPriors{}), params)

	res := RunMatch(m, cfg, agents)
	seat1 := res.ByTeam["Team-01-exact_cand"]
	t.Logf("great-spice-basin (120t): seat1 rank=%d/%d NW=%d stores=%d DNQ=%v overflow=%d stockouts=%d qExp=%d qCancLoss=%d aucSpent=%d",
		seat1.Rank, len(res.Results), seat1.FinalScore, seat1.StoresWon, seat1.DNQ,
		seat1.OverflowUnits, seat1.StockoutTicks, seat1.QueuedExpiredCount, seat1.QueuedCancelledCost, seat1.AuctionSpent)
	if seat1.DNQ {
		t.Fatalf("ExactStrategy suffered DNQ on great-spice-basin!")
	}
}

func TestPairedABExactVsLegacyAcrossDiverseMaps(t *testing.T) {
	mapFiles := []string{
		filepath.Join("..", "..", "..", "maps", "great-spice-basin.zip"),
		filepath.Join("..", "..", "..", "maps", "edge-supply-crunch.zip"),
		filepath.Join("..", "..", "..", "maps", "edge-shelf-bottleneck.zip"),
		filepath.Join("..", "..", "..", "maps", "edge-store-scarcity.zip"),
		filepath.Join("..", "..", "..", "maps", "generated", "proc-01-shelf-bottleneck.zip"),
		filepath.Join("..", "..", "..", "maps", "generated", "proc-02-balanced.zip"),
		filepath.Join("..", "..", "..", "maps", "generated", "proc-08-hub-heavy.zip"),
		filepath.Join("..", "..", "..", "maps", "generated", "proc-16-supply-crunch.zip"),
	}

	params := strategy.DefaultExactParams()
	var exactSum, legacySum int64
	var exactDNQ, legacyDNQ int
	var exactWins int
	totalMatches := 0

	for mi, mf := range mapFiles {
		m, err := LoadMap(mf)
		if err != nil {
			t.Fatalf("LoadMap %s: %v", mf, err)
		}
		for s := int64(1); s <= 3; s++ {
			seed := int64(1000*(mi+1)) + s
			cfg := DefaultMatchConfig(seed)
			cfg.GameParams.PlayingTicks = 150

			resExact := RunMatch(m, cfg, Build20HouseField(seed, NewExactAgent("exact", params, strategy.OpponentPriors{}), params))
			resLegacy := RunMatch(m, cfg, Build20HouseField(seed, NewArchetypeAgent("legacy_playbot", seed), params))

			e1 := resExact.ByTeam["Team-01-exact"]
			l1 := resLegacy.ByTeam["Team-01-legacy_playbot"]
			exactSum += e1.FinalScore
			legacySum += l1.FinalScore
			if e1.DNQ {
				exactDNQ++
				t.Logf("DNQ on map=%s seed=%d", m.Name, seed)
			}
			if l1.DNQ {
				legacyDNQ++
			}
			if !e1.DNQ && (l1.DNQ || e1.FinalScore > l1.FinalScore) {
				exactWins++
			}
			totalMatches++
		}
		fmt.Printf("Map %-28s done\n", m.Name)
	}

	gainPct := 100.0 * float64(exactSum-legacySum) / float64(max(int64(1), legacySum))
	t.Logf("PAIRED A/B (%d matches across %d maps): Exact avgNW=%d (DNQ=%d) vs Legacy avgNW=%d (DNQ=%d) | Gain=%+.2f%% | WinRate=%d/%d (%.1f%%)",
		totalMatches, len(mapFiles),
		exactSum/int64(totalMatches), exactDNQ,
		legacySum/int64(totalMatches), legacyDNQ,
		gainPct, exactWins, totalMatches, 100.0*float64(exactWins)/float64(totalMatches))

	if exactDNQ > 0 {
		t.Errorf("Expected 0 DNQ for ExactStrategy, got %d", exactDNQ)
	}
	if exactSum <= legacySum {
		t.Errorf("Expected ExactStrategy (%d) to outperform Legacy (%d)", exactSum, legacySum)
	}
}
