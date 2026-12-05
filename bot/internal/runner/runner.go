// Package runner provides the shared CLI entrypoint for all bot strategy binaries.
package runner

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/hackathon/sapibot/internal/bidding"
	"github.com/hackathon/sapibot/internal/client"
	"github.com/hackathon/sapibot/internal/strategy"
	"github.com/hackathon/sapibot/internal/telemetry"
	"github.com/hackathon/sapibot/internal/trading"
	"github.com/hackathon/sapibot/internal/valuation"
	"github.com/hackathon/sapibot/internal/world"
)

// Run parses CLI flags using defaultStrategy as the base profile and runs the bot until FINISHED or signal.
func Run(defaultStrategy string) {
	baseProfile, err := strategy.Get(defaultStrategy)
	if err != nil {
		fmt.Fprintf(os.Stderr, "invalid default strategy %q: %v\n", defaultStrategy, err)
		os.Exit(1)
	}

	fs := flag.NewFlagSet(os.Args[0], flag.ExitOnError)

	serverURL := fs.String("server", "http://localhost:8080", "Game server base URL")
	apiKey := fs.String("api-key", "", "Team API key (or set BOT_API_KEY env var)")
	displayName := fs.String("display-name", "", "Optional team display name (applied in LOBBY)")
	logLevel := fs.String("log-level", "info", "Log level: debug, info, warn, or error")
	logFile := fs.String("log-file", "", "Optional log file path (default: auto-writes to logs/bots/<team>.log; 'none' disables)")
	strategyName := fs.String("strategy", baseProfile.Name, fmt.Sprintf("Bot strategy profile (%s)", strings.Join(strategy.Names(), ", ")))

	playingTicks := fs.Int("playing-ticks", 0, "Exact playingTicks if known (0 = unknown/auto: trade continuously until FINISHED)")
	demandPerCust := fs.Float64("demand-per-customer", 0, "Override demandPerCustomer (0 = strategy default)")
	elasticityK := fs.Float64("elasticity-k", 0, "Override demandElasticityK (0 = strategy default)")
	maxDurFrac := fs.Float64("max-contract-dur-frac", 0, "Override maxContractDurationFraction (0 = strategy default)")
	marginDiscount := fs.Float64("margin-discount", 0, "Override realistic profit discount (0 = strategy default)")
	maxBidProfitShare := fs.Float64("max-bid-profit-share", 0, "Override max fraction of profit to bid (0 = strategy default)")
	maxBidBalanceFrac := fs.Float64("max-bid-balance-frac", 0, "Override max fraction of balance per store (0 = strategy default)")
	minProfit := fs.Int64("min-profit", -1, "Override minimum expected net profit (-1 = strategy default)")

	dryRun := fs.Bool("dry-run", false, "Calculate and log decisions without sending write requests to the server")
	observeDelay := fs.Duration("observe-delay", -2, "Override initial observe delay (-2 = strategy default, -1 = disable)")
	openingBidFrac := fs.Float64("opening-bid-frac", 0, "Override opening bid fraction (0 = strategy default)")
	rebidStepFrac := fs.Float64("rebid-step-frac", 0, "Override rebid step fraction (0 = strategy default)")
	selectivity := fs.Float64("selectivity", -2, "Override opportunity-cost selectivity (-2 = strategy default, -1 = disable)")
	avoidDNQ := fs.Bool("avoid-dnq", true, "Allow survival bidding on final rounds if 0 stores owned")
	safetyBuffer := fs.Float64("safety-buffer", 0, "Override shelf safety buffer fraction (0 = strategy default)")
	queuePremium := fs.Int64("queue-premium", 0, "Override congested supplier queue premium (0 = strategy default)")

	_ = fs.Parse(os.Args[1:])

	prof, err := strategy.Get(*strategyName)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	key := strings.TrimSpace(*apiKey)
	if key == "" {
		key = strings.TrimSpace(os.Getenv("BOT_API_KEY"))
	}
	if key == "" {
		slog.Error("--api-key flag or BOT_API_KEY environment variable is required")
		os.Exit(1)
	}

	var logCloser io.Closer
	defer func() {
		if logCloser != nil {
			_ = logCloser.Close()
		}
	}()

	explicitLogPath := strings.TrimSpace(*logFile)
	if explicitLogPath != "" && !strings.EqualFold(explicitLogPath, "none") {
		f, err := openLogFile(explicitLogPath)
		if err != nil {
			configureLogger(*logLevel, os.Stderr)
			slog.Warn("could not open --log-file; logging to stderr only", "path", explicitLogPath, "err", err)
		} else {
			logCloser = f
			configureLogger(*logLevel, io.MultiWriter(os.Stderr, f))
		}
	} else {
		configureLogger(*logLevel, os.Stderr)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	metrics := telemetry.NewTracker()
	gc := client.NewGameClient(*serverURL, key)
	slog.Info("connecting to game server", "server", gc.BaseURL(), "strategy", prof.Name)

	// 1. Identify team.
	identifyStart := time.Now()
	me, err := gc.GetMe(ctx)
	if err != nil {
		slog.Error("failed to identify team via GET /teams/me", "err", err)
		os.Exit(1)
	}
	identifyDur := time.Since(identifyStart)
	metrics.Record("auth_identify", identifyDur)

	if explicitLogPath == "" {
		autoPath := defaultTeamLogPath(me.TeamName)
		if f, err := openLogFile(autoPath); err != nil {
			slog.Warn("could not open default log file; logging to stderr only", "path", autoPath, "err", err)
		} else {
			logCloser = f
			configureLogger(*logLevel, io.MultiWriter(os.Stderr, f))
			slog.Info("logging to file", "path", autoPath)
		}
	}

	slog.Info("team identified",
		"teamName", me.TeamName,
		"displayName", me.DisplayName,
		"balance", me.Balance,
		"strategy", prof.Name,
		"duration", telemetry.FormatDuration(identifyDur),
	)

	// 2. Load and process full map.
	mapLoadStart := time.Now()
	worldState, err := world.LoadFromServer(ctx, gc, me)
	if err != nil {
		slog.Error("failed to load world map from server", "err", err)
		os.Exit(1)
	}
	metrics.Record("map_load", time.Since(mapLoadStart))
	snap := worldState.Snapshot()
	slog.Info("loaded world map",
		"strategy", prof.Name,
		"gameName", snap.GameName,
		"phase", snap.Phase,
		"tick", snap.Tick,
		"zones", len(snap.ZonesByName),
		"outposts", len(snap.OutpostsByName),
		"participants", snap.ParticipantCount,
		"suppliers", len(snap.Supply.Suppliers),
		"avgWholesale", fmt.Sprintf("%.2f", snap.Supply.AvgWholesale),
		"totalSupplyCap", snap.Supply.TotalCapacity,
		"startingBalance", snap.AuctionSettings.StartingBalance,
		"maxStores", snap.AuctionSettings.MaxStoresPerTeam,
		"bidCooldownMs", snap.AuctionSettings.BidCooldownMs,
	)

	if snap.Phase == client.PhaseFinished {
		slog.Info("game is already FINISHED; exiting")
		return
	}

	// 3. Optionally set display name while in LOBBY.
	if name := strings.TrimSpace(*displayName); name != "" {
		if snap.Phase == client.PhaseLobby {
			updated, err := gc.SetDisplayName(ctx, name)
			if err != nil {
				slog.Warn("could not update display name", "displayName", name, "err", err)
			} else {
				slog.Info("updated display name", "displayName", updated.DisplayName)
			}
		} else {
			slog.Warn("skipping --display-name outside LOBBY", "phase", snap.Phase)
		}
	}

	// 4. Build Valuation, Bidding, and Trading configs from the strategy profile + explicit CLI overrides.
	valParams := prof.Valuation
	if *playingTicks > 0 {
		valParams.PlayingTicks = *playingTicks
		valParams.KnownPlayingTicks = true
	} else {
		valParams.KnownPlayingTicks = false
	}
	if *demandPerCust > 0 {
		valParams.DemandPerCustomer = *demandPerCust
	}
	if *elasticityK > 0 {
		valParams.DemandElasticityK = *elasticityK
	}
	if *maxDurFrac > 0 {
		valParams.MaxContractDurationFraction = *maxDurFrac
	}
	if *marginDiscount > 0 {
		valParams.MarginDiscount = *marginDiscount
	}
	if *maxBidProfitShare > 0 {
		valParams.MaxBidProfitShare = *maxBidProfitShare
	}
	if *maxBidBalanceFrac > 0 {
		valParams.MaxBidBalanceFraction = *maxBidBalanceFrac
	}
	if *minProfit >= 0 {
		valParams.MinTargetProfit = *minProfit
	}

	estimator := valuation.NewEstimator(valParams)
	logMapValuationSummary(prof.Name, snap, estimator, metrics)

	syncWorldFromServer := func(syncCtx context.Context) {
		syncStart := time.Now()
		if st, err := gc.GetGameState(syncCtx); err == nil {
			worldState.ApplyGameState(st)
		}
		if updatedMe, err := gc.GetMe(syncCtx); err == nil {
			worldState.ApplyTeamInfo(updatedMe)
		}
		if sups, err := gc.GetSuppliers(syncCtx); err == nil {
			worldState.ApplySuppliers(sups)
		}
		if gm, err := gc.GetGameMap(syncCtx); err == nil && gm != nil && gm.Data != nil {
			worldState.ApplyGameMap(gm)
		}
		syncDur := time.Since(syncStart)
		metrics.Record("world_sync", syncDur)
		slog.Info("timing: synced world state", "duration", telemetry.FormatDuration(syncDur))
	}

	tradeCfg := prof.Trading
	tradeCfg.DryRun = *dryRun
	tradeCfg.Metrics = metrics
	if *safetyBuffer > 0 {
		tradeCfg.SafetyBufferFraction = *safetyBuffer
	}
	if *queuePremium > 0 {
		tradeCfg.QueuePremium = *queuePremium
	}
	trader := trading.New(tradeCfg, gc, worldState, estimator)

	bidCfg := prof.Bidding
	bidCfg.DryRun = *dryRun
	bidCfg.Metrics = metrics
	bidCfg.AvoidDNQ = *avoidDNQ
	if *observeDelay != -2 {
		bidCfg.InitialObserveDelay = *observeDelay
	}
	if *openingBidFrac > 0 {
		bidCfg.OpeningBidFraction = *openingBidFrac
	}
	if *rebidStepFrac > 0 {
		bidCfg.RebidStepFraction = *rebidStepFrac
	}
	if *selectivity != -2 {
		bidCfg.Selectivity = *selectivity
	}
	bidCfg.OnGameReset = func(resetCtx context.Context) {
		trader.Reset()
		syncWorldFromServer(resetCtx)
	}
	bidder := bidding.New(bidCfg, gc, worldState, estimator)

	tradeCh := make(chan struct{}, 1)
	wakeTrader := func() {
		select {
		case tradeCh <- struct{}{}:
		default:
		}
	}
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-tradeCh:
				trader.OnTick(ctx)
			}
		}
	}()

	go bidder.Run(ctx)

	if snap.Phase == client.PhasePlaying {
		trader.PrePriceOwnedStores(ctx)
		wakeTrader()
	}

	// 5. Open SSE stream and handle events until FINISHED or signal.
	finished := make(chan struct{})
	var finishOnce sync.Once
	markFinished := func() { finishOnce.Do(func() { close(finished) }) }

	events := gc.StreamEvents(ctx)

	go func() {
		ticker := time.NewTicker(1 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-finished:
				return
			case <-ticker.C:
				prev := worldState.Snapshot().Phase
				if st, err := gc.GetGameState(ctx); err == nil {
					worldState.ApplyGameState(st)
					switch st.Phase {
					case client.PhaseFinished:
						slog.Info("phase watchdog detected FINISHED")
						markFinished()
						return
					case client.PhasePlaying:
						if prev != client.PhasePlaying {
							if updatedMe, err := gc.GetMe(ctx); err == nil {
								worldState.ApplyTeamInfo(updatedMe)
							}
							slog.Info("entered PLAYING phase; launching initial pricing and contracts",
								"tick", st.Tick,
								"balance", worldState.Snapshot().Balance,
								"ownedStores", worldState.Snapshot().OwnedCount(),
							)
							trader.PrePriceOwnedStores(ctx)
							wakeTrader()
						}
					}
				}
			}
		}
	}()

	go func() {
		for ev := range events {
			handleEvent(ctx, gc, worldState, estimator, bidder, trader, wakeTrader, syncWorldFromServer, me.TeamName, ev, markFinished)
		}
		markFinished()
	}()

	select {
	case <-finished:
		slog.Info("session finished; disconnecting cleanly")
	case sig := <-sigCh:
		slog.Info("received signal; shutting down", "signal", sig.String())
	}
	metrics.LogSummary()
	cancel()
}

