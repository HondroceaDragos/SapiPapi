// Command bot is the playbot entry point.
// Run with --help to see all available flags.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/hackathon/playbot/internal/client"
	"github.com/hackathon/playbot/internal/game"
	"github.com/hackathon/playbot/internal/ml"
	"github.com/hackathon/playbot/internal/strategy"
)

// Strategy is implemented by ExactStrategy, ExprStrategy, and NaiveStrategy.
type Strategy interface {
	OnTick(ctx context.Context)
}

func main() {
	serverURL := flag.String("server", "http://localhost:8080", "Game server base URL")
	apiKey := flag.String("api-key", "", "Team API key (required)")
	stratName := flag.String("strategy", "exact", "Strategy to run: exact, expr, or naive")
	configPath := flag.String("config", "", "Path to YAML strategy config (defaults to strategy.yaml if present, else built-in defaults)")
	priorsPath := flag.String("priors", "", "Optional path to opponent_priors.json (defaults to opponent_priors.json if present)")
	roundLogPath := flag.String("round-log", "", "Optional JSONL path to record all SSE events for between-round analysis")
	expLogPath := flag.String("experience-log", "", "Optional JSONL path to log contract features and outcomes (expr strategy)")
	mlModelPath := flag.String("ml-model", "", "Optional path to trained Random Forest JSON (expr strategy)")

	// Game parameter overrides (not exposed by GET /game/state).
	playingTicksFlag := flag.Int64("playing-ticks", 0, "Override game.playing_ticks (0 = use config/default 500)")
	elasticityFlag := flag.Float64("demand-elasticity-k", 0, "Override game.demand_elasticity_k (0 = use config/default 3.0)")
	demandPerCustFlag := flag.Float64("demand-per-customer", 0, "Override game.demand_per_customer (0 = use config/default 1.5)")
	maxDurFracFlag := flag.Float64("max-contract-duration-fraction", 0, "Override game.max_contract_duration_fraction (0 = use config/default 0.1)")
	cancelPenaltyFlag := flag.Int("cancel-penalty-percent", -1, "Override game.contract_cancel_penalty_percent (-1 = use config/default 20)")

	// Legacy naive strategy flags.
	bidMult := flag.Float64("bid-multiplier", 0.3, "Naive: fraction of balance to bid (0.0-1.0)")
	priceMargin := flag.Float64("price-margin", 1.2, "Naive: price markup over supplier cost")
	contractQty := flag.Int("contract-qty", 10, "Naive: units per tick per supplier contract")
	contractDur := flag.Int("contract-dur", 5, "Naive: duration in ticks per supplier contract")
	maxContracts := flag.Int("max-contracts", 3, "Naive: max simultaneous active contracts")

	logLevel := flag.String("log-level", "info", "Log level: debug, info, or error")
	flag.Parse()

	if *apiKey == "" {
		slog.Error("--api-key is required")
		os.Exit(1)
	}

	level := slog.LevelInfo
	switch *logLevel {
	case "debug":
		level = slog.LevelDebug
	case "error":
		level = slog.LevelError
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))

	slog.Info("starting playbot", "server", *serverURL, "strategy", *stratName)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	c := client.New(*serverURL, *apiKey)

	suppliers, err := c.GetSuppliers(ctx)
	if err != nil {
		slog.Error("failed to fetch suppliers", "err", err)
		os.Exit(1)
	}
	slog.Info("loaded suppliers", "count", len(suppliers))

	me, err := c.GetMe(ctx)
	if err != nil {
		slog.Error("failed to fetch team info", "err", err)
		os.Exit(1)
	}
	slog.Info("team identified", "name", me.TeamName, "balance", me.Balance)

	gameState := game.New(me.TeamName, me.Balance, suppliers)

	if state, err := c.GetGameState(ctx); err != nil {
		slog.Warn("could not fetch game state at startup", "err", err)
	} else {
		gameState.ApplyGameState(state)
		switch state.Phase {
		case "FINISHED":
			slog.Info("game already finished — nothing to do, exiting", "phase", state.Phase)
			os.Exit(0)
		case "AUCTION":
			slog.Warn("joined after the auction started — may miss rounds and win fewer/no stores", "phase", state.Phase)
		case "PLAYING":
			slog.Warn("joined during PLAYING — too late for the auction, so no store; bot will spectate and no-op", "phase", state.Phase)
		}
	}

	if snap := gameState.Snapshot(); snap.Phase == "" || snap.Phase == "LOBBY" {
		medRTT, jitterRTT := c.ProbeRTT(ctx, 6)
		slog.Info("probed server RTT", "medianMs", medRTT, "jitterMs", jitterRTT)
	}

	cfgFile := *configPath
	if cfgFile == "" {
		if _, statErr := os.Stat("strategy.yaml"); statErr == nil {
			cfgFile = "strategy.yaml"
		}
	}
	cfgMgr, cfgErr := strategy.LoadConfigManager(cfgFile)
	if cfgErr != nil {
		slog.Error("failed to load strategy config", "path", cfgFile, "err", cfgErr)
		os.Exit(1)
	}
	cfg, _ := cfgMgr.Get()
	if *playingTicksFlag > 0 {
		cfg.Game.PlayingTicks = *playingTicksFlag
	}
	if *elasticityFlag > 0 {
		cfg.Game.DemandElasticityK = *elasticityFlag
	}
	if *demandPerCustFlag > 0 {
		cfg.Game.DemandPerCustomer = *demandPerCustFlag
	}
	if *maxDurFracFlag > 0 {
		cfg.Game.MaxContractDurationFraction = *maxDurFracFlag
	}
	if *cancelPenaltyFlag >= 0 {
		cfg.Game.ContractCancelPenaltyPercent = *cancelPenaltyFlag
	}

	var strat Strategy
	switch *stratName {
	case "exact":
		pFile := *priorsPath
		if pFile == "" {
			if _, statErr := os.Stat("opponent_priors.json"); statErr == nil {
				pFile = "opponent_priors.json"
			}
		}
		priors, pErr := strategy.LoadOpponentPriors(pFile)
		if pErr != nil && pFile != "" {
			slog.Warn("failed to load opponent priors, using defaults", "path", pFile, "err", pErr)
		} else if pFile != "" {
			slog.Info("loaded opponent priors", "path", pFile, "initQueuePrem", priors.InitialQueuePremium)
		}
		slog.Info("using exact strategy",
			"playingTicks", cfg.Game.PlayingTicks,
			"elasticityK", cfg.Game.DemandElasticityK,
			"demandPerCust", cfg.Game.DemandPerCustomer,
			"maxDurFrac", cfg.Game.MaxContractDurationFraction,
			"cancelPenaltyPct", cfg.Game.ContractCancelPenaltyPercent,
		)
		strat = strategy.NewExact(cfg.Game, cfg.Exact, priors, strategy.LiveClientAdapter{Client: c}, gameState)
	case "expr":
		exprStrat := strategy.NewExpr(cfgMgr, c, gameState)
		if *expLogPath != "" {
			exprStrat.SetExperienceLog(*expLogPath)
			slog.Info("logging contract experiences", "path", *expLogPath)
		}
		modelFile := *mlModelPath
		if modelFile == "" {
			if _, statErr := os.Stat("contract_forest.json"); statErr == nil {
				modelFile = "contract_forest.json"
			}
		}
		if modelFile != "" {
			rf, rfErr := ml.LoadRandomForest(modelFile)
			if rfErr == nil && len(rf.Trees) > 0 {
				exprStrat.SetMLModel(rf)
				slog.Info("loaded trained ML contract model", "path", modelFile, "trees", len(rf.Trees))
			}
		}
		strat = exprStrat
	case "naive":
		ncfg := strategy.Config{
			BidMultiplier: *bidMult,
			PriceMargin:   *priceMargin,
			ContractQty:   *contractQty,
			ContractDur:   *contractDur,
			MaxContracts:  *maxContracts,
		}
		strat = strategy.New(ncfg, c, gameState)
	default:
		slog.Error("unknown strategy", "strategy", *stratName)
		os.Exit(1)
	}

	var roundLogFile *os.File
	var roundLogMu sync.Mutex
	if *roundLogPath != "" {
		f, fErr := os.OpenFile(*roundLogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if fErr != nil {
			slog.Warn("failed to open round log file", "path", *roundLogPath, "err", fErr)
		} else {
			roundLogFile = f
			defer roundLogFile.Close()
		}
	}
	logSSEEvent := func(ev client.Event) {
		if roundLogFile == nil || ev.Connected {
			return
		}
		rec := struct {
			TsMs      int64                  `json:"tsMs"`
			Tick      *client.TickEvent      `json:"tick,omitempty"`
			Auction   *client.AuctionEvent   `json:"auction,omitempty"`
			Market    *client.MarketEvent    `json:"market,omitempty"`
			Contracts *client.ContractsEvent `json:"contracts,omitempty"`
			ZoneStats *client.ZoneStatsEvent `json:"zoneStats,omitempty"`
		}{
			TsMs:      time.Now().UnixMilli(),
			Tick:      ev.Tick,
			Auction:   ev.Auction,
			Market:    ev.Market,
			Contracts: ev.Contracts,
			ZoneStats: ev.ZoneStats,
		}
		if b, err := json.Marshal(rec); err == nil {
			roundLogMu.Lock()
			_, _ = roundLogFile.Write(append(b, '\n'))
			roundLogMu.Unlock()
		}
	}

	events := c.StreamEvents(ctx)
	tickCh := make(chan struct{}, 1)
	triggerStrategy := func() {
		select {
		case tickCh <- struct{}{}:
		default:
		}
	}

	finished := make(chan struct{})
	var finishOnce sync.Once
	markFinished := func() { finishOnce.Do(func() { close(finished) }) }

	// SSE dispatch goroutine: apply events, resync on reconnect, prefetch suppliers on tick.
	go func() {
		var pendingTickTimer *time.Timer
		var lastSSEPhase string
		stopPendingTimer := func() {
			if pendingTickTimer != nil {
				pendingTickTimer.Stop()
				pendingTickTimer = nil
			}
		}
		for ev := range events {
			if ev.Connected {
				stopPendingTimer()
				if gs, gsErr := c.GetGameState(ctx); gsErr == nil {
					gameState.ApplyGameState(gs)
					lastSSEPhase = gs.Phase
				}
				if sups, supErr := c.GetSuppliers(ctx); supErr == nil {
					gameState.ApplySuppliers(sups)
				}
				triggerStrategy()
				continue
			}

			logSSEEvent(ev)
			gameState.Apply(ev)

			if ev.Auction != nil && lastSSEPhase != "AUCTION" {
				lastSSEPhase = "AUCTION"
				if gs, gsErr := c.GetGameState(ctx); gsErr == nil {
					gameState.ApplyGameState(gs)
					// Starting balance is exposed in AuctionSettings without touching @GameMutation GET /teams/me.
					if gs.AuctionSettings != nil && gs.AuctionSettings.StartingBalance > 0 && gameState.Snapshot().Balance == 0 {
						gameState.ApplyTeamInfo(&client.TeamInfo{TeamName: me.TeamName, Balance: gs.AuctionSettings.StartingBalance})
					}
				}
			} else if ev.Tick != nil {
				lastSSEPhase = ev.Tick.Phase
			}

			switch {
			case ev.Tick != nil && ev.Tick.Phase == "FINISHED":
				stopPendingTimer()
				triggerStrategy()
				markFinished()
			case ev.Tick != nil && ev.Tick.Phase == "PLAYING":
				stopPendingTimer()
				pendingTickTimer = time.AfterFunc(45*time.Millisecond, triggerStrategy)
			case ev.Contracts != nil:
				stopPendingTimer()
				triggerStrategy()
			case ev.Auction != nil || ev.Market != nil || ev.Tick != nil:
				triggerStrategy()
			}
		}
		stopPendingTimer()
	}()

	// Fast sequential auction anti-snipe timer (35ms) + phase watchdog.
	go func() {
		auctionTicker := time.NewTicker(35 * time.Millisecond)
		watchdogTicker := time.NewTicker(5 * time.Second)
		defer auctionTicker.Stop()
		defer watchdogTicker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-finished:
				return
			case <-auctionTicker.C:
				snap := gameState.Snapshot()
				if snap.Phase == "AUCTION" && snap.ActiveAuction() != nil {
					triggerStrategy()
				}
			case <-watchdogTicker.C:
				if st, err := c.GetGameState(ctx); err == nil {
					gameState.ApplyGameState(st)
					if st.Phase == "FINISHED" {
						slog.Info("phase watchdog detected FINISHED")
						markFinished()
						return
					}
				}
			}
		}
	}()

	// Strategy goroutine with panic guard.
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-finished:
				return
			case <-tickCh:
				func() {
					defer func() {
						if r := recover(); r != nil {
							slog.Error("panic recovered in strategy loop", "panic", r)
						}
					}()
					strat.OnTick(ctx)
				}()
			}
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	select {
	case <-finished:
		time.Sleep(100 * time.Millisecond)
		slog.Info("game finished — disconnecting")
	case <-sigCh:
		slog.Info("shutting down")
	}
	cancel()
}
