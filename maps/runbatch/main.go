// Command runbatch sequentially runs The Spice Rush games across every map ZIP
// in a folder against a local game-server instance:
//
//  1. Ensures -players teams (default 20) exist on the server:
//     - Uses the 8 built-in local seeded teams (Team Alpha .. Team Theta)
//     - Automatically creates any additional teams (Team Iota .. Team Upsilon, etc.)
//       via POST /admin/teams/named-bulk, caches their API keys in -keys-file, and
//       auto-resets any stale/missing key via POST /admin/teams/{id}/reset-key.
//  2. Builds the bot binary once upfront (currently all teams use bot/; structured
//     via teamSlot.BotKind so swapping specific teams to other bots later is trivial).
//  3. For each *.zip in -maps-dir (sorted, strictly sequential):
//     - Uploads the map ZIP via POST /admin/map/upload (or reuses/replaces existing mapId)
//     - Creates a DRAFT game via POST /admin/game/init
//     - Publishes the draft into LOBBY via POST /admin/game/{id}/publish
//     - Launches all participating bots and waits until GET /admin/lobby reports all connected
//     - Starts the auction via POST /admin/game/{id}/start-auction
//     - Waits for the server to finish (AUCTION -> PLAYING -> FINISHED) and bots to exit
//     - Collects standings from GET /admin/game/{id}/results and appends to results.csv
//  4. Prints a cumulative leaderboard across all completed rounds.
//
// Usage (PowerShell):
//
//	go run .\maps\runbatch\main.go -maps-dir .\maps\generated
//	go run .\maps\runbatch\main.go -maps-dir .\maps\generated -players 20 -limit 2 -auction-seconds 4 -tick-ms 500
package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// teamSlot configures one participating team and which bot implementation it runs.
type teamSlot struct {
	ID      int64
	Name    string
	Slug    string
	APIKey  string
	BotKind string // currently "bot" for all teams
}

// Built-in 8 local seeded teams (verified against game-server Liquibase changelogs).
var seededTeams = []teamSlot{
	{Name: "Team Alpha", Slug: "team-alpha", APIKey: "alpha-key-0000000100000000000000", BotKind: "bot"},
	{Name: "Team Beta", Slug: "team-beta", APIKey: "beta-key-00000000200000000000000", BotKind: "bot"},
	{Name: "Team Gamma", Slug: "team-gamma", APIKey: "gamma-key-0000000300000000000000", BotKind: "bot"},
	{Name: "Team Delta", Slug: "team-delta", APIKey: "delta-key-0000000400000000000000", BotKind: "bot"},
	{Name: "Team Epsilon", Slug: "team-epsilon", APIKey: "epsilon-key-00000050000000000000", BotKind: "bot"},
	{Name: "Team Zeta", Slug: "team-zeta", APIKey: "zeta-key-0000000600000000000000", BotKind: "bot"},
	{Name: "Team Eta", Slug: "team-eta", APIKey: "eta-key-000000007000000000000000", BotKind: "bot"},
	{Name: "Team Theta", Slug: "team-theta", APIKey: "theta-key-0000000800000000000000", BotKind: "bot"},
}

// Greek-alphabet names used automatically for teams 9..24 when -players > 8.
var extraTeamNames = []string{
	"Team Iota",
	"Team Kappa",
	"Team Lambda",
	"Team Mu",
	"Team Nu",
	"Team Xi",
	"Team Omicron",
	"Team Pi",
	"Team Rho",
	"Team Sigma",
	"Team Tau",
	"Team Upsilon",
	"Team Phi",
	"Team Chi",
	"Team Psi",
	"Team Omega",
}

type config struct {
	ServerURL         string
	AdminSecret       string
	MapsDir           string
	BotDir            string
	LogsDir           string
	KeysFile          string
	CompetitionLabel  string
	Strategies        string
	Players           int
	Limit             int
	StartIndex        int
	TickIntervalMs    int64
	PlayingTicks      int64
	AuctionSeconds    int
	StartingBalance   int64
	MaxStoresPerTeam  int
	BidCooldownMs     int64
	AuctionStrategy   string
	BotLogLevel       string
	LobbyTimeout      time.Duration
	RoundTimeout      time.Duration
	CooldownBetween   time.Duration
	CancelExisting    bool
	CancelOnInterrupt bool
	ReplaceMaps       bool
	PassPlayingTicks  bool
}

type adminClient struct {
	baseURL string
	secret  string
	http    *http.Client
}

type mapSummary struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	Description   string `json:"description"`
	ZoneCount     int    `json:"zoneCount"`
	StoreCount    int    `json:"storeCount"`
	SupplierCount int    `json:"supplierCount"`
}

type teamSummary struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
	Spectator   bool   `json:"spectator"`
	Active      bool   `json:"active"`
	Connected   bool   `json:"connected"`
}

type teamCredentials struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	APIKey string `json:"apiKey"`
}

type adminStatus struct {
	Phase      string `json:"phase"`
	Tick       int64  `json:"tick"`
	GameID     *int64 `json:"gameId"`
	GameName   string `json:"gameName"`
	GameStatus string `json:"gameStatus"`
}

type lobbyResponse struct {
	Phase string `json:"phase"`
	Teams []struct {
		ID        int64  `json:"id"`
		Name      string `json:"name"`
		Active    bool   `json:"active"`
		Connected bool   `json:"connected"`
	} `json:"teams"`
}

