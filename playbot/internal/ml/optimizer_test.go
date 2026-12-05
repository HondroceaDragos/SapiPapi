package ml

import "testing"

func TestOptimizeParamsRecursiveImprovesOrPreservesScore(t *testing.T) {
	rf := NewRandomForest(RFConfig{NumTrees: 10, MaxDepth: 4, MinSamplesLeaf: 1, Seed: 7})
	var samples []TrainingSample
	var records []ExperienceRecord

	for i := 0; i < 20; i++ {
		prog := float64(i) / 20.0
		res := 0.05
		target := 200.0
		if i%2 == 0 {
			res = 0.20
			target = 900.0
		}
		f := ContractFeatures{
			TickProgress:              prog,
			SupplierUtil:              0.8,
			ShelfFillRatio:            0.2,
			DemandToShelfRatio:        0.5,
			IncomingCoverage:          0.6,
			OfferMarkupRatio:          1.05,
			QtyToDemandRatio:          0.5,
			DurationRatio:             0.2,
			RatingNormalized:          0.8,
			WorkingCapitalReserveFrac: res,
		}
		samples = append(samples, TrainingSample{Features: f.Vector(), Target: target, Weight: 1})
		records = append(records, ExperienceRecord{Features: f})
	}
	if err := rf.Fit(samples); err != nil {
		t.Fatalf("rf.Fit: %v", err)
	}

	start := DefaultTunableParams()
	baseScore := evaluateParams(rf, records, start)
	opt, optScore := OptimizeParamsRecursive(rf, records, start, 6)
	if optScore < baseScore {
		t.Fatalf("recursive descent lowered score: opt=%v < base=%v", optScore, baseScore)
	}
	if opt.LongTermTickFraction < 0.50 || opt.LongTermTickFraction > 0.85 {
		t.Fatalf("longTermTickFraction out of bounds: %v", opt.LongTermTickFraction)
	}
}