func logMapValuationSummary(strategyName string, snap world.Snapshot, estimator *valuation.Estimator, metrics *telemetry.Tracker) {
	rankStart := time.Now()
	ranked := estimator.RankOutposts(snap)
	rankDur := time.Since(rankStart)
	metrics.Record("rank_outposts", rankDur)
	if len(ranked) == 0 {
		slog.Warn("no outposts found on map to evaluate", "rankTime", telemetry.FormatDuration(rankDur))
		return
	}

	knownZones := 0
	for _, v := range ranked {
		if !v.ZonesEstimated {
			knownZones++
		}
	}

	p := estimator.Params()
	slog.Info("timing: outpost profitability ranking",
		"strategy", strategyName,
		"rankTime", telemetry.FormatDuration(rankDur),
		"outposts", len(ranked),
		"exactZoneMaps", knownZones,
		"estimatedByShelfCap", len(ranked)-knownZones,
		"playingTicks", p.PlayingTicks,
		"knownPlayingTicks", p.KnownPlayingTicks,
		"maxContractDur", p.MaxContractDuration(),
		"marginDiscount", p.MarginDiscount,
		"estWholesale", fmt.Sprintf("%.2f", estimator.EstimateWholesaleCost(snap)),
		"reservationPrice", fmt.Sprintf("%.2f", p.DemandElasticityK*snap.Supply.AvgWholesale),
	)

	for i, v := range ranked {
		zonesLabel := strings.Join(v.Zones, ", ")
		if v.ZonesEstimated {
			zonesLabel = "(estimated)"
		}
		slog.Info("outpost valuation",
			"rank", i+1,
			"store", v.OutpostName,
			"zones", zonesLabel,
			"shelfCap", v.ShelfCapacity,
			"estCustomers", fmt.Sprintf("%.1f", v.ExpectedCustomers),
			"optPrice", v.OptimalPrice,
			"unitsPerTick", fmt.Sprintf("%.1f", v.ExpectedUnitsPerTick),
			"grossProfit", int64(v.GrossLifetimeProfit),
			"riskAdjProfit", int64(v.RiskAdjustedProfit),
			"workingCap", v.WorkingCapitalNeeded,
			"maxBid", v.MaxProfitableBid,
		)
	}
}