type gameInitRequest struct {
	Name                        string  `json:"name"`
	CompetitionLabel            string  `json:"competitionLabel,omitempty"`
	TickIntervalMs              int64   `json:"tickIntervalMs"`
	PlayingTicks                int64   `json:"playingTicks"`
	AuctionRoundDurationSeconds int     `json:"auctionRoundDurationSeconds"`
	StartingBalance             int64   `json:"startingBalance"`
	ParticipatingTeamIDs        []int64 `json:"participatingTeamIds"`
	MapID                       int64   `json:"mapId"`
	AuctionBidCooldownMs        *int64  `json:"auctionBidCooldownMs,omitempty"`
	AuctionMaxStoresPerTeam     *int    `json:"auctionMaxStoresPerTeam,omitempty"`
	AuctionStrategy             string  `json:"auctionStrategy,omitempty"`
}

type gameStatusResponse struct {
	GameID       int64  `json:"gameId"`
	GameName     string `json:"gameName"`
	Status       string `json:"status"`
	PlayingTicks int64  `json:"playingTicks"`
	CurrentTick  int64  `json:"currentTick"`
	MapName      string `json:"mapName"`
}

type gameResultsResponse struct {
	Game             gameStatusResponse `json:"game"`
	ResultsAvailable bool               `json:"resultsAvailable"`
	Standings        []teamResult       `json:"standings"`
}

type teamResult struct {
	Rank                int    `json:"rank"`
	TeamID              int64  `json:"teamId"`
	TeamName            string `json:"teamName"`
	Active              bool   `json:"active"`
	FinalScore          int64  `json:"finalScore"`
	Balance             int64  `json:"balance"`
	TotalRevenue        int64  `json:"totalRevenue"`
	InventoryValue      int64  `json:"inventoryValue"`
	ContractRefundValue int64  `json:"contractRefundValue"`
	OwnedStores         int64  `json:"ownedStores"`
}

type aggregateStats struct {
	TeamName   string
	BotKind    string
	Games      int
	Wins       int
	RankSum    int
	TotalScore int64
	TotalRev   int64
	ZeroStores int
}

