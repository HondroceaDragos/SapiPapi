package strategy

import (
	"fmt"
	"math"
	"os"
	"sync"
	"time"

	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/vm"
	"gopkg.in/yaml.v3"
)

// GameParams holds server-configured game economics that are not returned by
// GET /game/state. Defaults match GameProperties.java in the game server.
type GameParams struct {
	PlayingTicks                 int64   `yaml:"playing_ticks"`
	DemandElasticityK            float64 `yaml:"demand_elasticity_k"`
	DemandPerCustomer            float64 `yaml:"demand_per_customer"`
	FulfillmentTarget            float64 `yaml:"fulfillment_target"`
	FulfillmentRewardScale       float64 `yaml:"fulfillment_reward_scale"`
	StockoutPenaltyScale         float64 `yaml:"stockout_penalty_scale"`
	RatingDeltaScale             float64 `yaml:"rating_delta_scale"`
	MaxContractDurationFraction  float64 `yaml:"max_contract_duration_fraction"`
	ContractCancelPenaltyPercent int     `yaml:"contract_cancel_penalty_percent"`
	MaxLiveContracts             int     `yaml:"max_live_contracts"`
	MaxTotalContracts            int     `yaml:"max_total_contracts"`
}

// AuctionConfig configures auction valuation and bidding via expr-lang.
type AuctionConfig struct {
	CashReserveFraction        float64 `yaml:"cash_reserve_fraction"`
	WorkingCapitalReserveTicks float64 `yaml:"working_capital_reserve_ticks"`
	SnipeWindowMs              int64   `yaml:"snipe_window_ms"`
	ReserveBufferMs            int64   `yaml:"reserve_buffer_ms"`
	BidValueExpr               string  `yaml:"bid_value_expr"`
	BidAmountExpr              string  `yaml:"bid_amount_expr"`
}

// ContractsConfig configures supplier selection, sizing, and offer pricing via expr-lang.
type ContractsConfig struct {
	WorkingCapitalReserveFraction float64 `yaml:"working_capital_reserve_fraction"`
	LongTermTickFraction          float64 `yaml:"long_term_tick_fraction"`
	SafetyBufferFraction          float64 `yaml:"safety_buffer_fraction"`
	QueuePremium                  int64   `yaml:"queue_premium"`
	BurstQueuePremium             int64   `yaml:"burst_queue_premium"`
	EarlyDurationCap              int     `yaml:"early_duration_cap"`
	BurstDurationCap              int     `yaml:"burst_duration_cap"`
	CancelStuckTicks              int     `yaml:"cancel_stuck_ticks"`
	AntiSpamCoverageRatio         float64 `yaml:"anti_spam_coverage_ratio"`
	TargetQtyExpr                 string  `yaml:"target_qty_expr"`
	OfferPriceExpr                string  `yaml:"offer_price_expr"`
	DurationExpr                  string  `yaml:"duration_expr"`
}

// PricingConfig configures initial and dynamic store pricing via expr-lang.
type PricingConfig struct {
	MinPriceDelta     int64   `yaml:"min_price_delta"`
	BurstPricePremium float64 `yaml:"burst_price_premium"`
	InitialPriceExpr  string  `yaml:"initial_price_expr"`
	PriceExpr         string  `yaml:"price_expr"`
}

// ExprConfig is the top-level YAML configuration for playbot strategies.
type ExprConfig struct {
	Game      GameParams      `yaml:"game"`
	Exact     ExactParams     `yaml:"exact"`
	Auction   AuctionConfig   `yaml:"auction"`
	Contracts ContractsConfig `yaml:"contracts"`
	Pricing   PricingConfig   `yaml:"pricing"`
}

