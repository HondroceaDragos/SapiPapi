// Command bot connects to The Spice Rush game server using GameClient,
// processes the map (zones, outposts, suppliers), bids automatically in auctions,
// and manages supplier contracts and dynamic pricing during PLAYING.
package main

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
	"github.com/hackathon/sapibot/internal/telemetry"
	"github.com/hackathon/sapibot/internal/trading"
	"github.com/hackathon/sapibot/internal/valuation"
	"github.com/hackathon/sapibot/internal/world"
)

func main() {
	defParams := valuation.DefaultParams()

	serverURL := flag.String("server", "http://localhost:8080", "Game server base URL")
	apiKey := flag.String("api-key", "", "Team API key (or set BOT_API_KEY env var)")
	displayName := flag.String("display-name", "", "Optional team display name (applied in LOBBY)")
	logLevel := flag.String("log-level", "info", "Log level: debug, info, warn, or error")
	logFile := flag.String("log-file", "", "Optional log file path (default: auto-writes to logs/bots/<team>.log; 'none' disables)")

	playingTicks := flag.Int("playing-ticks", 0, "Exact playingTicks if known (0 = unknown/auto: trade continuously until FINISHED)")
	demandPerCust := flag.Float64("demand-per-customer", defParams.DemandPerCustomer, "Configured demandPerCustomer")
	elasticityK := flag.Float64("elasticity-k", defParams.DemandElasticityK, "Configured demandElasticityK")
	maxDurFrac := flag.Float64("max-contract-dur-frac", defParams.MaxContractDurationFraction, "Configured maxContractDurationFraction")
	marginDiscount := flag.Float64("margin-discount", defParams.MarginDiscount, "Realistic profit discount vs monopoly optimum (0-1]")
	maxBidProfitShare := flag.Float64("max-bid-profit-share", defParams.MaxBidProfitShare, "Max fraction of realistic profit to bid on one store (0-1]")
	maxBidBalanceFrac := flag.Float64("max-bid-balance-frac", defParams.MaxBidBalanceFraction, "Max fraction of balance to bid on one store when >=2 slots remain")
	minProfit := flag.Int64("min-profit", defParams.MinTargetProfit, "Minimum expected net profit required for a bid")

	dryRun := flag.Bool("dry-run", false, "Calculate and log decisions without sending write requests to the server")
	observeDelay := flag.Duration("observe-delay", 1500*time.Millisecond, "Wait briefly after a round opens to observe early rival bids")
	openingBidFrac := flag.Float64("opening-bid-frac", 0.20, "Opening bid as a fraction of maxBid when rivals are active")
	rebidStepFrac := flag.Float64("rebid-step-frac", 0.15, "Rebid step as a fraction of remaining headroom (maxBid - highBid)")
	selectivity := flag.Float64("selectivity", 0.90, "Opportunity-cost selectivity in (0, 1]; -1 disables filtering")
	avoidDNQ := flag.Bool("avoid-dnq", true, "Allow up to break-even bidding on final rounds if 0 stores owned")
	safetyBuffer := flag.Float64("safety-buffer", 0.30, "Target shelf safety buffer as a fraction of one tick's sales")
	queuePremium := flag.Int64("queue-premium", 2, "Extra price per unit offered above listed supplier price when congested")
	flag.Parse()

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

	// Cancel context on Ctrl+C / SIGTERM for clean shutdown.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	metrics := telemetry.NewTracker()
	gc := client.NewGameClient(*serverURL, key)
	slog.Info("connecting to game server", "server", gc.BaseURL())

	// 1. Identify team (marks active in LOBBY, or late-identifies in AUCTION/PLAYING).
	identifyStart := time.Now()
	me, err := gc.GetMe(ctx)
	if err != nil {
		slog.Error("failed to identify team via GET /teams/me", "err", err)
		os.Exit(1)
	}
	identifyDur := time.Since(identifyStart)
	metrics.Record("auth_identify", identifyDur)

	// If no --log-file was specified, auto-create logs/bots/<team>.log and tee all logs there.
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
		"duration", telemetry.FormatDuration(identifyDur),
	)

	// 2. Load and process full map (game state, zones, outposts, shelf capacities, suppliers).
	mapLoadStart := time.Now()
	worldState, err := world.LoadFromServer(ctx, gc, me)
	if err != nil {
		slog.Error("failed to load world map from server", "err", err)
		os.Exit(1)
	}
	metrics.Record("map_load", time.Since(mapLoadStart))
	snap := worldState.Snapshot()
	slog.Info("loaded world map",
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

	// 4. Create valuation estimator, auction bidder, and PLAYING-phase trader.
	params := defParams
	if *playingTicks > 0 {
		params.PlayingTicks = *playingTicks
		params.KnownPlayingTicks = true
	} else {
		params.PlayingTicks = defParams.PlayingTicks
		params.KnownPlayingTicks = false
	}
	params.DemandPerCustomer = *demandPerCust
	params.DemandElasticityK = *elasticityK
	params.MaxContractDurationFraction = *maxDurFrac
	params.MarginDiscount = *marginDiscount
	params.MaxBidProfitShare = *maxBidProfitShare
	params.MaxBidBalanceFraction = *maxBidBalanceFrac
	params.MinTargetProfit = *minProfit

	estimator := valuation.NewEstimator(params)
	logMapValuationSummary(snap, estimator, metrics)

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

	trader := trading.New(trading.Config{
		DryRun:               *dryRun,
		SafetyBufferFraction: *safetyBuffer,
		QueuePremium:         *queuePremium,
		Metrics:              metrics,
	}, gc, worldState, estimator)

	bidder := bidding.New(bidding.Config{
		DryRun:              *dryRun,
		InitialObserveDelay: *observeDelay,
		OpeningBidFraction:  *openingBidFrac,
		RebidStepFraction:   *rebidStepFrac,
		Selectivity:         *selectivity,
		AvoidDNQ:            *avoidDNQ,
		Metrics:             metrics,
		OnGameReset: func(resetCtx context.Context) {
			trader.Reset()
			syncWorldFromServer(resetCtx)
		},
	}, gc, worldState, estimator)

	// Dedicated trading worker woken after each tick's SSE batch completes (or on PLAYING entry).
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

	// Dedicated auction bidder goroutine.
	go bidder.Run(ctx)

	// If joining mid-game during PLAYING, immediately start trading.
	if snap.Phase == client.PhasePlaying {
		trader.PrePriceOwnedStores(ctx)
		wakeTrader()
	}

	// 5. Open SSE stream and handle incoming events until FINISHED or signal.
	finished := make(chan struct{})
	var finishOnce sync.Once
	markFinished := func() { finishOnce.Do(func() { close(finished) }) }

	events := gc.StreamEvents(ctx)

	// Phase watchdog: detects FINISHED if missed across a reconnect, and detects AUCTION -> PLAYING
	// at tick 0 so initial contracts are submitted before tick 1 executes.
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

	// Event consumer loop.
	go func() {
		for ev := range events {
			handleEvent(ctx, gc, worldState, estimator, bidder, trader, wakeTrader, syncWorldFromServer, me.TeamName, ev, markFinished)
		}
		// Stream closed (either ctx cancelled, fatal 401, or reconnect limit reached).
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

func logMapValuationSummary(snap world.Snapshot, estimator *valuation.Estimator, metrics *telemetry.Tracker) {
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
			// Fallback wake in case contracts SSE frame is delayed after tick;
			// normally contracts arrives within a few ms and wakes the trader with full fresh state.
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
			// Refresh ownership & exact balance on FALLBACK or whenever we might have won,
			// and immediately pre-price any newly won store so it never sells for 0.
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
		// Contracts is the final event of SimulationEngine's per-tick broadcast batch
		// (tick -> zone-stats -> market -> contracts), so all state for this tick is now fresh.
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
	// If running from <repo>/bot, write to <repo>/logs/bots/<team>.log so it matches runall & .gitignore.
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