func main() {
	var cfg config
	flag.StringVar(&cfg.ServerURL, "server", "http://localhost:8080", "Local game-server base URL")
	flag.StringVar(&cfg.AdminSecret, "admin-secret", envOrDefault("ADMIN_SECRET", "changeme-local"), "Admin secret header (or set ADMIN_SECRET env var)")
	flag.StringVar(&cfg.MapsDir, "maps-dir", filepath.Join("maps", "generated"), "Folder containing map .zip files to run sequentially")
	flag.StringVar(&cfg.BotDir, "bot-dir", "bot", "Path to Go bot module directory (all teams currently use this bot)")
	flag.StringVar(&cfg.LogsDir, "logs-dir", filepath.Join("logs", "batch"), "Root output directory for per-round bot logs and results.csv")
	flag.StringVar(&cfg.KeysFile, "keys-file", filepath.Join("logs", "batch", "extra-teams.json"), "Cache file storing generated API keys for teams 9..N")
	flag.StringVar(&cfg.CompetitionLabel, "label", "", "Optional competitionLabel recorded on each game (defaults to batch-<timestamp>)")
	flag.StringVar(&cfg.Strategies, "strategies", "all", "Comma-separated bot strategies assigned round-robin across teams ('all' = all 16 strategies)")
	flag.IntVar(&cfg.Players, "players", 20, "Number of participating teams per round (auto-creates teams > 8 and manages their API keys)")
	flag.IntVar(&cfg.Limit, "limit", 0, "Max number of maps to run (0 = all maps in -maps-dir)")
	flag.IntVar(&cfg.StartIndex, "start", 1, "1-based index of the first map in sorted order to run")
	flag.Int64Var(&cfg.TickIntervalMs, "tick-ms", 2000, "Server tickIntervalMs (500..60000)")
	flag.Int64Var(&cfg.PlayingTicks, "playing-ticks", 50, "Server playingTicks per round")
	flag.IntVar(&cfg.AuctionSeconds, "auction-seconds", 8, "Server auctionRoundDurationSeconds (1..600)")
	flag.Int64Var(&cfg.StartingBalance, "starting-balance", 100000, "Starting cash balance per team")
	flag.IntVar(&cfg.MaxStoresPerTeam, "max-stores", 2, "auctionMaxStoresPerTeam (0 = server default)")
	flag.Int64Var(&cfg.BidCooldownMs, "bid-cooldown-ms", 500, "auctionBidCooldownMs (0 = server default)")
	flag.StringVar(&cfg.AuctionStrategy, "auction-strategy", "SEQUENTIAL", "Auction strategy: SEQUENTIAL (default) or ZONE_PARALLEL")
	flag.StringVar(&cfg.BotLogLevel, "bot-log-level", "info", "Log level passed to each bot (debug, info, warn, error)")
	flag.DurationVar(&cfg.LobbyTimeout, "lobby-timeout", 45*time.Second, "Max time to wait for all bots to join LOBBY")
	flag.DurationVar(&cfg.RoundTimeout, "round-timeout", 30*time.Minute, "Safety timeout for a single game round")
	flag.DurationVar(&cfg.CooldownBetween, "cooldown", 2*time.Second, "Pause between consecutive rounds")
	flag.BoolVar(&cfg.CancelExisting, "cancel-existing", false, "Cancel an already-running game on startup before beginning the batch")
	flag.BoolVar(&cfg.CancelOnInterrupt, "cancel-on-interrupt", true, "Cancel the active game if interrupted with Ctrl+C")
	flag.BoolVar(&cfg.ReplaceMaps, "replace-maps", false, "Delete & re-upload a map if an unused map with the same name already exists (useful when upgrading YAML-only maps to include geo JSONs)")
	flag.BoolVar(&cfg.PassPlayingTicks, "pass-playing-ticks", false, "Pass --playing-ticks to bots (false = realistic unknown game length mode)")
	flag.Parse()

	if cfg.AdminSecret == "" {
		fmt.Fprintln(os.Stderr, "error: -admin-secret or ADMIN_SECRET env var is required")
		os.Exit(1)
	}
	if cfg.Players < 1 || cfg.Players > 60 {
		fmt.Fprintf(os.Stderr, "error: -players must be between 1 and 60 (got %d)\n", cfg.Players)
		os.Exit(1)
	}
	cfg.AuctionStrategy = strings.ToUpper(strings.TrimSpace(cfg.AuctionStrategy))
	if cfg.AuctionStrategy != "" && cfg.AuctionStrategy != "SEQUENTIAL" && cfg.AuctionStrategy != "ZONE_PARALLEL" {
		fmt.Fprintf(os.Stderr, "error: invalid -auction-strategy %q (expected SEQUENTIAL or ZONE_PARALLEL)\n", cfg.AuctionStrategy)
		os.Exit(1)
	}

	mapFiles, err := discoverMapZips(cfg.MapsDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: discover maps in %s: %v\n", cfg.MapsDir, err)
		os.Exit(1)
	}
	if len(mapFiles) == 0 {
		fmt.Fprintf(os.Stderr, "error: no .zip files found in %s\n", cfg.MapsDir)
		os.Exit(1)
	}
	if cfg.StartIndex < 1 || cfg.StartIndex > len(mapFiles) {
		fmt.Fprintf(os.Stderr, "error: -start %d out of range (found %d maps)\n", cfg.StartIndex, len(mapFiles))
		os.Exit(1)
	}
	mapFiles = mapFiles[cfg.StartIndex-1:]
	if cfg.Limit > 0 && cfg.Limit < len(mapFiles) {
		mapFiles = mapFiles[:cfg.Limit]
	}

	runID := time.Now().Format("20060102-150405")
	if strings.TrimSpace(cfg.CompetitionLabel) == "" {
		cfg.CompetitionLabel = "batch-" + runID
	}
	runLogDir := filepath.Join(cfg.LogsDir, runID)
	if err := os.MkdirAll(runLogDir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "error: create run log dir %s: %v\n", runLogDir, err)
		os.Exit(1)
	}

	// Build bot binary once upfront so all rounds launch instantly.
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	botBinaries := make(map[string]string)
	smartExe := filepath.Join(os.TempDir(), fmt.Sprintf("sapibot-batch-%s%s", runID, ext))
	fmt.Printf("Building bot binary from %s -> %s ...\n", cfg.BotDir, smartExe)
	if err := buildGoBot(cfg.BotDir, smartExe); err != nil {
		fmt.Fprintf(os.Stderr, "error: build bot: %v\n", err)
		os.Exit(1)
	}
	defer os.Remove(smartExe)
	botBinaries["bot"] = smartExe

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		sig := <-sigCh
		fmt.Printf("\nReceived %s — stopping active bots and exiting cleanly...\n", sig)
		cancel()
	}()

	adm := &adminClient{
		baseURL: strings.TrimRight(cfg.ServerURL, "/"),
		secret:  cfg.AdminSecret,
		http:    &http.Client{Timeout: 30 * time.Second},
	}

	// Verify server connectivity & admin auth upfront.
	st, err := adm.getStatus(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: could not reach admin API at %s: %v\n", cfg.ServerURL, err)
		os.Exit(1)
	}
	if st.GameID != nil && isRunningGameStatus(st.GameStatus) {
		if cfg.CancelExisting {
			fmt.Printf("Cancelling existing active game #%d (%s, status=%s)...\n", *st.GameID, st.GameName, st.GameStatus)
			if err := adm.cancelGame(ctx, *st.GameID); err != nil {
				fmt.Fprintf(os.Stderr, "error: cancel existing game #%d: %v\n", *st.GameID, err)
				os.Exit(1)
			}
		} else {
			fmt.Fprintf(os.Stderr, "error: server already has an active game #%d (%s, status=%s). Finish/cancel it or re-run with -cancel-existing\n",
				*st.GameID, st.GameName, st.GameStatus)
			os.Exit(1)
		}
	}

	// Provision & resolve all requested teams (auto-creating teams 9..N and caching their API keys).
	strategyList, err := parseStrategyList(cfg.Strategies)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	activeRoster, participantIDs, err := ensureRosterProvisioned(ctx, adm, cfg.Players, cfg.KeysFile, strategyList)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: provision %d teams: %v\n", cfg.Players, err)
		os.Exit(1)
	}

	// Prepare results CSV.
	resultsCSVPath := filepath.Join(runLogDir, "results.csv")
	csvFile, err := os.Create(resultsCSVPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: create results CSV: %v\n", err)
		os.Exit(1)
	}
	defer csvFile.Close()
	csvWriter := csv.NewWriter(csvFile)
	_ = csvWriter.Write([]string{
		"round_num", "map_file", "map_name", "game_id", "duration_sec",
		"rank", "team_name", "bot_kind", "final_score", "balance",
		"total_revenue", "inventory_value", "contract_refund_value", "owned_stores",
	})
	csvWriter.Flush()

	agg := make(map[string]*aggregateStats, len(activeRoster))
	for _, slot := range activeRoster {
		agg[slot.Name] = &aggregateStats{TeamName: slot.Name, BotKind: slot.BotKind}
	}

	fmt.Printf("\nStarting sequential batch %q: %d map(s), %d player(s), auction=%s, tick=%dms, playingTicks=%d, auctionSec=%ds\n",
		cfg.CompetitionLabel, len(mapFiles), len(activeRoster), cfg.AuctionStrategy, cfg.TickIntervalMs, cfg.PlayingTicks, cfg.AuctionSeconds)
	printRosterMix(activeRoster, strategyList)
	fmt.Printf("Logs & CSV: %s\n\n", runLogDir)

	completed := 0
	for idx, zipPath := range mapFiles {
		if ctx.Err() != nil {
			break
		}
		roundNum := idx + 1
		baseFile := filepath.Base(zipPath)
		mapSlug := strings.TrimSuffix(baseFile, filepath.Ext(baseFile))
		fmt.Printf("=== [%d/%d] %s ===\n", roundNum, len(mapFiles), baseFile)

		roundStart := time.Now()
		res, err := runSingleMap(ctx, adm, cfg, botBinaries, activeRoster, participantIDs, zipPath, mapSlug, runLogDir, roundNum)
		roundDur := time.Since(roundStart)
		if err != nil {
			if ctx.Err() != nil {
				fmt.Printf("Round [%d/%d] interrupted.\n", roundNum, len(mapFiles))
				break
			}
			fmt.Fprintf(os.Stderr, "ERROR on [%d/%d] %s: %v\n", roundNum, len(mapFiles), baseFile, err)
			continue
		}

		completed++
		printRoundStandings(res, agg, roundDur)

		for _, tr := range res.Standings {
			botKind := "bot"
			if a, ok := agg[tr.TeamName]; ok {
				botKind = a.BotKind
				a.Games++
				if tr.Rank == 1 {
					a.Wins++
				}
				a.RankSum += tr.Rank
				a.TotalScore += tr.FinalScore
				a.TotalRev += tr.TotalRevenue
				if tr.OwnedStores == 0 {
					a.ZeroStores++
				}
			}
			_ = csvWriter.Write([]string{
				strconv.Itoa(roundNum),
				baseFile,
				res.Game.MapName,
				strconv.FormatInt(res.Game.GameID, 10),
				fmt.Sprintf("%.1f", roundDur.Seconds()),
				strconv.Itoa(tr.Rank),
				tr.TeamName,
				botKind,
				strconv.FormatInt(tr.FinalScore, 10),
				strconv.FormatInt(tr.Balance, 10),
				strconv.FormatInt(tr.TotalRevenue, 10),
				strconv.FormatInt(tr.InventoryValue, 10),
				strconv.FormatInt(tr.ContractRefundValue, 10),
				strconv.FormatInt(tr.OwnedStores, 10),
			})
		}
		csvWriter.Flush()

		if idx+1 < len(mapFiles) && cfg.CooldownBetween > 0 && ctx.Err() == nil {
			select {
			case <-ctx.Done():
			case <-time.After(cfg.CooldownBetween):
			}
		}
	}

	printTournamentSummary(completed, len(mapFiles), agg, resultsCSVPath)
}