// AuctionExprEnv is the evaluation context for auction expr-lang formulas.
type AuctionExprEnv struct {
	Balance           float64 `expr:"balance"`
	StartingBalance   float64 `expr:"startingBalance"`
	WonStores         float64 `expr:"wonStores"`
	PendingBids       float64 `expr:"pendingBids"`
	MaxStores         float64 `expr:"maxStores"`
	RemainingSlots    float64 `expr:"remainingSlots"`
	ShelfCapacity     float64 `expr:"shelfCapacity"`
	ZoneCount         float64 `expr:"zoneCount"`
	TotalZonePop      float64 `expr:"totalZonePop"`
	EstCustomers      float64 `expr:"estCustomers"`
	EstDemandPerTick  float64 `expr:"estDemandPerTick"`
	EstCompetitors    float64 `expr:"estCompetitors"`
	StoreScore        float64 `expr:"storeScore"`
	StorePercentile   float64 `expr:"storePercentile"`
	RemainingRounds   float64 `expr:"remainingRounds"`
	AvgWholesaleCost  float64 `expr:"avgWholesaleCost"`
	MinWholesaleCost  float64 `expr:"minWholesaleCost"`
	ReservationPrice  float64 `expr:"reservationPrice"`
	OptimalPrice      float64 `expr:"optimalPrice"`
	EstUnitMargin     float64 `expr:"estUnitMargin"`
	PlayingTicks      float64 `expr:"playingTicks"`
	RoundDurationSec  float64 `expr:"roundDurationSec"`
	CurrentHighBid    float64 `expr:"currentHighBid"`
	MinBid            float64 `expr:"minBid"`
	MaxBid            float64 `expr:"maxBid"`
	MaxValuation      float64 `expr:"maxValuation"`
	MsRemaining       float64 `expr:"msRemaining"`
	Restricted        bool    `expr:"restricted"`
	OpenRoundsCount   float64 `expr:"openRoundsCount"`
	TotalStores       float64 `expr:"totalStores"`
	TotalZones        float64 `expr:"totalZones"`
	ReserveCash       float64 `expr:"reserveCash"`
	MaxAffordable     float64 `expr:"maxAffordable"`
	SnipeWindowMs     float64 `expr:"snipeWindowMs"`
	DemandElasticityK float64 `expr:"demandElasticityK"`
	DemandPerCustomer float64 `expr:"demandPerCustomer"`
}

// ContractExprEnv is the evaluation context for supplier contract expr-lang formulas.
type ContractExprEnv struct {
	Tick                 float64 `expr:"tick"`
	PlayingTicks         float64 `expr:"playingTicks"`
	TicksLeft            float64 `expr:"ticksLeft"`
	MaxDuration          float64 `expr:"maxDuration"`
	Balance              float64 `expr:"balance"`
	ShelfCapacity        float64 `expr:"shelfCapacity"`
	UsedShelf            float64 `expr:"usedShelf"`
	FreeShelf            float64 `expr:"freeShelf"`
	Rating               float64 `expr:"rating"`
	Price                float64 `expr:"price"`
	EstDemandPerTick     float64 `expr:"estDemandPerTick"`
	LastTickSold         float64 `expr:"lastTickSold"`
	CurrentStock         float64 `expr:"currentStock"`
	ActiveIncomingNext   float64 `expr:"activeIncomingNext"`
	ActiveIncomingNext2  float64 `expr:"activeIncomingNext2"`
	QueuedIncoming       float64 `expr:"queuedIncoming"`
	ProjectedSupplyNext2 float64 `expr:"projectedSupplyNext2"`
	ProjectedShelfAfter1 float64 `expr:"projectedShelfAfter1"`
	AvgWholesaleCost     float64 `expr:"avgWholesaleCost"`
	MinWholesaleCost     float64 `expr:"minWholesaleCost"`
	ReservationPrice     float64 `expr:"reservationPrice"`
	SupplierPrice        float64 `expr:"supplierPrice"`
	SupplierCapacity     float64 `expr:"supplierCapacity"`
	SupplierUsed         float64 `expr:"supplierUsed"`
	SupplierFree         float64 `expr:"supplierFree"`
	SupplierUtilization  float64 `expr:"supplierUtilization"`
	SupplierQueuedQty    float64 `expr:"supplierQueuedQty"`
	StockoutStreak            float64 `expr:"stockoutStreak"`
	CancelPenaltyPercent      float64 `expr:"cancelPenaltyPercent"`
	WorkingCapitalReserve     float64 `expr:"workingCapitalReserve"`
	WorkingCapitalReserveFrac float64 `expr:"workingCapitalReserveFrac"`
}

