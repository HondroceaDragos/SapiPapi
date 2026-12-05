package ml

import "math"

// ContractFeatures holds map-independent, normalized features describing a
// candidate contract decision so a Random Forest generalizes across maps.
type ContractFeatures struct {
	TickProgress       float64 // tick / playingTicks
	SupplierUtil       float64 // supplierUsed / supplierCapacity
	SupplierQueuedFrac float64 // supplierQueuedQty / supplierCapacity
	ShelfFillRatio     float64 // usedShelf / shelfCapacity
	DemandToShelfRatio float64 // estDemandPerTick / shelfCapacity
	IncomingCoverage   float64 // projectedSupplyNext2 / max(1, estDemandPerTick)
	OfferMarkupRatio   float64 // offeredPrice / supplierPrice
	QtyToDemandRatio   float64 // quantityPerTick / max(1, estDemandPerTick)
	DurationRatio      float64 // durationTicks / maxDuration
	RatingNormalized          float64 // rating / 5.0
	StockoutStreak            float64 // consecutive stockout ticks (clamped)
	WorkingCapitalReserveFrac float64 // fraction of balance kept as working capital reserve
}

// Vector converts ContractFeatures into a fixed-order float64 slice for the forest.
func (f ContractFeatures) Vector() []float64 {
	return []float64{
		f.TickProgress,
		f.SupplierUtil,
		f.SupplierQueuedFrac,
		f.ShelfFillRatio,
		f.DemandToShelfRatio,
		f.IncomingCoverage,
		f.OfferMarkupRatio,
		f.QtyToDemandRatio,
		f.DurationRatio,
		f.RatingNormalized,
		math.Min(10.0, f.StockoutStreak),
		f.WorkingCapitalReserveFrac,
	}
}

// PenaltyConfig defines heavy penalty multipliers for costly contract mistakes.
type PenaltyConfig struct {
	OverflowPenaltyMult   float64 // wasted prepaid units discarded past shelfCapacity
	StockoutPenaltyMult   float64 // lost margin on unmet demand
	RatingDropPenalty     float64 // heavy penalty per 1.0 rating lost (compounds over 500 ticks)
	QueueExpiryMult       float64 // contracts that expired in QUEUED without delivering
	CancelPenaltyMult     float64 // penalty cost paid on early cancellation
	BelowCostPenaltyMult  float64 // selling below marginal/wholesale cost
	MistakeSampleWeight   float64 // extra training weight on samples containing mistakes
}

// DefaultPenaltyConfig heavily penalizes mistakes that destroy net worth or
// long-term rating in a 500-tick game.
func DefaultPenaltyConfig() PenaltyConfig {
	return PenaltyConfig{
		OverflowPenaltyMult:  3.5,
		StockoutPenaltyMult:  4.0,
		RatingDropPenalty:    5000.0,
		QueueExpiryMult:      4.0,
		CancelPenaltyMult:    2.5,
		BelowCostPenaltyMult: 5.0,
		MistakeSampleWeight:  4.0,
	}
}

// ContractOutcome captures the realized results of a contract decision over
// its evaluation window so we can compute a mistake-penalized training target.
type ContractOutcome struct {
	NetProfit         float64 // realized revenue - supply cost
	OverflowCost      float64 // offeredPrice * units discarded due to full shelf
	StockoutLostValue float64 // estUnitMargin * unfulfilled willing demand units
	RatingDelta       float64 // negative when rating dropped
	ExpiredQueueCost  float64 // prepaid cost lost on QUEUED contract expiring
	CancelPenaltyCost float64 // 20% cancellation penalty paid
	BelowCostLoss     float64 // loss from selling below cost
}

// HasMistake reports whether any penalized mistake occurred.
func (o ContractOutcome) HasMistake() bool {
	return o.OverflowCost > 0 ||
		o.StockoutLostValue > 0 ||
		o.RatingDelta < -1e-6 ||
		o.ExpiredQueueCost > 0 ||
		o.CancelPenaltyCost > 0 ||
		o.BelowCostLoss > 0
}

// ComputeReward returns the heavily mistake-penalized reward target and sample
// weight for training the Random Forest.
func ComputeReward(o ContractOutcome, p PenaltyConfig) (reward float64, weight float64) {
	penalty := o.OverflowCost*p.OverflowPenaltyMult +
		o.StockoutLostValue*p.StockoutPenaltyMult +
		o.ExpiredQueueCost*p.QueueExpiryMult +
		o.CancelPenaltyCost*p.CancelPenaltyMult +
		o.BelowCostLoss*p.BelowCostPenaltyMult

	if o.RatingDelta < 0 {
		penalty += (-o.RatingDelta) * p.RatingDropPenalty
	}

	reward = o.NetProfit - penalty
	weight = 1.0
	if o.HasMistake() && p.MistakeSampleWeight > 1.0 {
		weight = p.MistakeSampleWeight
	}
	return reward, weight
}

// ContractModel wraps a RandomForest with a rolling experience buffer and
// mistake-penalized reward computation.
type ContractModel struct {
	Forest    *RandomForest
	Penalties PenaltyConfig
	Samples   []TrainingSample
	MaxBuffer int
}

// NewContractModel initializes a ContractModel ready to record experiences and train.
func NewContractModel(rfCfg RFConfig, penCfg PenaltyConfig, maxBuffer int) *ContractModel {
	if maxBuffer <= 0 {
		maxBuffer = 2000
	}
	return &ContractModel{
		Forest:    NewRandomForest(rfCfg),
		Penalties: penCfg,
		MaxBuffer: maxBuffer,
	}
}

// Record converts a (features, outcome) pair into a weighted TrainingSample
// with heavy mistake penalties and appends it to the experience buffer.
func (m *ContractModel) Record(f ContractFeatures, o ContractOutcome) {
	reward, weight := ComputeReward(o, m.Penalties)
	m.Samples = append(m.Samples, TrainingSample{
		Features: f.Vector(),
		Target:   reward,
		Weight:   weight,
	})
	if len(m.Samples) > m.MaxBuffer {
		m.Samples = m.Samples[len(m.Samples)-m.MaxBuffer:]
	}
}

// Train fits the underlying Random Forest on all recorded samples.
func (m *ContractModel) Train() error {
	return m.Forest.Fit(m.Samples)
}

// Score predicts the mistake-penalized expected reward for a candidate contract.
func (m *ContractModel) Score(f ContractFeatures) float64 {
	return m.Forest.Predict(f.Vector())
}