// ensureRosterProvisioned returns `players` ready-to-run teamSlots with valid API keys.
// Teams 1..8 use the seeded local keys; teams 9..N are created automatically on the server
// via POST /admin/teams/named-bulk, cached in keysFile, and verified (auto-resetting keys if stale).
func ensureRosterProvisioned(ctx context.Context, adm *adminClient, players int, keysFile string, strategyList []string) ([]teamSlot, []int64, error) {
	desired := make([]teamSlot, 0, players)
	for i := 0; i < players; i++ {
		strat := strategyList[i%len(strategyList)]
		if i < len(seededTeams) {
			slot := seededTeams[i]
			slot.BotKind = strat
			desired = append(desired, slot)
			continue
		}
		extraIdx := i - len(seededTeams)
		var name string
		if extraIdx < len(extraTeamNames) {
			name = extraTeamNames[extraIdx]
		} else {
			name = fmt.Sprintf("Team Bot %02d", i+1)
		}
		desired = append(desired, teamSlot{
			Name:    name,
			Slug:    slugify(name),
			BotKind: strat,
		})
	}

	cachedKeys := loadKeyCache(keysFile)
	cacheDirty := false

	serverTeams, err := adm.listTeams(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("list teams: %w", err)
	}
	teamByName := make(map[string]teamSummary, len(serverTeams))
	for _, t := range serverTeams {
		if !t.Spectator {
			teamByName[t.Name] = t
		}
	}

	// Create any missing teams in batches of up to 30 via POST /admin/teams/named-bulk.
	var missingNames []string
	for _, d := range desired {
		if _, exists := teamByName[d.Name]; !exists {
			missingNames = append(missingNames, d.Name)
		}
	}
	if len(missingNames) > 0 {
		fmt.Printf("Creating %d additional team(s) on server: %s\n", len(missingNames), strings.Join(missingNames, ", "))
		for start := 0; start < len(missingNames); start += 30 {
			end := start + 30
			if end > len(missingNames) {
				end = len(missingNames)
			}
			created, err := adm.createNamedTeams(ctx, missingNames[start:end])
			if err != nil {
				return nil, nil, fmt.Errorf("create teams: %w", err)
			}
			for _, c := range created {
				cachedKeys[c.Name] = c.APIKey
				cacheDirty = true
				teamByName[c.Name] = teamSummary{ID: c.ID, Name: c.Name}
			}
		}
	}

	// Verify API keys for every desired team; if an existing extra team has no cached key
	// or its cached key fails GET /teams/me, reset its key automatically.
	roster := make([]teamSlot, 0, len(desired))
	participantIDs := make([]int64, 0, len(desired))
	resetCount := 0
	for _, d := range desired {
		st, ok := teamByName[d.Name]
		if !ok {
			return nil, nil, fmt.Errorf("team %q still missing on server after provisioning", d.Name)
		}
		key := d.APIKey
		if key == "" {
			key = cachedKeys[d.Name]
		}
		if key == "" || !adm.verifyTeamKey(ctx, key) {
			creds, err := adm.resetTeamKey(ctx, st.ID)
			if err != nil {
				return nil, nil, fmt.Errorf("reset api key for %q (id=%d): %w", d.Name, st.ID, err)
			}
			key = creds.APIKey
			cachedKeys[d.Name] = key
			cacheDirty = true
			resetCount++
		}
		d.ID = st.ID
		d.APIKey = key
		roster = append(roster, d)
		participantIDs = append(participantIDs, st.ID)
	}

	if cacheDirty {
		if err := saveKeyCache(keysFile, cachedKeys); err != nil {
			fmt.Fprintf(os.Stderr, "warning: could not save team keys cache to %s: %v\n", keysFile, err)
		} else {
			fmt.Printf("Saved extra team API keys to %s (created=%d, reset=%d)\n", keysFile, len(missingNames), resetCount)
		}
	}

	return roster, participantIDs, nil
}