func handleEvent(
	ctx context.Context,
	gc *client.GameClient,
	worldState *world.State,
	estimator *valuation.Estimator,
	bidder *bidding.Bidder,
	trader *trading.Trader,
	wakeTrader func(),
	syncWorld func(context.Context),
	teamName string,
	ev client.Event,
	markFinished func(),
) {
	prevPhase := worldState.Snapshot().Phase
	worldState.ApplyEvent(ev)

	switch {
	case ev.Status != nil:
		if ev.Status.Connected && ev.Status.Attempt > 1 {
			syncWorld(ctx)
			snap := worldState.Snapshot()
			slog.Info("refreshed state after reconnect", "phase", snap.Phase, "tick", snap.Tick, "balance", snap.Balance)
			if snap.Phase == client.PhaseFinished {
				markFinished()
				return
			}
			if snap.Phase == client.PhaseAuction {
				bidder.Notify()
			} else if snap.Phase == client.PhasePlaying {
				wakeTrader()
			}
		}

	case ev.Tick != nil:
		var myScore, myBalance, myRevenue int64
		for _, entry := range ev.Tick.Leaderboard {
			if entry.TeamName == teamName {
				myScore = entry.Score
				myBalance = entry.Balance
				myRevenue = entry.TotalRevenue
				break
			}
		}
		slog.Info("event: tick",
			"tick", ev.Tick.Tick,
			"phase", ev.Tick.Phase,
			"score", myScore,
			"balance", myBalance,
			"totalRevenue", myRevenue,
			"teams", len(ev.Tick.Leaderboard),
		)
		if ev.Tick.Phase == client.PhaseFinished {
			markFinished()
			return
		}
		if ev.Tick.Phase == client.PhasePlaying {
			time.AfterFunc(150*time.Millisecond, wakeTrader)
		}

	case ev.Auction != nil:
		a := ev.Auction
		if prevPhase != client.PhaseAuction {
			syncWorld(ctx)
			snap := worldState.Snapshot()
			slog.Info("auction started; synced balance and settings",
				"balance", snap.Balance,
				"participants", snap.ParticipantCount,
				"activeRivals", snap.ActiveCompetitorCount(),
				"maxStores", snap.AuctionSettings.MaxStoresPerTeam,
				"bidCooldownMs", snap.AuctionSettings.BidCooldownMs,
			)
		}

		if a.Status == client.AuctionStatusOpen {
			snap := worldState.Snapshot()
			nextBid := a.CurrentHighBid + 1
			if snap.AuctionSettings.MinBid > nextBid {
				nextBid = snap.AuctionSettings.MinBid
			}
			eval := estimator.EvaluateBid(snap, a.StoreName, nextBid)
			slog.Debug("auction round update",
				"roundId", a.RoundID,
				"store", a.StoreName,
				"zones", strings.Join(a.ZoneNames, ", "),
				"shelfCap", a.ShelfCapacity,
				"highBid", a.CurrentHighBid,
				"leader", a.CurrentLeader,
				"profitable", eval.Profitable,
				"maxBid", eval.RecommendedMaxBid,
				"estNetProfit", eval.ExpectedNetProfit,
				"reason", eval.Reason,
			)
			bidder.Notify()
		} else {
			snap := worldState.Snapshot()
			bidder.RecordClosedRound(snap, *a)
			slog.Info("auction closed",
				"roundId", a.RoundID,
				"store", a.StoreName,
				"winOutcome", a.WinOutcome,
				"highBid", a.CurrentHighBid,
				"leader", a.CurrentLeader,
				"activeRivals", snap.ActiveCompetitorCount(),
				"rivalSlotsLeft", snap.RemainingRivalSlots(),
			)
			if a.WinOutcome == client.WinOutcomeFallback || a.CurrentLeader == teamName {
				if st, err := gc.GetGameState(ctx); err == nil {
					worldState.ApplyGameState(st)
				}
				if updatedMe, err := gc.GetMe(ctx); err == nil {
					worldState.ApplyTeamInfo(updatedMe)
					slog.Info("synced balance after auction close",
						"balance", updatedMe.Balance,
						"ownedStores", worldState.Snapshot().OwnedCount(),
					)
				}
				trader.PrePriceOwnedStores(ctx)
			}
			bidder.Notify()
		}

	case ev.Market != nil:
		slog.Debug("event: market", "ownedStores", len(ev.Market.Stores))

	case ev.Contracts != nil:
		slog.Debug("event: contracts",
			"live", len(ev.Contracts.Contracts),
			"expired", len(ev.Contracts.Expired),
			"cancelled", len(ev.Contracts.Cancelled),
		)
		if worldState.Snapshot().Phase == client.PhasePlaying {
			wakeTrader()
		}

	case ev.ZoneStats != nil:
		slog.Debug("event: zone-stats", "zones", len(ev.ZoneStats.Zones))

	case ev.Heartbeat != nil:
		slog.Debug("event: heartbeat")
	}
}

func configureLogger(levelName string, out io.Writer) {
	level := slog.LevelInfo
	switch strings.ToLower(strings.TrimSpace(levelName)) {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: level})))
}

func openLogFile(path string) (*os.File, error) {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	return os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
}

func defaultTeamLogPath(teamName string) string {
	slug := strings.ToLower(strings.TrimSpace(teamName))
	slug = strings.ReplaceAll(slug, " ", "-")
	if slug == "" {
		slug = "bot"
	}
	base := "logs"
	if _, err := os.Stat(filepath.Join("..", "game-server")); err == nil {
		base = filepath.Join("..", "logs")
	}
	abs, err := filepath.Abs(filepath.Join(base, "bots", slug+".log"))
	if err != nil {
		return filepath.Join(base, "bots", slug+".log")
	}
	return abs
}