// PricingExprEnv is the evaluation context for store pricing expr-lang formulas.
type PricingExprEnv struct {
	Tick               float64 `expr:"tick"`
	PlayingTicks       float64 `expr:"playingTicks"`
	TicksLeft          float64 `expr:"ticksLeft"`
	StoreId            float64 `expr:"storeId"`
	Rating             float64 `expr:"rating"`
	RatingDelta        float64 `expr:"ratingDelta"`
	ShelfCapacity      float64 `expr:"shelfCapacity"`
	UsedShelf          float64 `expr:"usedShelf"`
	IncomingNextTick   float64 `expr:"incomingNextTick"`
	CurrentPrice       float64 `expr:"currentPrice"`
	AvgWholesaleCost   float64 `expr:"avgWholesaleCost"`
	MinWholesaleCost   float64 `expr:"minWholesaleCost"`
	MarginalCost       float64 `expr:"marginalCost"`
	ReservationPrice   float64 `expr:"reservationPrice"`
	ProfitOptPrice     float64 `expr:"profitOptPrice"`
	ClearingPrice      float64 `expr:"clearingPrice"`
	ZoneCount          float64 `expr:"zoneCount"`
	TotalZonePop       float64 `expr:"totalZonePop"`
	EstCustomers       float64 `expr:"estCustomers"`
	EstMaxDemand       float64 `expr:"estMaxDemand"`
	EstWillingDemand   float64 `expr:"estWillingDemand"`
	EstCompetitors     float64 `expr:"estCompetitors"`
	CompetitorAvgPrice float64 `expr:"competitorAvgPrice"`
	CompetitorMinPrice float64 `expr:"competitorMinPrice"`
	LastTickSold       float64 `expr:"lastTickSold"`
	LastTickRevenue    float64 `expr:"lastTickRevenue"`
	StockoutOccurred   bool    `expr:"stockoutOccurred"`
	DemandElasticityK  float64 `expr:"demandElasticityK"`
	DemandPerCustomer  float64 `expr:"demandPerCustomer"`
	FulfillmentTarget  float64 `expr:"fulfillmentTarget"`
}

// CompiledPrograms holds precompiled expr-lang bytecode programs for fast tick evaluation.
type CompiledPrograms struct {
	BidValue     *vm.Program
	BidAmount    *vm.Program
	TargetQty    *vm.Program
	OfferPrice   *vm.Program
	Duration     *vm.Program
	InitialPrice *vm.Program
	Price        *vm.Program
}