func runSingleMap(
	ctx context.Context,
	adm *adminClient,
	cfg config,
	botBinaries map[string]string,
	roster []teamSlot,
	participantIDs []int64,
	zipPath string,
	mapSlug string,
	runLogDir string,
	roundNum int,
) (*gameResultsResponse, error) {
	// 1. Read map name from map.yaml inside ZIP; reuse or replace existing mapId.
	mapName, err := readMapNameFromZip(zipPath)
	if err != nil {
		return nil, fmt.Errorf("read map.yaml from %s: %w", zipPath, err)
	}
	mapID, reused, err := adm.ensureMapUploaded(ctx, zipPath, mapName, cfg.ReplaceMaps)
	if err != nil {
		return nil, fmt.Errorf("upload map %q: %w", mapName, err)
	}
	if reused {
		fmt.Printf("  [1/5] Map %q already on server (mapId=%d)\n", mapName, mapID)
	} else {
		fmt.Printf("  [1/5] Uploaded map %q (mapId=%d)\n", mapName, mapID)
	}

	// 2. Create draft game via POST /admin/game/init.
	gameName := fmt.Sprintf("%s #%02d - %s", cfg.CompetitionLabel, roundNum, mapName)
	if len(gameName) > 200 {
		gameName = gameName[:200]
	}
	initReq := gameInitRequest{
		Name:                        gameName,
		CompetitionLabel:            cfg.CompetitionLabel,
		TickIntervalMs:              cfg.TickIntervalMs,
		PlayingTicks:                cfg.PlayingTicks,
		AuctionRoundDurationSeconds: cfg.AuctionSeconds,
		StartingBalance:             cfg.StartingBalance,
		ParticipatingTeamIDs:        participantIDs,
		MapID:                       mapID,
		AuctionStrategy:             cfg.AuctionStrategy,
	}
	if cfg.BidCooldownMs > 0 {
		v := cfg.BidCooldownMs
		initReq.AuctionBidCooldownMs = &v
	}
	if cfg.MaxStoresPerTeam > 0 {
		v := cfg.MaxStoresPerTeam
		initReq.AuctionMaxStoresPerTeam = &v
	}
	gameID, err := adm.initGame(ctx, initReq)
	if err != nil {
		return nil, fmt.Errorf("init draft game: %w", err)
	}

	// 3. Publish draft into LOBBY via POST /admin/game/{id}/publish.
	if err := adm.publishGame(ctx, gameID); err != nil {
		return nil, fmt.Errorf("publish game #%d: %w", gameID, err)
	}
	fmt.Printf("  [2/5] Created & published game #%d (%s, %d players) -> LOBBY\n", gameID, mapName, len(roster))

	// 4. Launch all bots for this round and wait for them to connect in LOBBY.
	roundLogs := filepath.Join(runLogDir, fmt.Sprintf("%02d-%s", roundNum, mapSlug))
	if err := os.MkdirAll(roundLogs, 0o755); err != nil {
		return nil, fmt.Errorf("create round log dir: %w", err)
	}

	botCtx, cancelBots := context.WithCancel(ctx)
	var botWG sync.WaitGroup
	var botMu sync.Mutex
	var procs []*os.Process

	stopBots := func(grace time.Duration) {
		done := make(chan struct{})
		go func() {
			botWG.Wait()
			close(done)
		}()
		select {
		case <-done:
			cancelBots()
			return
		case <-time.After(grace):
		}
		cancelBots()
		botMu.Lock()
		for _, p := range procs {
			_ = p.Kill()
		}
		botMu.Unlock()
		<-done
	}

	roundFinished := false
	defer func() {
		if !roundFinished {
			stopBots(2 * time.Second)
			if cfg.CancelOnInterrupt && ctx.Err() != nil {
				cancelCtx, cancelTO := context.WithTimeout(context.Background(), 5*time.Second)
				_ = adm.cancelGame(cancelCtx, gameID)
				cancelTO()
			}
		}
	}()

	for _, slot := range roster {
		bin := botBinaries["bot"]
		logPath := filepath.Join(roundLogs, slot.Slug+".log")
		args := []string{
			"--server", cfg.ServerURL,
			"--api-key", slot.APIKey,
			"--strategy", slot.BotKind,
			"--log-level", cfg.BotLogLevel,
			"--log-file", logPath,
		}
		if cfg.PassPlayingTicks {
			args = append(args, "--playing-ticks", strconv.FormatInt(cfg.PlayingTicks, 10))
		}
		cmd := exec.CommandContext(botCtx, bin, args...)
		cmd.Stdout = io.Discard
		cmd.Stderr = io.Discard
		if err := cmd.Start(); err != nil {
			return nil, fmt.Errorf("start bot %s: %w", slot.Name, err)
		}
		botMu.Lock()
		procs = append(procs, cmd.Process)
		botMu.Unlock()
		botWG.Add(1)
		go func(c *exec.Cmd) {
			defer botWG.Done()
			_ = c.Wait()
		}(cmd)
		time.Sleep(40 * time.Millisecond)
	}

	if err := waitForLobbyConnected(ctx, adm, roster, cfg.LobbyTimeout); err != nil {
		return nil, fmt.Errorf("wait for bots in lobby: %w", err)
	}
	fmt.Printf("  [3/5] All %d bots joined LOBBY\n", len(roster))

	// 5. Start the auction (server automatically transitions AUCTION -> PLAYING -> FINISHED).
	if err := adm.startAuction(ctx, gameID); err != nil {
		return nil, fmt.Errorf("start auction for game #%d: %w", gameID, err)
	}
	fmt.Printf("  [4/5] Auction started — waiting for game #%d to finish...\n", gameID)

	if err := waitForGameFinish(ctx, adm, gameID, cfg.RoundTimeout); err != nil {
		return nil, fmt.Errorf("wait for game #%d finish: %w", gameID, err)
	}
	roundFinished = true
	stopBots(8 * time.Second)

	results, err := adm.getGameResults(ctx, gameID)
	if err != nil {
		return nil, fmt.Errorf("fetch results for game #%d: %w", gameID, err)
	}
	fmt.Printf("  [5/5] Game #%d FINISHED\n", gameID)
	return results, nil
}

