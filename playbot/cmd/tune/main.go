// Command tune optimizes ExactStrategy's dimensionless hyperparameters using
// parallel Cross-Entropy Method (CEM) on the headless Go simulator across
// strictly disjoint Train / Validation / Locked Test+Stress map splits.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"sync"
	"time"

	"github.com/hackathon/playbot/internal/sim"
	"github.com/hackathon/playbot/internal/strategy"
)

type paramSpec struct {
	Name string
	Lo   float64
	Hi   float64
}

var specs = []paramSpec{
	{"base_auction_shade", 0.45, 0.88},
	{"option_value_weight", 0.0, 1.0},
	{"snipe_step_frac", 0.10, 0.70},
	{"working_cap_ticks", 2.0, 9.0},
	{"rating_shadow_horizon", 15.0, 150.0},
	{"rating_shadow_scale", 0.3, 2.0},
	{"safety_buffer_frac", 0.02, 0.35},
	{"queued_act_weight", 0.10, 0.75},
	{"stuck_cancel_ticks", 1.0, 5.0},
	{"early_duration_cap", 4.0, 25.0},
	{"queue_bump_step", 1.0, 5.0},
	{"queue_decay_ticks", 2.0, 8.0},
}

func vecToParams(v []float64) strategy.ExactParams {
	p := strategy.DefaultExactParams()
	p.BaseAuctionShade = clamp(v[0], specs[0].Lo, specs[0].Hi)
	p.OptionValueWeight = clamp(v[1], specs[1].Lo, specs[1].Hi)
	p.SnipeStepFrac = clamp(v[2], specs[2].Lo, specs[2].Hi)
	p.WorkingCapTicks = clamp(v[3], specs[3].Lo, specs[3].Hi)
	p.RatingShadowHorizon = clamp(v[4], specs[4].Lo, specs[4].Hi)
	p.RatingShadowScale = clamp(v[5], specs[5].Lo, specs[5].Hi)
	p.SafetyBufferFrac = clamp(v[6], specs[6].Lo, specs[6].Hi)
	p.QueuedActWeight = clamp(v[7], specs[7].Lo, specs[7].Hi)
	p.StuckCancelTicks = int(math.Round(clamp(v[8], specs[8].Lo, specs[8].Hi)))
	p.EarlyDurationCap = int(math.Round(clamp(v[9], specs[9].Lo, specs[9].Hi)))
	p.QueueBumpStep = int64(math.Round(clamp(v[10], specs[10].Lo, specs[10].Hi)))
	p.QueueDecayTicks = int(math.Round(clamp(v[11], specs[11].Lo, specs[11].Hi)))
	return p
}

func paramsToVec(p strategy.ExactParams) []float64 {
	return []float64{
		p.BaseAuctionShade,
		p.OptionValueWeight,
		p.SnipeStepFrac,
		p.WorkingCapTicks,
		p.RatingShadowHorizon,
		p.RatingShadowScale,
		p.SafetyBufferFrac,
		p.QueuedActWeight,
		float64(p.StuckCancelTicks),
		float64(p.EarlyDurationCap),
		float64(p.QueueBumpStep),
		float64(p.QueueDecayTicks),
	}
}

type evalStats struct {
	NormRatio float64
	AvgNW     float64
	AvgRank   float64
	DNQCount  int
	Matches   int
}