// DefaultExprConfig returns sensible, map-independent defaults aligned with the
// server's GameProperties defaults.
func DefaultExprConfig() ExprConfig {
	return ExprConfig{
		Game: GameParams{
			PlayingTicks:                 500,
			DemandElasticityK:            3.0,
			DemandPerCustomer:            1.5,
			FulfillmentTarget:            0.8,
			FulfillmentRewardScale:       0.02,
			StockoutPenaltyScale:         0.05,
			RatingDeltaScale:             0.05,
			MaxContractDurationFraction:  0.1,
			ContractCancelPenaltyPercent: 20,
			MaxLiveContracts:             256,
			MaxTotalContracts:            5000,
		},
		Exact: DefaultExactParams(),
		Auction: AuctionConfig{
			CashReserveFraction:        0.25,
			WorkingCapitalReserveTicks: 2.0,
			SnipeWindowMs:              2500,
			ReserveBufferMs:            450,
			BidValueExpr: `
				remainingSlots <= 0 ? 0 :
				(wonStores >= 1 && remainingRounds > remainingSlots + 2 && storePercentile < max(0.0, 0.70 * (1.0 - remainingSlots / max(1.0, remainingRounds - 1.0)))) ? 0 :
				min(
					maxAffordable,
					max(
						minBid,
						estDemandPerTick * estUnitMargin * min(playingTicks, 40) * 0.35
						* (shelfCapacity > 0 ? min(1.0, shelfCapacity / max(1.0, estDemandPerTick * 1.5)) : 1.0)
						* (wonStores == 0 && remainingRounds <= 4
							? (1.0 + 0.4 * (5.0 - remainingRounds))
							: (remainingRounds <= remainingSlots + 2
								? (1.0 + 0.2 * (remainingSlots + 3.0 - remainingRounds))
								: (wonStores == 0 && storePercentile < 0.5 ? (0.4 + 0.6 * storePercentile) : 1.0)))
					) / max(1.0, remainingSlots * 0.75)
				)
			`,
			BidAmountExpr: `
				currentHighBid >= maxValuation ? 0 :
				snipeWindowMs > 0 && msRemaining > snipeWindowMs && currentHighBid > 0 ? 0 :
				min(maxValuation, max(minBid, currentHighBid + max(1, floor((maxValuation - currentHighBid) * 0.15))))
			`,
		},
		Contracts: ContractsConfig{
			WorkingCapitalReserveFraction: 0.10,
			LongTermTickFraction:          0.70,
			SafetyBufferFraction:          0.30,
			QueuePremium:                  2,
			BurstQueuePremium:             4,
			EarlyDurationCap:              8,
			BurstDurationCap:              10,
			CancelStuckTicks:              3,
			AntiSpamCoverageRatio:         0.15,
			TargetQtyExpr: `
				ticksLeft <= 1 ? 0 :
				floor(clamp(
					max(estDemandPerTick, lastTickSold) * 1.05 - projectedSupplyNext2 - max(0, projectedShelfAfter1 - estDemandPerTick),
					0,
					min(supplierFree, max(0, shelfCapacity - projectedShelfAfter1 - projectedSupplyNext2))
				))
			`,
			OfferPriceExpr: `
				supplierUtilization >= 1.0
					? min(max(supplierPrice + 1, price - 3), supplierPrice + max(6, floor(supplierPrice * (stockoutStreak > 0 ? 0.50 : 0.30))))
					: (supplierUtilization > 0.85 || stockoutStreak > 0
						? min(reservationPrice - 2, supplierPrice + max(1, floor(supplierPrice * 0.12)))
						: (supplierUtilization > 0.65 ? supplierPrice + 1 : supplierPrice))
			`,
			DurationExpr: `
				clamp(ticksLeft - 1, 2, maxDuration)
			`,
		},
		Pricing: PricingConfig{
			MinPriceDelta:     1,
			BurstPricePremium: 3.0,
			InitialPriceExpr: `
				max(minWholesaleCost + 1, round((reservationPrice + minWholesaleCost) / 2.0))
			`,
			PriceExpr: `
				ticksLeft <= 1
					? max(minWholesaleCost + 1, round(usedShelf > 0 && clearingPrice > minWholesaleCost ? max(clearingPrice, profitOptPrice * 0.9) : profitOptPrice))
					: clamp(
						usedShelf <= 0
							? (rating < 3.5 && competitorAvgPrice > marginalCost + 3 ? min(profitOptPrice, competitorAvgPrice - 1) : profitOptPrice)
							: (clearingPrice > profitOptPrice
								? (rating < 3.5 ? min(clearingPrice, profitOptPrice + 2) : min(clearingPrice, profitOptPrice + 6))
								: (competitorAvgPrice > 0 && estCompetitors >= 2
									? (profitOptPrice * 0.70 + competitorAvgPrice * 0.30)
									: profitOptPrice - (stockoutOccurred ? 0 : (rating < 3.5 ? 1 : 0)))),
						max(minWholesaleCost + 1, marginalCost + 1),
						max(minWholesaleCost + 2, reservationPrice - 1)
					)
			`,
		},
	}
}

func exprMathOptions() []expr.Option {
	return []expr.Option{
		expr.Function("min", func(params ...any) (any, error) {
			if len(params) == 0 {
				return 0.0, nil
			}
			best := toFloat(params[0])
			for _, p := range params[1:] {
				if v := toFloat(p); v < best {
					best = v
				}
			}
			return best, nil
		}, new(func(...float64) float64)),
		expr.Function("max", func(params ...any) (any, error) {
			if len(params) == 0 {
				return 0.0, nil
			}
			best := toFloat(params[0])
			for _, p := range params[1:] {
				if v := toFloat(p); v > best {
					best = v
				}
			}
			return best, nil
		}, new(func(...float64) float64)),
		expr.Function("clamp", func(params ...any) (any, error) {
			v, lo, hi := toFloat(params[0]), toFloat(params[1]), toFloat(params[2])
			if hi < lo {
				return lo, nil
			}
			if v < lo {
				return lo, nil
			}
			if v > hi {
				return hi, nil
			}
			return v, nil
		}, new(func(float64, float64, float64) float64)),
		expr.Function("floor", func(params ...any) (any, error) {
			return math.Floor(toFloat(params[0])), nil
		}, new(func(float64) float64)),
		expr.Function("ceil", func(params ...any) (any, error) {
			return math.Ceil(toFloat(params[0])), nil
		}, new(func(float64) float64)),
		expr.Function("round", func(params ...any) (any, error) {
			return math.Round(toFloat(params[0])), nil
		}, new(func(float64) float64)),
	}
}

func compileFloatExpr(source string, env any) (*vm.Program, error) {
	opts := append([]expr.Option{expr.Env(env), expr.AsFloat64()}, exprMathOptions()...)
	return expr.Compile(source, opts...)
}