func waitForLobbyConnected(ctx context.Context, adm *adminClient, roster []teamSlot, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	want := make(map[string]bool, len(roster))
	for _, s := range roster {
		want[s.Name] = true
	}
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		lobby, err := adm.getLobby(ctx)
		if err == nil {
			connected := 0
			for _, t := range lobby.Teams {
				if want[t.Name] && t.Connected {
					connected++
				}
			}
			if connected == len(roster) {
				return nil
			}
			if time.Now().After(deadline) {
				var missing []string
				seen := map[string]bool{}
				for _, t := range lobby.Teams {
					if want[t.Name] && t.Connected {
						seen[t.Name] = true
					}
				}
				for _, s := range roster {
					if !seen[s.Name] {
						missing = append(missing, s.Name)
					}
				}
				return fmt.Errorf("timeout waiting for lobby (%d/%d connected; missing: %s)", connected, len(roster), strings.Join(missing, ", "))
			}
		} else if time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(400 * time.Millisecond):
		}
	}
}

func waitForGameFinish(ctx context.Context, adm *adminClient, gameID int64, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	lastPhase := ""
	lastTickLog := int64(-1)
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out after %s waiting for game #%d to finish", timeout, gameID)
		}
		st, err := adm.getGameStatus(ctx, gameID)
		if err == nil {
			if st.Status != lastPhase {
				fmt.Printf("        phase -> %s\n", st.Status)
				lastPhase = st.Status
			}
			if st.Status == "PLAYING" && st.CurrentTick > 0 && st.CurrentTick/10 != lastTickLog {
				lastTickLog = st.CurrentTick / 10
				fmt.Printf("        tick %d/%d\n", st.CurrentTick, st.PlayingTicks)
			}
			if st.Status == "FINISHED" {
				return nil
			}
			if st.Status == "CANCELLED" {
				return errors.New("game was cancelled externally")
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(1500 * time.Millisecond):
		}
	}
}

// --- Admin HTTP helpers ---

func (a *adminClient) doJSON(ctx context.Context, method, path string, reqBody any, respOut any) error {
	var body io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.baseURL+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("X-Admin-Secret", a.secret)
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("%s %s -> HTTP %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if respOut != nil && len(data) > 0 {
		if err := json.Unmarshal(data, respOut); err != nil {
			return fmt.Errorf("decode %s %s: %w", method, path, err)
		}
	}
	return nil
}

