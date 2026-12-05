package ml

import (
	"encoding/json"
	"math"
	"os"
)

// TunableParams holds the continuous strategy parameters optimized via
// recursive coordinate descent against the trained Random Forest baseline.
type TunableParams struct {
	LongTermTickFraction          float64 `json:"longTermTickFraction"`          // p in [0.50, 0.85]: fraction of ticks in long-term mode
	WorkingCapitalReserveFraction float64 `json:"workingCapitalReserveFraction"` // cash reserve fraction during contracting
	SafetyBufferFraction          float64 `json:"safetyBufferFraction"`          // shelf buffer fraction of 1 tick's sales
	QueuePremium                  float64 `json:"queuePremium"`                  // Pass-2 queue jump premium in long-term mode
	BurstQueuePremium             float64 `json:"burstQueuePremium"`             // Pass-2 queue jump premium in burst mode
	BurstPricePremium             float64 `json:"burstPricePremium"`             // extra retail price harvest during burst ticks
	EarlyDurationCap              float64 `json:"earlyDurationCap"`              // max contract duration while balance is low
	BurstDurationCap              float64 `json:"burstDurationCap"`              // max contract duration during burst ticks
}

// DefaultTunableParams returns the baseline parameter values before optimization.
func DefaultTunableParams() TunableParams {
	return TunableParams{
		LongTermTickFraction:          0.70,
		WorkingCapitalReserveFraction: 0.10,
		SafetyBufferFraction:          0.30,
		QueuePremium:                  2.0,
		BurstQueuePremium:             4.0,
		BurstPricePremium:             3.0,
		EarlyDurationCap:              8.0,
		BurstDurationCap:              10.0,
	}
}

// Save writes TunableParams as formatted JSON.
func (p TunableParams) Save(path string) error {
	raw, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o644)
}

type paramAxis struct {
	name string
	get  func(*TunableParams) float64
	set  func(*TunableParams, float64)
	min  float64
	max  float64
	step float64
}

func tunableAxes() []paramAxis {
	return []paramAxis{
		{
			name: "long_term_tick_fraction",
			get:  func(p *TunableParams) float64 { return p.LongTermTickFraction },
			set:  func(p *TunableParams, v float64) { p.LongTermTickFraction = v },
			min:  0.50, max: 0.85, step: 0.08,
		},
		{
			name: "working_capital_reserve_fraction",
			get:  func(p *TunableParams) float64 { return p.WorkingCapitalReserveFraction },
			set:  func(p *TunableParams, v float64) { p.WorkingCapitalReserveFraction = v },
			min:  0.00, max: 0.35, step: 0.06,
		},
		{
			name: "safety_buffer_fraction",
			get:  func(p *TunableParams) float64 { return p.SafetyBufferFraction },
			set:  func(p *TunableParams, v float64) { p.SafetyBufferFraction = v },
			min:  0.10, max: 0.50, step: 0.08,
		},
		{
			name: "queue_premium",
			get:  func(p *TunableParams) float64 { return p.QueuePremium },
			set:  func(p *TunableParams, v float64) { p.QueuePremium = v },
			min:  1.0, max: 8.0, step: 2.0,
		},
		{
			name: "burst_queue_premium",
			get:  func(p *TunableParams) float64 { return p.BurstQueuePremium },
			set:  func(p *TunableParams, v float64) { p.BurstQueuePremium = v },
			min:  2.0, max: 10.0, step: 2.0,
		},
		{
			name: "burst_price_premium",
			get:  func(p *TunableParams) float64 { return p.BurstPricePremium },
			set:  func(p *TunableParams, v float64) { p.BurstPricePremium = v },
			min:  0.0, max: 8.0, step: 2.0,
		},
		{
			name: "early_duration_cap",
			get:  func(p *TunableParams) float64 { return p.EarlyDurationCap },
			set:  func(p *TunableParams, v float64) { p.EarlyDurationCap = v },
			min:  5.0, max: 16.0, step: 3.0,
		},
		{
			name: "burst_duration_cap",
			get:  func(p *TunableParams) float64 { return p.BurstDurationCap },
			set:  func(p *TunableParams, v float64) { p.BurstDurationCap = v },
			min:  5.0, max: 16.0, step: 3.0,
		},
	}
}

