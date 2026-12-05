// Command train fits a RandomForest contract model on JSONL experience data
// collected from local matches and saves the trained forest to JSON.
package main

import (
	"flag"
	"fmt"
	"math"
	"math/rand"
	"os"

	"github.com/hackathon/playbot/internal/ml"
)

func main() {
	dataPath := flag.String("data", "training_data.jsonl", "Input JSONL dataset path")
	outPath := flag.String("out", "contract_forest.json", "Output trained Random Forest JSON path")
	optOutPath := flag.String("opt-out", "optimized_params.json", "Output recursive-descent optimized parameters JSON path")
	optDepth := flag.Int("opt-depth", 8, "Maximum recursion depth for coordinate descent parameter optimization")
	numTrees := flag.Int("trees", 25, "Number of trees in the Random Forest")
	maxDepth := flag.Int("depth", 6, "Maximum tree depth")
	minLeaf := flag.Int("min-leaf", 3, "Minimum samples per leaf")
	seed := flag.Int64("seed", 42, "Random seed")
	flag.Parse()

	samples, records, err := ml.LoadExperiences(*dataPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to load %q: %v\n", *dataPath, err)
		os.Exit(1)
	}
	if len(samples) < 5 {
		fmt.Fprintf(os.Stderr, "need at least 5 samples to train, got %d\n", len(samples))
		os.Exit(1)
	}

	mistakes := 0
	minR, maxR, sumR := samples[0].Target, samples[0].Target, 0.0
	for i, s := range samples {
		if records[i].Outcome.HasMistake() {
			mistakes++
		}
		if s.Target < minR {
			minR = s.Target
		}
		if s.Target > maxR {
			maxR = s.Target
		}
		sumR += s.Target
	}
	fmt.Printf("Loaded %d samples (%d with penalized mistakes) from %s\n", len(samples), mistakes, *dataPath)
	fmt.Printf("Target reward stats: min=%.2f, mean=%.2f, max=%.2f\n", minR, sumR/float64(len(samples)), maxR)

	// 80/20 holdout evaluation to check generalization.
	rng := rand.New(rand.NewSource(*seed))
	perm := rng.Perm(len(samples))
	split := int(math.Floor(0.8 * float64(len(samples))))
	if split < 3 {
		split = len(samples) - 1
	}
	trainSet := make([]ml.TrainingSample, 0, split)
	valSet := make([]ml.TrainingSample, 0, len(samples)-split)
	for i, idx := range perm {
		if i < split {
			trainSet = append(trainSet, samples[idx])
		} else {
			valSet = append(valSet, samples[idx])
		}
	}

	cfg := ml.RFConfig{
		NumTrees:       *numTrees,
		MaxDepth:       *maxDepth,
		MinSamplesLeaf: *minLeaf,
		Seed:           *seed,
	}

	evalRF := ml.NewRandomForest(cfg)
	if err := evalRF.Fit(trainSet); err != nil {
		fmt.Fprintf(os.Stderr, "validation fit failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Train RMSE: %.2f | Holdout (%d samples) RMSE: %.2f\n",
		rmse(evalRF, trainSet), len(valSet), rmse(evalRF, valSet))

	// Refit on 100% of samples for the saved artifact.
	fullRF := ml.NewRandomForest(cfg)
	if err := fullRF.Fit(samples); err != nil {
		fmt.Fprintf(os.Stderr, "full fit failed: %v\n", err)
		os.Exit(1)
	}
	if err := fullRF.Save(*outPath); err != nil {
		fmt.Fprintf(os.Stderr, "failed to save %q: %v\n", *outPath, err)
		os.Exit(1)
	}
	fmt.Printf("Saved trained Random Forest (%d trees) to %s\n", len(fullRF.Trees), *outPath)

	// Run recursive coordinate descent over strategy parameters using the RF baseline.
	baseParams := ml.DefaultTunableParams()
	optParams, optScore := ml.OptimizeParamsRecursive(fullRF, records, baseParams, *optDepth)
	fmt.Printf("\nRecursive descent optimization (score=%.2f):\n", optScore)
	fmt.Printf("  long_term_tick_fraction:          %.2f (burst=%.0f%%)\n", optParams.LongTermTickFraction, (1.0-optParams.LongTermTickFraction)*100)
	fmt.Printf("  working_capital_reserve_fraction: %.2f\n", optParams.WorkingCapitalReserveFraction)
	fmt.Printf("  safety_buffer_fraction:           %.2f\n", optParams.SafetyBufferFraction)
	fmt.Printf("  queue_premium:                    %.0f\n", math.Round(optParams.QueuePremium))
	fmt.Printf("  burst_queue_premium:              %.0f\n", math.Round(optParams.BurstQueuePremium))
	fmt.Printf("  burst_price_premium:              %.1f\n", optParams.BurstPricePremium)
	fmt.Printf("  early_duration_cap:               %.0f\n", math.Round(optParams.EarlyDurationCap))
	fmt.Printf("  burst_duration_cap:               %.0f\n", math.Round(optParams.BurstDurationCap))
	if *optOutPath != "" {
		if err := optParams.Save(*optOutPath); err != nil {
			fmt.Fprintf(os.Stderr, "failed to save %q: %v\n", *optOutPath, err)
			os.Exit(1)
		}
		fmt.Printf("Saved optimized parameters to %s\n", *optOutPath)
	}
}

func rmse(rf *ml.RandomForest, samples []ml.TrainingSample) float64 {
	if len(samples) == 0 {
		return 0
	}
	var sumSq float64
	for _, s := range samples {
		d := rf.Predict(s.Features) - s.Target
		sumSq += d * d
	}
	return math.Sqrt(sumSq / float64(len(samples)))
}