func evalParams(maps []*sim.MapSpec, params, frozen strategy.ExactParams, ticks int64, seedBase int64, workers int) evalStats {
	type job struct {
		m    *sim.MapSpec
		seed int64
	}
	jobs := make(chan job, len(maps))
	for i, m := range maps {
		jobs <- job{m: m, seed: seedBase + int64(i)*17}
	}
	close(jobs)

	var mu sync.Mutex
	var ratioSum, nwSum, rankSum float64
	var dnqCount, matchCount int

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				cfg := sim.DefaultMatchConfig(j.seed)
				cfg.GameParams.PlayingTicks = ticks
				agents := sim.Build20HouseField(j.seed, sim.NewExactAgent("cand", params, strategy.OpponentPriors{}), frozen)
				res := sim.RunMatch(j.m, cfg, agents)
				s1 := res.ByTeam["Team-01-cand"]

				// Compute median field NW (non-DNQ) for normalized ratio.
				var scores []int64
				for _, r := range res.Results {
					if !r.DNQ {
						scores = append(scores, r.FinalScore)
					}
				}
				sort.Slice(scores, func(a, b int) bool { return scores[a] < scores[b] })
				med := int64(100_000)
				if len(scores) > 0 {
					med = scores[len(scores)/2]
				}
				if med < 1 {
					med = 1
				}

				mu.Lock()
				if s1.DNQ {
					dnqCount++
					ratioSum -= 2.0 // Heavy hard-constraint penalty for DNQ
				} else {
					ratioSum += float64(s1.FinalScore) / float64(med)
				}
				nwSum += float64(s1.FinalScore)
				rankSum += float64(s1.Rank)
				matchCount++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	n := float64(max(1, matchCount))
	return evalStats{
		NormRatio: ratioSum / n,
		AvgNW:     nwSum / n,
		AvgRank:   rankSum / n,
		DNQCount:  dnqCount,
		Matches:   matchCount,
	}
}

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError})))

	mapsDir := flag.String("maps-dir", "../maps", "Path to maps directory")
	gens := flag.Int("gens", 6, "Number of CEM generations")
	popSize := flag.Int("pop", 12, "Candidates per generation")
	elites := flag.Int("elites", 4, "Top elites per generation")
	ticks := flag.Int64("ticks", 150, "Playing ticks per simulated match during tuning")
	outPath := flag.String("out", "tuned_exact_params.json", "Output JSON path for best ExactParams")
	flag.Parse()

	genFiles, err := filepath.Glob(filepath.Join(*mapsDir, "generated", "proc-*.zip"))
	if err != nil || len(genFiles) < 20 {
		fmt.Fprintf(os.Stderr, "expected generated maps in %s/generated, found %d (err=%v)\n", *mapsDir, len(genFiles), err)
		os.Exit(1)
	}
	sort.Strings(genFiles)

	loadAll := func(paths []string) []*sim.MapSpec {
		var out []*sim.MapSpec
		for _, p := range paths {
			if m, err := sim.LoadMap(p); err == nil {
				out = append(out, m)
			}
		}
		return out
	}

	// Strictly disjoint Train / Val / Test+Stress splits!
	// Pick 8 diverse train maps (every 3rd from proc-01..24) for fast CEM iterations,
	// 10 Val maps (proc-25..34), and Test+Stress (proc-40..45 + edge maps).
	var trainPaths []string
	for i := 0; i < 24 && i < len(genFiles); i += 3 {
		trainPaths = append(trainPaths, genFiles[i])
	}
	valPaths := genFiles[24:min(34, len(genFiles))]
	testPaths := append([]string{}, genFiles[39:min(45, len(genFiles))]...)
	for _, edge := range []string{"great-spice-basin.zip", "edge-supply-crunch.zip", "edge-shelf-bottleneck.zip", "edge-store-scarcity.zip"} {
		ep := filepath.Join(*mapsDir, edge)
		if _, err := os.Stat(ep); err == nil {
			testPaths = append(testPaths, ep)
		}
	}

	trainMaps := loadAll(trainPaths)
	valMaps := loadAll(valPaths)
	testMaps := loadAll(testPaths)

	workers := runtime.NumCPU()
	fmt.Printf("Loaded maps: train=%d val=%d test+stress=%d | workers=%d | ticks=%d\n",
		len(trainMaps), len(valMaps), len(testMaps), workers, *ticks)

	frozen := strategy.DefaultExactParams()
	baseTrain := evalParams(trainMaps, frozen, frozen, *ticks, 100, workers)
	baseVal := evalParams(valMaps, frozen, frozen, *ticks, 200, workers)
	fmt.Printf("Baseline DefaultExactParams: train ratio=%.4f avgNW=%.0f rank=%.2f DNQ=%d | val ratio=%.4f avgNW=%.0f rank=%.2f DNQ=%d\n",
		baseTrain.NormRatio, baseTrain.AvgNW, baseTrain.AvgRank, baseTrain.DNQCount,
		baseVal.NormRatio, baseVal.AvgNW, baseVal.AvgRank, baseVal.DNQCount)

	mean := paramsToVec(frozen)
	std := make([]float64, len(specs))
	for i, sp := range specs {
		std[i] = 0.22 * (sp.Hi - sp.Lo)
	}

	bestVec := append([]float64{}, mean...)
	bestValScore := baseVal.NormRatio
	bestParams := frozen

	rng := rand.New(rand.NewSource(20261205))
	start := time.Now()

	for g := 1; g <= *gens; g++ {
		type cand struct {
			vec   []float64
			stats evalStats
		}
		cands := make([]cand, 0, *popSize)
		// Always include current mean as candidate 0.
		cands = append(cands, cand{vec: append([]float64{}, mean...)})
		for k := 1; k < *popSize; k++ {
			v := make([]float64, len(specs))
			for i, sp := range specs {
				v[i] = clamp(mean[i]+rng.NormFloat64()*std[i], sp.Lo, sp.Hi)
			}
			cands = append(cands, cand{vec: v})
		}

		for i := range cands {
			cands[i].stats = evalParams(trainMaps, vecToParams(cands[i].vec), frozen, *ticks, 100+int64(g)*7, workers)
		}
		sort.Slice(cands, func(i, j int) bool {
			return cands[i].stats.NormRatio > cands[j].stats.NormRatio
		})

		// Update CEM mean & std from top elites.
		el := min(*elites, len(cands))
		newMean := make([]float64, len(specs))
		for k := 0; k < el; k++ {
			for i := range specs {
				newMean[i] += cands[k].vec[i] / float64(el)
			}
		}
		newStd := make([]float64, len(specs))
		for k := 0; k < el; k++ {
			for i := range specs {
				d := cands[k].vec[i] - newMean[i]
				newStd[i] += d * d / float64(el)
			}
		}
		for i, sp := range specs {
			mean[i] = 0.7*newMean[i] + 0.3*mean[i]
			s := math.Sqrt(newStd[i])
			minS := 0.04 * (sp.Hi - sp.Lo)
			if s < minS {
				s = minS
			}
			std[i] = 0.7*s + 0.3*std[i]
		}

		// Validate top candidate of this generation on Val split.
		topP := vecToParams(cands[0].vec)
		valSt := evalParams(valMaps, topP, frozen, *ticks, 200, workers)
		fmt.Printf("Gen %d/%d (%.1fs): trainBest ratio=%.4f rank=%.2f DNQ=%d | val ratio=%.4f avgNW=%.0f rank=%.2f DNQ=%d\n",
			g, *gens, time.Since(start).Seconds(),
			cands[0].stats.NormRatio, cands[0].stats.AvgRank, cands[0].stats.DNQCount,
			valSt.NormRatio, valSt.AvgNW, valSt.AvgRank, valSt.DNQCount)

		if valSt.DNQCount == 0 && valSt.NormRatio > bestValScore {
			bestValScore = valSt.NormRatio
			bestVec = append([]float64{}, cands[0].vec...)
			bestParams = topP
		}
	}

	// Final locked Test + Stress evaluation (Default vs Tuned).
	baseTest := evalParams(testMaps, frozen, frozen, *ticks, 300, workers)
	tunedTest := evalParams(testMaps, bestParams, frozen, *ticks, 300, workers)
	fmt.Printf("\n=== LOCKED TEST + STRESS (%d maps) ===\n", len(testMaps))
	fmt.Printf("Default: ratio=%.4f avgNW=%.0f avgRank=%.2f DNQ=%d\n", baseTest.NormRatio, baseTest.AvgNW, baseTest.AvgRank, baseTest.DNQCount)
	fmt.Printf("Tuned:   ratio=%.4f avgNW=%.0f avgRank=%.2f DNQ=%d (NW delta=%+.2f%%)\n",
		tunedTest.NormRatio, tunedTest.AvgNW, tunedTest.AvgRank, tunedTest.DNQCount,
		100.0*(tunedTest.AvgNW-baseTest.AvgNW)/math.Max(1.0, baseTest.AvgNW))

	_ = bestVec
	raw, _ := json.MarshalIndent(bestParams, "", "  ")
	if err := os.WriteFile(*outPath, raw, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write %s: %v\n", *outPath, err)
		os.Exit(1)
	}
	fmt.Printf("Wrote best params to %s:\n%s\n", *outPath, string(raw))
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