// OptimizeParamsRecursive performs recursive coordinate descent (step-halving
// recursive search) over TunableParams using the trained RandomForest baseline
// evaluated across the recorded experience dataset.
func OptimizeParamsRecursive(rf *RandomForest, records []ExperienceRecord, start TunableParams, maxDepth int) (TunableParams, float64) {
	if rf == nil || len(rf.Trees) == 0 || len(records) == 0 {
		return start, 0
	}
	if maxDepth <= 0 {
		maxDepth = 5
	}
	axes := tunableAxes()
	best := start
	bestScore := evaluateParams(rf, records, best)

	var descend func(cur TunableParams, curScore float64, scale float64, depth int) (TunableParams, float64)
	descend = func(cur TunableParams, curScore float64, scale float64, depth int) (TunableParams, float64) {
		if depth <= 0 || scale < 0.05 {
			return cur, curScore
		}
		improved := false
		for _, ax := range axes {
			orig := ax.get(&cur)
			delta := ax.step * scale
			for _, dir := range []float64{-1.0, 1.0} {
				candVal := math.Max(ax.min, math.Min(ax.max, orig+dir*delta))
				if math.Abs(candVal-orig) < 1e-9 {
					continue
				}
				cand := cur
				ax.set(&cand, candVal)
				sc := evaluateParams(rf, records, cand)
				if sc > curScore+1e-6 {
					cur = cand
					curScore = sc
					orig = candVal
					improved = true
				}
			}
		}
		if improved {
			// Recurse at same step scale to keep descending along the valley.
			return descend(cur, curScore, scale, depth-1)
		}
		// Halve step size recursively for finer local refinement.
		return descend(cur, curScore, scale*0.5, depth-1)
	}

	return descend(best, bestScore, 1.0, maxDepth)
}

// evaluateParams scores a candidate TunableParams vector by projecting each
// recorded contract context under the long-term (tickProgress < p) vs burst
// (tickProgress >= p) policy and querying the Random Forest baseline.
func evaluateParams(rf *RandomForest, records []ExperienceRecord, p TunableParams) float64 {
	var total float64
	for _, rec := range records {
		f := rec.Features
		isBurst := f.TickProgress >= p.LongTermTickFraction

		f.WorkingCapitalReserveFrac = p.WorkingCapitalReserveFraction
		// Safety buffer gently shifts incoming coverage & shelf fill ratio.
		bufDelta := p.SafetyBufferFraction - 0.30
		f.IncomingCoverage = math.Max(0, f.IncomingCoverage+bufDelta*0.5)

		if isBurst {
			// Burst ticks use agile duration & queue-winning markup.
			burstDurRatio := math.Min(1.0, p.BurstDurationCap/50.0)
			f.DurationRatio = math.Min(f.DurationRatio, burstDurRatio)
			f.OfferMarkupRatio = math.Max(1.0, 1.0+p.BurstQueuePremium/20.0)
		} else {
			if f.TickProgress < 0.15 {
				earlyDurRatio := math.Min(1.0, p.EarlyDurationCap/50.0)
				f.DurationRatio = math.Min(f.DurationRatio, earlyDurRatio)
			}
			if f.SupplierUtil >= 0.90 {
				f.OfferMarkupRatio = math.Max(1.0, 1.0+p.QueuePremium/20.0)
			}
		}

		pred := rf.Predict(f.Vector())
		// In burst mode, add a bounded proxy for faster retail margin harvest
		// penalized if shelf fill is already high (risk of overflow/unsold stock).
		if isBurst {
			burstBonus := p.BurstPricePremium * (1.0 - f.ShelfFillRatio) * 15.0
			pred += burstBonus
		}
		total += pred
	}
	return total / float64(len(records))
}
