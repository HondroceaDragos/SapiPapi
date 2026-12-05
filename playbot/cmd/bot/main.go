// Command bot is the playbot entry point.
// Run with --help to see all available flags.
package main

import (
	"context"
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

// Strategy is implemented by both ExprStrategy and NaiveStrategy.
type Strategy interface {
	OnTick(ctx context.Context)
}

func main() {
	serverURL := flag.String("server", "http://localhost:8080", "Game server base URL")
	apiKey := flag.String("api-key", "", "Team API key (required)")
	stratName := flag.String("strategy", "expr", "Strategy to run: expr or naive")
	configPath := flag.String("config", "", "Path to YAML strategy config (defaults to strategy.yaml if present, else built-in defaults)")
	expLogPath := flag.String("experience-log", "", "Optional JSONL path to log contract features and outcomes for ML training")
	mlModelPath := flag.String("ml-model", "", "Optional path to trained Random Forest JSON (defaults to contract_forest.json if present)")

	// Legacy naive strategy flags (kept for --strategy naive benchmarking)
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

	var strat Strategy
	switch *stratName {
	case "expr":
		cfgFile := *configPath
		if cfgFile == "" {
			if _, statErr := os.Stat("strategy.yaml"); statErr == nil {
				cfgFile = "strategy.yaml"
			}
		}
		cfgMgr, cfgErr := strategy.LoadConfigManager(cfgFile)
		if cfgErr != nil {
			slog.Error("failed to load expr strategy config", "path", cfgFile, "err", cfgErr)
			os.Exit(1)
		}
		if cfgFile != "" {
			slog.Info("loaded expr strategy config", "path", cfgFile)
		} else {
			slog.Info("using built-in default expr strategy config")
		}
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
			if rfErr != nil {
				slog.Error("failed to load ML model", "path", modelFile, "err", rfErr)
				os.Exit(1)
			}
			expectedFeatures := len(ml.ContractFeatures{}.Vector())
			if len(rf.Trees) == 0 {
				slog.Warn("ML contract model has no trees — ignoring", "path", modelFile)
			} else if rf.NumFeatures != 0 && rf.NumFeatures != expectedFeatures {
				slog.Warn("ML contract model feature count mismatch — ignoring", "path", modelFile, "got", rf.NumFeatures, "want", expectedFeatures)
			} else {
				exprStrat.SetMLModel(rf)
				slog.Info("loaded trained ML contract model", "path", modelFile, "trees", len(rf.Trees))
			}
		}
		strat = exprStrat
	case "naive":
		cfg := strategy.Config{
			BidMultiplier: *bidMult,
			PriceMargin:   *priceMargin,
			ContractQty:   *contractQty,
			ContractDur:   *contractDur,
			MaxContracts:  *maxContracts,
		}
		strat = strategy.New(cfg, c, gameState)
	default:
		slog.Error("unknown strategy", "strategy", *stratName)
		os.Exit(1)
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

	// SSE dispatch goroutine: apply events, resync on reconnect, and signal strategy.
	// During PLAYING, the server broadcasts tick -> zone-stats -> market -> contracts
	// per tick; waiting briefly for contracts (with a 50ms fallback) ensures OnTick
	// always sees the complete, consistent tick state.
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
				if info, meErr := c.GetMe(ctx); meErr == nil {
					gameState.ApplyTeamInfo(info)
				}
				triggerStrategy()
				continue
			}

			gameState.Apply(ev)
			if ev.Auction != nil && lastSSEPhase != "AUCTION" {
				lastSSEPhase = "AUCTION"
				if info, meErr := c.GetMe(ctx); meErr == nil {
					gameState.ApplyTeamInfo(info)
				}
				if gs, gsErr := c.GetGameState(ctx); gsErr == nil {
					gameState.ApplyGameState(gs)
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
				pendingTickTimer = time.AfterFunc(50*time.Millisecond, triggerStrategy)
			case ev.Contracts != nil:
				stopPendingTimer()
				triggerStrategy()
			case ev.Auction != nil || ev.Market != nil || ev.Tick != nil:
				triggerStrategy()
			}
		}
		stopPendingTimer()
	}()

	// Fast auction snipe timer + phase watchdog:
	// - During AUCTION with open rounds, wake strategy every 150ms so snipe windows
	//   are checked even when no auction SSE delta arrives.
	// - Periodically poll /game/state as a belt-and-suspenders FINISHED detector.
	go func() {
		auctionTicker := time.NewTicker(150 * time.Millisecond)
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
				if snap.Phase == "AUCTION" && snap.ActiveAuction != nil {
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

	// Strategy goroutine.
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-finished:
				return
			case <-tickCh:
				strat.OnTick(ctx)
			}
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	select {
	case <-finished:
		// Give strategy one moment to log final position if needed.
		time.Sleep(100 * time.Millisecond)
		slog.Info("game finished — disconnecting")
	case <-sigCh:
		slog.Info("shutting down")
	}
	cancel()
}