// Compile compiles all expr-lang expressions in cfg against their typed environments.
func (cfg ExprConfig) Compile() (*CompiledPrograms, error) {
	var err error
	p := &CompiledPrograms{}
	if p.BidValue, err = compileFloatExpr(cfg.Auction.BidValueExpr, AuctionExprEnv{}); err != nil {
		return nil, fmt.Errorf("auction.bid_value_expr: %w", err)
	}
	if p.BidAmount, err = compileFloatExpr(cfg.Auction.BidAmountExpr, AuctionExprEnv{}); err != nil {
		return nil, fmt.Errorf("auction.bid_amount_expr: %w", err)
	}
	if p.TargetQty, err = compileFloatExpr(cfg.Contracts.TargetQtyExpr, ContractExprEnv{}); err != nil {
		return nil, fmt.Errorf("contracts.target_qty_expr: %w", err)
	}
	if p.OfferPrice, err = compileFloatExpr(cfg.Contracts.OfferPriceExpr, ContractExprEnv{}); err != nil {
		return nil, fmt.Errorf("contracts.offer_price_expr: %w", err)
	}
	if p.Duration, err = compileFloatExpr(cfg.Contracts.DurationExpr, ContractExprEnv{}); err != nil {
		return nil, fmt.Errorf("contracts.duration_expr: %w", err)
	}
	if p.InitialPrice, err = compileFloatExpr(cfg.Pricing.InitialPriceExpr, PricingExprEnv{}); err != nil {
		return nil, fmt.Errorf("pricing.initial_price_expr: %w", err)
	}
	if p.Price, err = compileFloatExpr(cfg.Pricing.PriceExpr, PricingExprEnv{}); err != nil {
		return nil, fmt.Errorf("pricing.price_expr: %w", err)
	}
	return p, nil
}

// ConfigManager holds the active ExprConfig + compiled programs and supports
// safe hot-reloading when the YAML file on disk changes.
type ConfigManager struct {
	mu       sync.RWMutex
	path     string
	modTime  time.Time
	cfg      ExprConfig
	programs *CompiledPrograms
}

// LoadConfigManager loads YAML from path (or uses DefaultExprConfig if path is empty)
// and compiles all expr-lang expressions.
func LoadConfigManager(path string) (*ConfigManager, error) {
	cfg := DefaultExprConfig()
	var modTime time.Time
	if path != "" {
		info, err := os.Stat(path)
		if err != nil {
			return nil, fmt.Errorf("stat config %q: %w", path, err)
		}
		modTime = info.ModTime()
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read config %q: %w", path, err)
		}
		if err := yaml.Unmarshal(raw, &cfg); err != nil {
			return nil, fmt.Errorf("parse yaml %q: %w", path, err)
		}
	}
	progs, err := cfg.Compile()
	if err != nil {
		return nil, err
	}
	return &ConfigManager{
		path:     path,
		modTime:  modTime,
		cfg:      cfg,
		programs: progs,
	}, nil
}

// MaybeReload checks if the YAML file was modified and reloads+recompiles it atomically.
func (m *ConfigManager) MaybeReload() (bool, error) {
	if m.path == "" {
		return false, nil
	}
	info, err := os.Stat(m.path)
	if err != nil {
		return false, err
	}
	m.mu.RLock()
	unchanged := !info.ModTime().After(m.modTime)
	m.mu.RUnlock()
	if unchanged {
		return false, nil
	}

	cfg := DefaultExprConfig()
	raw, err := os.ReadFile(m.path)
	if err != nil {
		return false, err
	}
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		return false, err
	}
	progs, err := cfg.Compile()
	if err != nil {
		return false, err
	}

	m.mu.Lock()
	m.cfg = cfg
	m.programs = progs
	m.modTime = info.ModTime()
	m.mu.Unlock()
	return true, nil
}

// Get returns a snapshot of the current config and compiled programs.
func (m *ConfigManager) Get() (ExprConfig, *CompiledPrograms) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg, m.programs
}

func evalFloat(prog *vm.Program, env any) (float64, error) {
	out, err := expr.Run(prog, env)
	if err != nil {
		return 0, err
	}
	v := toFloat(out)
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, fmt.Errorf("non-finite result: %v", out)
	}
	return v, nil
}

func toFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case float32:
		return float64(x)
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case int32:
		return float64(x)
	default:
		return 0
	}
}