func (a *adminClient) verifyTeamKey(ctx context.Context, apiKey string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.baseURL+"/teams/me", nil)
	if err != nil {
		return false
	}
	req.Header.Set("X-Api-Key", apiKey)
	resp, err := a.http.Do(req)
	if err != nil {
		return false
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}

func (a *adminClient) getStatus(ctx context.Context) (*adminStatus, error) {
	var out adminStatus
	if err := a.doJSON(ctx, http.MethodGet, "/admin/status", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (a *adminClient) listTeams(ctx context.Context) ([]teamSummary, error) {
	var out []teamSummary
	if err := a.doJSON(ctx, http.MethodGet, "/admin/teams", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (a *adminClient) createNamedTeams(ctx context.Context, names []string) ([]teamCredentials, error) {
	var out []teamCredentials
	body := map[string]any{"names": names}
	if err := a.doJSON(ctx, http.MethodPost, "/admin/teams/named-bulk", body, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (a *adminClient) resetTeamKey(ctx context.Context, teamID int64) (*teamCredentials, error) {
	var out teamCredentials
	if err := a.doJSON(ctx, http.MethodPost, fmt.Sprintf("/admin/teams/%d/reset-key", teamID), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (a *adminClient) listMaps(ctx context.Context) ([]mapSummary, error) {
	var out []mapSummary
	if err := a.doJSON(ctx, http.MethodGet, "/admin/maps", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (a *adminClient) deleteMap(ctx context.Context, mapID int64) error {
	return a.doJSON(ctx, http.MethodDelete, fmt.Sprintf("/admin/map/%d", mapID), nil, nil)
}

func (a *adminClient) ensureMapUploaded(ctx context.Context, zipPath, mapName string, replaceExisting bool) (mapID int64, reused bool, err error) {
	maps, err := a.listMaps(ctx)
	if err != nil {
		return 0, false, err
	}
	for _, m := range maps {
		if m.Name == mapName {
			if !replaceExisting {
				return m.ID, true, nil
			}
			if delErr := a.deleteMap(ctx, m.ID); delErr != nil {
				fmt.Printf("  note: could not replace map %q (id=%d, likely referenced by saved games): %v; reusing existing\n", mapName, m.ID, delErr)
				return m.ID, true, nil
			}
			break
		}
	}

	zipBytes, err := os.ReadFile(zipPath)
	if err != nil {
		return 0, false, err
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file", filepath.Base(zipPath))
	if err != nil {
		return 0, false, err
	}
	if _, err := part.Write(zipBytes); err != nil {
		return 0, false, err
	}
	if err := mw.Close(); err != nil {
		return 0, false, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/admin/map/upload", &body)
	if err != nil {
		return 0, false, err
	}
	req.Header.Set("X-Admin-Secret", a.secret)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := a.http.Do(req)
	if err != nil {
		return 0, false, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, false, fmt.Errorf("POST /admin/map/upload -> HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	var uploaded struct {
		MapID int64  `json:"mapId"`
		Name  string `json:"name"`
	}
	if err := json.Unmarshal(data, &uploaded); err != nil {
		return 0, false, err
	}
	return uploaded.MapID, false, nil
}

func (a *adminClient) initGame(ctx context.Context, req gameInitRequest) (int64, error) {
	var out struct {
		GameID int64 `json:"gameId"`
	}
	if err := a.doJSON(ctx, http.MethodPost, "/admin/game/init", req, &out); err != nil {
		return 0, err
	}
	return out.GameID, nil
}

func (a *adminClient) publishGame(ctx context.Context, gameID int64) error {
	return a.doJSON(ctx, http.MethodPost, fmt.Sprintf("/admin/game/%d/publish", gameID), nil, nil)
}

func (a *adminClient) getLobby(ctx context.Context) (*lobbyResponse, error) {
	var out lobbyResponse
	if err := a.doJSON(ctx, http.MethodGet, "/admin/lobby", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (a *adminClient) startAuction(ctx context.Context, gameID int64) error {
	return a.doJSON(ctx, http.MethodPost, fmt.Sprintf("/admin/game/%d/start-auction", gameID), nil, nil)
}

func (a *adminClient) cancelGame(ctx context.Context, gameID int64) error {
	return a.doJSON(ctx, http.MethodPost, fmt.Sprintf("/admin/game/%d/cancel", gameID), nil, nil)
}

func (a *adminClient) getGameStatus(ctx context.Context, gameID int64) (*gameStatusResponse, error) {
	var out gameStatusResponse
	if err := a.doJSON(ctx, http.MethodGet, fmt.Sprintf("/admin/game/%d/status", gameID), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (a *adminClient) getGameResults(ctx context.Context, gameID int64) (*gameResultsResponse, error) {
	var out gameResultsResponse
	if err := a.doJSON(ctx, http.MethodGet, fmt.Sprintf("/admin/game/%d/results", gameID), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// --- Utilities ---

func loadKeyCache(path string) map[string]string {
	out := make(map[string]string)
	data, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	_ = json.Unmarshal(data, &out)
	return out
}

func saveKeyCache(path string, keys map[string]string) error {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	data, err := json.MarshalIndent(keys, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

func discoverMapZips(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var zips []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if strings.EqualFold(filepath.Ext(e.Name()), ".zip") {
			zips = append(zips, filepath.Join(dir, e.Name()))
		}
	}
	sort.Strings(zips)
	return zips, nil
}

func readMapNameFromZip(zipPath string) (string, error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return "", err
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.Name != "map.yaml" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return "", err
		}
		defer rc.Close()
		scanner := bufio.NewScanner(rc)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if strings.HasPrefix(line, "name:") {
				val := strings.TrimSpace(strings.TrimPrefix(line, "name:"))
				val = strings.Trim(val, `"'`)
				if val != "" {
					return val, nil
				}
			}
		}
		return "", errors.New("map.yaml missing non-blank name field")
	}
	return "", errors.New("ZIP does not contain map.yaml")
}

func buildGoBot(botDir, outPath string) error {
	cmd := exec.Command("go", "build", "-o", outPath, "./cmd/bot")
	cmd.Dir = botDir
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func isRunningGameStatus(status string) bool {
	return status == "CREATED" || status == "AUCTION" || status == "PLAYING"
}

func envOrDefault(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func parseStrategyList(raw string) ([]string, error) {
	all := []string{
		"balanced", "proxy", "scalper", "inchworm", "greedy", "shark",
		"bully", "shill", "longterm", "patient", "whale", "shortterm",
		"scavenger", "sniper", "supplylord", "monopolist",
	}
	valid := make(map[string]bool, len(all))
	for _, name := range all {
		valid[name] = true
	}
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" || s == "all" {
		return all, nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if !valid[p] {
			return nil, fmt.Errorf("unknown strategy %q in -strategies (valid: all, %s)", p, strings.Join(all, ", "))
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return all, nil
	}
	return out, nil
}

func slugify(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	return strings.ReplaceAll(s, " ", "-")
}

func printRosterMix(roster []teamSlot, strategyList []string) {
	counts := make(map[string]int, len(strategyList))
	for _, slot := range roster {
		counts[slot.BotKind]++
	}
	parts := make([]string, 0, len(strategyList))
	for _, s := range strategyList {
		parts = append(parts, fmt.Sprintf("%s=%d", s, counts[s]))
	}
	fmt.Printf("Bot strategy mix: %s\n", strings.Join(parts, ", "))
}

func printRoundStandings(res *gameResultsResponse, agg map[string]*aggregateStats, dur time.Duration) {
	fmt.Printf("  Results (%s, top 8 of %d):\n", dur.Round(time.Second), len(res.Standings))
	limit := len(res.Standings)
	if limit > 8 {
		limit = 8
	}
	for _, tr := range res.Standings[:limit] {
		kind := "bot"
		if a, ok := agg[tr.TeamName]; ok {
			kind = a.BotKind
		}
		fmt.Printf("    #%2d %-14s [%-10s] score=%7d  rev=%7d  bal=%7d  stores=%d\n",
			tr.Rank, tr.TeamName, kind, tr.FinalScore, tr.TotalRevenue, tr.Balance, tr.OwnedStores)
	}
	fmt.Println()
}

func printTournamentSummary(completed, total int, agg map[string]*aggregateStats, csvPath string) {
	fmt.Printf("\n================ BATCH SUMMARY (%d/%d rounds completed) ================\n", completed, total)
	rows := make([]*aggregateStats, 0, len(agg))
	for _, a := range agg {
		if a.Games > 0 {
			rows = append(rows, a)
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].TotalScore != rows[j].TotalScore {
			return rows[i].TotalScore > rows[j].TotalScore
		}
		return rows[i].TeamName < rows[j].TeamName
	})
	for i, r := range rows {
		avgRank := float64(r.RankSum) / float64(r.Games)
		avgScore := float64(r.TotalScore) / float64(r.Games)
		fmt.Printf("  %2d. %-14s [%-10s]  wins=%2d/%d  avgRank=%5.2f  avgScore=%8.0f  zeroStoreGames=%d\n",
			i+1, r.TeamName, r.BotKind, r.Wins, r.Games, avgRank, avgScore, r.ZeroStores)
	}

	// Strategy-level rollup across all teams sharing each BotKind.
	byStrat := make(map[string]*aggregateStats)
	for _, r := range rows {
		s, ok := byStrat[r.BotKind]
		if !ok {
			s = &aggregateStats{TeamName: r.BotKind, BotKind: r.BotKind}
			byStrat[r.BotKind] = s
		}
		s.Games += r.Games
		s.Wins += r.Wins
		s.RankSum += r.RankSum
		s.TotalScore += r.TotalScore
		s.TotalRev += r.TotalRev
		s.ZeroStores += r.ZeroStores
	}
	if len(byStrat) > 1 {
		sRows := make([]*aggregateStats, 0, len(byStrat))
		for _, s := range byStrat {
			sRows = append(sRows, s)
		}
		sort.Slice(sRows, func(i, j int) bool {
			ai := float64(sRows[i].TotalScore) / float64(sRows[i].Games)
			aj := float64(sRows[j].TotalScore) / float64(sRows[j].Games)
			return ai > aj
		})
		fmt.Println("\n---------------- STRATEGY LEADERBOARD ----------------")
		for i, s := range sRows {
			avgRank := float64(s.RankSum) / float64(s.Games)
			avgScore := float64(s.TotalScore) / float64(s.Games)
			fmt.Printf("  %d. %-12s  teamGames=%3d  wins=%2d  avgRank=%5.2f  avgScore=%8.0f  zeroStore=%d\n",
				i+1, s.BotKind, s.Games, s.Wins, avgRank, avgScore, s.ZeroStores)
		}
	}
	fmt.Printf("Full results CSV: %s\n", csvPath)
}
