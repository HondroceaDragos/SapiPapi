package strategy

import (
	"context"
	"encoding/json"
	"os"

	"github.com/hackathon/playbot/internal/client"
)

// ActionClient abstracts the game server REST client so ExactStrategy can run
// identically against the live HTTP server and inside the headless Go simulator.
type ActionClient interface {
	PlaceBid(ctx context.Context, roundId, amount int64) error
	SubmitContract(ctx context.Context, req client.ContractRequest) error
	CancelContract(ctx context.Context, contractId int64) error
	SetPricing(ctx context.Context, storeId int64, req client.PricingRequest) error
	GetStore(ctx context.Context, storeId int64) (*client.StoreDetail, error)
	GetSuppliers(ctx context.Context) ([]client.Supplier, error)
	ServerNowMs() int64
	RTTMs() int64
	RTTJitterMs() int64
	BidCooldownMs() int64
	CanBidNow() bool
	ObserveRoundOpen(endsAtEpochMs int64, roundDurationSec int)
}

// LiveClientAdapter wraps *client.Client to satisfy ActionClient.
type LiveClientAdapter struct {
	*client.Client
}

func (a LiveClientAdapter) BidCooldownMs() int64 {
	return a.Client.Limiter().BidCooldownMs()
}

func (a LiveClientAdapter) CanBidNow() bool {
	return a.Client.Limiter().CanBidNow()
}

// ExactParams holds the ~12 dimensionless tunable hyperparameters for ExactStrategy.
// Defaults are analytically grounded; CMA-ES / CEM tuning refines them on the simulator.
type ExactParams struct {
	BaseAuctionShade    float64 `yaml:"base_auction_shade" json:"base_auction_shade"`
	OptionValueWeight   float64 `yaml:"option_value_weight" json:"option_value_weight"`
	SnipeStepFrac       float64 `yaml:"snipe_step_frac" json:"snipe_step_frac"`
	WorkingCapTicks     float64 `yaml:"working_cap_ticks" json:"working_cap_ticks"`
	AntiDNQWindow       int     `yaml:"anti_dnq_window" json:"anti_dnq_window"`
	RatingShadowHorizon float64 `yaml:"rating_shadow_horizon" json:"rating_shadow_horizon"`
	RatingShadowScale   float64 `yaml:"rating_shadow_scale" json:"rating_shadow_scale"`
	SafetyBufferFrac    float64 `yaml:"safety_buffer_frac" json:"safety_buffer_frac"`
	QueuedActWeight     float64 `yaml:"queued_act_weight" json:"queued_act_weight"`
	StuckCancelTicks    int     `yaml:"stuck_cancel_ticks" json:"stuck_cancel_ticks"`
	EarlyDurationCap    int     `yaml:"early_duration_cap" json:"early_duration_cap"`
	QueueBumpStep       int64   `yaml:"queue_bump_step" json:"queue_bump_step"`
	QueueDecayTicks     int     `yaml:"queue_decay_ticks" json:"queue_decay_ticks"`
	MinSplitQty         int     `yaml:"min_split_qty" json:"min_split_qty"`
	AntiSnipeAggression float64 `yaml:"anti_snipe_aggression" json:"anti_snipe_aggression"`
}

// DefaultExactParams returns CEM-tuned defaults (validated on 10 locked test+stress maps: 0% DNQ, +52% NW vs untuned).
func DefaultExactParams() ExactParams {
	return ExactParams{
		BaseAuctionShade:    0.63,
		OptionValueWeight:   0.50,
		SnipeStepFrac:       0.17,
		WorkingCapTicks:     4.17,
		AntiDNQWindow:       3,
		RatingShadowHorizon: 83.1,
		RatingShadowScale:   0.83,
		SafetyBufferFrac:    0.19,
		QueuedActWeight:     0.32,
		StuckCancelTicks:    2,
		EarlyDurationCap:    14,
		QueueBumpStep:       2,
		QueueDecayTicks:     4,
		MinSplitQty:         40,
		AntiSnipeAggression: 1.0,
	}
}

// OpponentPriors holds optional between-round priors loaded from opponent_priors.json
// (produced by cmd/analyze-round after Rounds 1 & 2).
type OpponentPriors struct {
	InitialQueuePremium int64              `json:"initial_queue_premium"`
	AuctionShadeAdjust  float64            `json:"auction_shade_adjust"`
	SnipeWindowOffsetMs int64              `json:"snipe_window_offset_ms"`
	RivalAggression     map[string]float64 `json:"rival_aggression,omitempty"`
}

// LoadOpponentPriors reads opponent_priors.json if present; returns zero priors if path is empty.
func LoadOpponentPriors(path string) (OpponentPriors, error) {
	if path == "" {
		return OpponentPriors{}, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return OpponentPriors{}, err
	}
	var p OpponentPriors
	if err := json.Unmarshal(raw, &p); err != nil {
		return OpponentPriors{}, err
	}
	return p, nil
}
