// Brute Force Machine — standalone training robot for The Spice Rush.
//
// Persona: Always tries its bets.
//   - Auction: Never gives up on an open round. Relentlessly re-bids across all
//     eligible open rounds whenever outbid, cycling round-robin and honoring
//     the server cooldown until it wins its store cap or hits its cash floor.
//   - Contracts: Systematically probes all suppliers in rotation, bumping queue
//     offers by +1 whenever a contract expires unactivated.
//   - Pricing: Exhaustively sweeps a ladder of candidate prices per store,
//     measures revenue per tick for each bet, and locks onto the top earner
//     with periodic re-sweeps.
//
// Run standalone (no other files needed):
//   go run brute_force_machine.go --server http://localhost:8080 --api-key <YOUR_KEY>
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// --- API & SSE Wire Types ---

type Supplier struct {
	Id              int64  `json:"id"`
	Name            string `json:"name"`
	ProductCategory string `json:"productCategory"`
	QualityTier     string `json:"qualityTier"`
	PricePerUnit    int64  `json:"pricePerUnit"`
	CapacityPerTick int    `json:"capacityPerTick"`
	UsedCapacity    int    `json:"usedCapacity"`
}

type TeamInfo struct {
	TeamName    string `json:"teamName"`
	DisplayName string `json:"displayName"`
	Balance     int64  `json:"balance"`
}

type AuctionSettings struct {
	StartingBalance      int64 `json:"startingBalance"`
	RoundDurationSeconds int   `json:"roundDurationSeconds"`
	PollIntervalMs       int64 `json:"pollIntervalMs"`
	BidCooldownMs        int64 `json:"bidCooldownMs"`
	MaxStoresPerTeam     int   `json:"maxStoresPerTeam"`
	MinBid               int64 `json:"minBid"`
	MaxBid               int64 `json:"maxBid"`
}

type PublicPrice struct {
	ProductCategory string `json:"productCategory"`
	QualityTier     string `json:"qualityTier"`
	Price           int64  `json:"price"`
}

type PublicStore struct {
	Id      int64         `json:"id"`
	Name    string        `json:"name"`
	Rating  float64       `json:"rating"`
	Owner   string        `json:"owner"`
	Pricing []PublicPrice `json:"pricing"`
}

type ZoneInfo struct {
	Id         int64  `json:"id"`
	Name       string `json:"name"`
	Population int    `json:"population"`
}

type GameStateResponse struct {
	Phase           string           `json:"phase"`
	Tick            int64            `json:"tick"`
	AuctionSettings *AuctionSettings `json:"auctionSettings"`
	Stores          []PublicStore    `json:"stores"`
	Zones           []ZoneInfo       `json:"zones"`
}

type StoreDetailResponse struct {
	Id            int64         `json:"id"`
	Name          string        `json:"name"`
	Rating        float64       `json:"rating"`
	ShelfCapacity int           `json:"shelfCapacity"`
	Owner         string        `json:"owner"`
	Pricing       []PublicPrice `json:"pricing"`
}

type LeaderboardEntry struct {
	TeamName     string `json:"teamName"`
	Score        int64  `json:"score"`
	Balance      int64  `json:"balance"`
	TotalRevenue int64  `json:"totalRevenue"`
}

type TickEvent struct {
	Tick        int64              `json:"tick"`
	Phase       string             `json:"phase"`
	Leaderboard []LeaderboardEntry `json:"leaderboard"`
}

type AuctionEvent struct {
	RoundId        int64    `json:"roundId"`
	StoreName      string   `json:"storeName"`
	ShelfCapacity  int      `json:"shelfCapacity"`
	CurrentHighBid int64    `json:"currentHighBid"`
	CurrentLeader  string   `json:"currentLeader"`
	EndsAtEpochMs  int64    `json:"endsAtEpochMs"`
	Restricted     bool     `json:"restricted"`
	Status         string   `json:"status"`
	ZoneNames      []string `json:"zoneNames"`
	WinOutcome     string   `json:"winOutcome"`
}

type InventoryItem struct {
	ProductCategory string `json:"productCategory"`
	QualityTier     string `json:"qualityTier"`
	Quantity        int    `json:"quantity"`
}

type StoreState struct {
	StoreId        int64           `json:"storeId"`
	StoreName      string          `json:"storeName"`
	Rating         float64         `json:"rating"`
	ShelfCapacity  int             `json:"shelfCapacity"`
	UsedShelfSpace int             `json:"usedShelfSpace"`
	Inventory      []InventoryItem `json:"inventory"`
}

type MarketEvent struct {
	Stores []StoreState `json:"stores"`
}

type ContractState struct {
	ContractId      int64  `json:"contractId"`
	SupplierId      int64  `json:"supplierId"`
	SupplierName    string `json:"supplierName"`
	StoreId         int64  `json:"storeId"`
	QuantityPerTick int    `json:"quantityPerTick"`
	OfferedPrice    int64  `json:"offeredPrice"`
	DurationTicks   int    `json:"durationTicks"`
	StartTick       *int64 `json:"startTick"`
	EndTick         int64  `json:"endTick"`
	Status          string `json:"status"`
}

type ContractsEvent struct {
	Contracts []ContractState `json:"contracts"`
	Expired   []int64         `json:"expired"`
	Cancelled []int64         `json:"cancelled"`
}

type ZoneStoreStat struct {
	StoreId   int64   `json:"storeId"`
	StoreName string  `json:"storeName"`
	Rating    float64 `json:"rating"`
	OwnerTeam string  `json:"ownerTeam"`
}

type ZoneStat struct {
	ZoneId     int64           `json:"zoneId"`
	ZoneName   string          `json:"zoneName"`
	Population int             `json:"population"`
	Stores     []ZoneStoreStat `json:"stores"`
}

type ZoneStatsEvent struct {
	Zones []ZoneStat `json:"zones"`
}

type SSEEvent struct {
	Tick      *TickEvent
	Auction   *AuctionEvent
	Market    *MarketEvent
	Contracts *ContractsEvent
	ZoneStats *ZoneStatsEvent
}

// --- HTTP + SSE Client ---

type APIError struct {
	StatusCode int
	Method     string
	Path       string
	Body       string
	RetryAfter time.Duration
}

func (e *APIError) Error() string {
	if e.Body != "" {
		return fmt.Sprintf("%s %s: HTTP %d: %s", e.Method, e.Path, e.StatusCode, e.Body)
	}
	return fmt.Sprintf("%s %s: HTTP %d", e.Method, e.Path, e.StatusCode)
}

type Client struct {
	baseURL  string
	apiKey   string
	restHTTP *http.Client
	sseHTTP  *http.Client
}

func NewClient(baseURL, apiKey string) *Client {
	return &Client{
		baseURL:  strings.TrimRight(baseURL, "/"),
		apiKey:   apiKey,
		restHTTP: &http.Client{Timeout: 10 * time.Second},
		sseHTTP:  &http.Client{},
	}
}

func (c *Client) GetSuppliers(ctx context.Context) ([]Supplier, error) {
	var out []Supplier
	err := c.get(ctx, "/suppliers", &out)
	return out, err
}

func (c *Client) GetMe(ctx context.Context) (*TeamInfo, error) {
	var out TeamInfo
	err := c.get(ctx, "/teams/me", &out)
	return &out, err
}

func (c *Client) SetDisplayName(ctx context.Context, name string) error {
	return c.sendJSON(ctx, http.MethodPut, "/teams/me", map[string]string{"displayName": name})
}

func (c *Client) GetGameState(ctx context.Context) (*GameStateResponse, error) {
	var out GameStateResponse
	err := c.get(ctx, "/game/state", &out)
	return &out, err
}

func (c *Client) GetStoreDetail(ctx context.Context, storeID int64) (*StoreDetailResponse, error) {
	var out StoreDetailResponse
	err := c.get(ctx, fmt.Sprintf("/stores/%d", storeID), &out)
	return &out, err
}

func (c *Client) PlaceBid(ctx context.Context, roundID, amount int64) error {
	return c.sendJSON(ctx, http.MethodPost, "/auction/bid", map[string]int64{
		"roundId": roundID,
		"amount":  amount,
	})
}

func (c *Client) SubmitContract(ctx context.Context, supplierID, storeID int64, qty int, offeredPrice int64, dur int) error {
	return c.sendJSON(ctx, http.MethodPost, "/contracts", map[string]any{
		"supplierId":      supplierID,
		"storeId":         storeID,
		"quantityPerTick": qty,
		"offeredPrice":    offeredPrice,
		"durationTicks":   dur,
	})
}

func (c *Client) SetPricing(ctx context.Context, storeID int64, category, tier string, price int64) error {
	return c.sendJSON(ctx, http.MethodPut, fmt.Sprintf("/stores/%d/pricing", storeID), map[string]any{
		"productCategory": category,
		"qualityTier":     tier,
		"price":           price,
	})
}

func (c *Client) get(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-Api-Key", c.apiKey)
	resp, err := c.restHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return &APIError{
			StatusCode: resp.StatusCode,
			Method:     http.MethodGet,
			Path:       path,
			Body:       strings.TrimSpace(string(raw)),
			RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After")),
		}
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (c *Client) sendJSON(ctx context.Context, method, path string, body any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("X-Api-Key", c.apiKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.restHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return &APIError{
			StatusCode: resp.StatusCode,
			Method:     method,
			Path:       path,
			Body:       strings.TrimSpace(string(raw)),
			RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After")),
		}
	}
	return nil
}

func parseRetryAfter(val string) time.Duration {
	val = strings.TrimSpace(val)
	if val == "" {
		return 0
	}
	if secs, err := strconv.ParseFloat(val, 64); err == nil && secs > 0 {
		return time.Duration(secs * float64(time.Second))
	}
	return 0
}

func (c *Client) StreamEvents(ctx context.Context) <-chan SSEEvent {
	ch := make(chan SSEEvent, 32)
	go func() {
		defer close(ch)
		for {
			if ctx.Err() != nil {
				return
			}
			if err := c.readStream(ctx, ch); err != nil {
				if ctx.Err() != nil {
					return
				}
				slog.Warn("SSE stream error, reconnecting in 2s", "err", err)
				select {
				case <-ctx.Done():
					return
				case <-time.After(2 * time.Second):
				}
			}
		}
	}()
	return ch
}

func (c *Client) readStream(ctx context.Context, ch chan<- SSEEvent) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/stream", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("X-Api-Key", c.apiKey)

	resp, err := c.sseHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("stream: HTTP %d", resp.StatusCode)
	}
	slog.Info("SSE stream connected")

	var eventName string
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			eventName = ""
			continue
		}
		if strings.HasPrefix(line, "event:") {
			eventName = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			continue
		}
		if strings.HasPrefix(line, "data:") {
			data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			ev, err := parseSSE(eventName, data)
			if err != nil {
				continue
			}
			select {
			case ch <- ev:
			default:
			}
		}
	}
	return scanner.Err()
}

func parseSSE(name, data string) (SSEEvent, error) {
	switch name {
	case "tick":
		var e TickEvent
		return SSEEvent{Tick: &e}, json.Unmarshal([]byte(data), &e)
	case "auction":
		var e AuctionEvent
		return SSEEvent{Auction: &e}, json.Unmarshal([]byte(data), &e)
	case "market":
		var e MarketEvent
		return SSEEvent{Market: &e}, json.Unmarshal([]byte(data), &e)
	case "contracts":
		var e ContractsEvent
		return SSEEvent{Contracts: &e}, json.Unmarshal([]byte(data), &e)
	case "zone-stats":
		var e ZoneStatsEvent
		return SSEEvent{ZoneStats: &e}, json.Unmarshal([]byte(data), &e)
	default:
		return SSEEvent{}, fmt.Errorf("ignored event: %s", name)
	}
}

// --- Thread-Safe Game State ---

type State struct {
	mu             sync.RWMutex
	TeamName       string
	Phase          string
	Tick           int64
	Balance        int64
	TotalRevenue   int64
	MyStores       []StoreState
	Contracts      []ContractState
	ExpiredIDs     map[int64]bool
	Leaderboard    []LeaderboardEntry
	ActiveAuctions map[int64]*AuctionEvent
	Suppliers      []Supplier
	Settings       AuctionSettings
}

type Snapshot struct {
	TeamName       string
	Phase          string
	Tick           int64
	Balance        int64
	TotalRevenue   int64
	MyStores       []StoreState
	Contracts      []ContractState
	ExpiredIDs     map[int64]bool
	Leaderboard    []LeaderboardEntry
	ActiveAuctions map[int64]*AuctionEvent
	Suppliers      []Supplier
	Settings       AuctionSettings
}

func NewState(teamName string, balance int64, suppliers []Supplier, gs *GameStateResponse) *State {
	settings := AuctionSettings{
		StartingBalance:      100000,
		RoundDurationSeconds: 10,
		PollIntervalMs:       250,
		BidCooldownMs:        500,
		MaxStoresPerTeam:     2,
		MinBid:               1,
		MaxBid:               1000000,
	}
	if balance > 0 {
		settings.StartingBalance = balance
	}
	phase := "LOBBY"
	var tick int64
	if gs != nil {
		if gs.Phase != "" {
			phase = gs.Phase
		}
		tick = gs.Tick
		if gs.AuctionSettings != nil {
			settings = *gs.AuctionSettings
		}
	}
	return &State{
		TeamName:       teamName,
		Phase:          phase,
		Tick:           tick,
		Balance:        balance,
		ExpiredIDs:     make(map[int64]bool),
		ActiveAuctions: make(map[int64]*AuctionEvent),
		Suppliers:      suppliers,
		Settings:       settings,
	}
}

func (s *State) Apply(ev SSEEvent) (auctionClosed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	switch {
	case ev.Tick != nil:
		s.Phase = ev.Tick.Phase
		s.Tick = ev.Tick.Tick
		s.Leaderboard = ev.Tick.Leaderboard
		for _, e := range ev.Tick.Leaderboard {
			if e.TeamName == s.TeamName {
				s.Balance = e.Balance
				s.TotalRevenue = e.TotalRevenue
				break
			}
		}
	case ev.Market != nil:
		s.MyStores = ev.Market.Stores
	case ev.Contracts != nil:
		s.Contracts = ev.Contracts.Contracts
		for _, id := range ev.Contracts.Expired {
			s.ExpiredIDs[id] = true
		}
	case ev.Auction != nil:
		a := ev.Auction
		if a.Status == "CLOSED" {
			delete(s.ActiveAuctions, a.RoundId)
			auctionClosed = true
		} else {
			s.ActiveAuctions[a.RoundId] = a
		}
		if s.Phase == "LOBBY" {
			s.Phase = "AUCTION"
		}
	}
	return auctionClosed
}

func (s *State) SetBalance(balance int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Balance = balance
}

func (s *State) SetSuppliers(suppliers []Supplier) {
	if len(suppliers) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Suppliers = suppliers
}

func (s *State) UpdateFromGameState(gs *GameStateResponse) {
	if gs == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if gs.Phase != "" {
		s.Phase = gs.Phase
	}
	s.Tick = gs.Tick
	if gs.AuctionSettings != nil {
		s.Settings = *gs.AuctionSettings
	}
}

func (s *State) Snapshot() Snapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()

	auctions := make(map[int64]*AuctionEvent, len(s.ActiveAuctions))
	for k, v := range s.ActiveAuctions {
		cp := *v
		auctions[k] = &cp
	}
	exp := make(map[int64]bool, len(s.ExpiredIDs))
	for k, v := range s.ExpiredIDs {
		exp[k] = v
	}
	return Snapshot{
		TeamName:       s.TeamName,
		Phase:          s.Phase,
		Tick:           s.Tick,
		Balance:        s.Balance,
		TotalRevenue:   s.TotalRevenue,
		MyStores:       append([]StoreState{}, s.MyStores...),
		Contracts:      append([]ContractState{}, s.Contracts...),
		ExpiredIDs:     exp,
		Leaderboard:    append([]LeaderboardEntry{}, s.Leaderboard...),
		ActiveAuctions: auctions,
		Suppliers:      append([]Supplier{}, s.Suppliers...),
		Settings:       s.Settings,
	}
}

// --- Brute Force Machine Strategy ---

var durationLimitRe = regexp.MustCompile(`limit of (\d+) ticks`)

type BruteConfig struct {
	BidStep       int64
	ReserveCash   int64
	ContractDur   int
	SweepInterval int64
}

type BruteForceBot struct {
	cfg            BruteConfig
	client         *Client
	state          *State
	ownedStores    map[int64]PublicStore
	storeCaps      map[int64]int
	currentPrices  map[int64]int64
	lastBidAt      time.Time
	cooldownUntil  time.Time
	roundCursor    int
	supplierCursor int
	supplierBump   map[int64]int64
	seenExpired    map[int64]bool
	contractByID   map[int64]int64 // contractId -> supplierId
	maxDuration    int

	// Exhaustive price-bet sweeper state
	priceLadder   []int64
	ladderIdx     int
	ladderStart   int64
	prevRevenue   int64
	scoreByIdx    map[int]int64
	bestPriceIdx  int
	sweeping      bool
	lastPhase     string
	lastTick      int64
	loggedFinal   bool
}

func NewBruteForceBot(cfg BruteConfig, c *Client, s *State) *BruteForceBot {
	return &BruteForceBot{
		cfg:           cfg,
		client:        c,
		state:         s,
		ownedStores:   make(map[int64]PublicStore),
		storeCaps:     make(map[int64]int),
		currentPrices: make(map[int64]int64),
		supplierBump:  make(map[int64]int64),
		seenExpired:   make(map[int64]bool),
		contractByID:  make(map[int64]int64),
		maxDuration:   cfg.ContractDur,
		scoreByIdx:    make(map[int]int64),
		sweeping:      true,
		lastTick:      -1,
	}
}

func (b *BruteForceBot) OnEvent(ctx context.Context, refreshOwnership bool) {
	if refreshOwnership {
		b.syncOwnedStores(ctx)
	}
	snap := b.state.Snapshot()

	if snap.Phase != b.lastPhase {
		prev := b.lastPhase
		b.lastPhase = snap.Phase
		b.syncOwnedStores(ctx)
		snap = b.state.Snapshot()
		slog.Info("phase transition", "from", prev, "to", snap.Phase, "tick", snap.Tick, "balance", snap.Balance)
		if snap.Phase == "PLAYING" {
			b.initPriceLadder(snap.Suppliers)
		}
	} else if (snap.Phase == "AUCTION" || snap.Phase == "PLAYING") && snap.Balance <= 0 {
		b.syncOwnedStores(ctx)
		snap = b.state.Snapshot()
	}

	switch snap.Phase {
	case "AUCTION":
		b.handleAuction(ctx, snap)
		b.ensureAuctionPrices(ctx, snap)
	case "PLAYING":
		if snap.Tick == b.lastTick {
			return
		}
		b.lastTick = snap.Tick
		if sups, err := b.client.GetSuppliers(ctx); err == nil && len(sups) > 0 {
			snap.Suppliers = sups
		}
		b.trackSupplierExpiries(snap)
		b.handlePricingSweep(ctx, snap)
		b.handleContractsRotation(ctx, snap)
	case "FINISHED":
		if !b.loggedFinal {
			b.loggedFinal = true
			b.logFinal(snap)
		}
	}
}

func (b *BruteForceBot) syncOwnedStores(ctx context.Context) {
	if me, err := b.client.GetMe(ctx); err == nil {
		b.state.SetBalance(me.Balance)
	}
	if sups, err := b.client.GetSuppliers(ctx); err == nil && len(sups) > 0 {
		b.state.SetSuppliers(sups)
	}
	gs, err := b.client.GetGameState(ctx)
	if err != nil {
		return
	}
	b.state.UpdateFromGameState(gs)
	snap := b.state.Snapshot()

	owned := make(map[int64]PublicStore)
	for _, st := range gs.Stores {
		if st.Owner == snap.TeamName {
			owned[st.Id] = st
			if _, ok := b.storeCaps[st.Id]; !ok {
				if det, err := b.client.GetStoreDetail(ctx, st.Id); err == nil {
					b.storeCaps[st.Id] = det.ShelfCapacity
				}
			}
			for _, p := range st.Pricing {
				if p.ProductCategory == "PRODUCE" && p.QualityTier == "STANDARD" && p.Price > 0 {
					b.currentPrices[st.Id] = p.Price
				}
			}
		}
	}
	b.ownedStores = owned
}

func (b *BruteForceBot) avgWholesale(suppliers []Supplier) float64 {
	if len(suppliers) == 0 {
		return 20
	}
	var sum int64
	for _, s := range suppliers {
		sum += s.PricePerUnit
	}
	return float64(sum) / float64(len(suppliers))
}

func (b *BruteForceBot) initPriceLadder(suppliers []Supplier) {
	if len(b.priceLadder) > 0 {
		return
	}
	avg := b.avgWholesale(suppliers)
	mults := []float64{1.05, 1.25, 1.45, 1.65, 1.85, 2.10}
	seen := make(map[int64]bool)
	for _, m := range mults {
		p := int64(math.Round(avg * m))
		if p < 1 {
			p = 1
		}
		if !seen[p] {
			seen[p] = true
			b.priceLadder = append(b.priceLadder, p)
		}
	}
}

func (b *BruteForceBot) ensureAuctionPrices(ctx context.Context, snap Snapshot) {
	if len(b.ownedStores) == 0 {
		return
	}
	b.initPriceLadder(snap.Suppliers)
	initial := int64(math.Round(b.avgWholesale(snap.Suppliers) * 1.25))
	if len(b.priceLadder) > 0 {
		initial = b.priceLadder[0]
	}
	for storeID, st := range b.ownedStores {
		if b.currentPrices[storeID] > 0 {
			continue
		}
		if err := b.client.SetPricing(ctx, storeID, "PRODUCE", "STANDARD", initial); err == nil {
			b.currentPrices[storeID] = initial
			slog.Info("brute-force: set initial store bet price", "store", st.Name, "price", initial)
		}
	}
}

func (b *BruteForceBot) handleAuction(ctx context.Context, snap Snapshot) {
	if len(snap.ActiveAuctions) == 0 {
		return
	}
	now := time.Now()
	if now.Before(b.cooldownUntil) {
		return
	}
	cooldown := time.Duration(snap.Settings.BidCooldownMs) * time.Millisecond
	if cooldown <= 0 {
		cooldown = 500 * time.Millisecond
	}
	if now.Sub(b.lastBidAt) < cooldown+25*time.Millisecond {
		return
	}

	leadingCount := 0
	var open []*AuctionEvent
	for _, a := range snap.ActiveAuctions {
		if a.Status != "OPEN" {
			continue
		}
		if a.CurrentLeader == snap.TeamName {
			leadingCount++
		} else {
			open = append(open, a)
		}
	}
	if len(b.ownedStores)+leadingCount >= snap.Settings.MaxStoresPerTeam || len(open) == 0 {
		return
	}

	// Deterministic order so round-robin tries every open round fairly.
	sort.Slice(open, func(i, j int) bool { return open[i].RoundId < open[j].RoundId })

	maxAffordable := snap.Balance - b.cfg.ReserveCash
	if maxAffordable <= 0 {
		return
	}

	// Try bets across open rounds starting from roundCursor until one succeeds or none qualify.
	for offset := 0; offset < len(open); offset++ {
		idx := (b.roundCursor + offset) % len(open)
		a := open[idx]
		bid := a.CurrentHighBid + b.cfg.BidStep
		if bid < snap.Settings.MinBid {
			bid = snap.Settings.MinBid
		}
		if bid > snap.Settings.MaxBid || bid > maxAffordable {
			// Fallback to minimum +1 increment if BidStep exceeded budget.
			bid = a.CurrentHighBid + 1
			if bid < snap.Settings.MinBid || bid > snap.Settings.MaxBid || bid > maxAffordable {
				continue
			}
		}

		b.roundCursor = (idx + 1) % len(open)
		b.lastBidAt = time.Now()
		slog.Info("brute-force: trying auction bet", "store", a.StoreName, "roundId", a.RoundId, "bid", bid, "prevHigh", a.CurrentHighBid)
		err := b.client.PlaceBid(ctx, a.RoundId, bid)
		if err != nil {
			var apiErr *APIError
			if errors.As(err, &apiErr) {
				if apiErr.StatusCode == http.StatusTooManyRequests {
					wait := apiErr.RetryAfter
					if wait <= 0 {
						wait = cooldown
					}
					b.cooldownUntil = time.Now().Add(wait)
				}
				if strings.Contains(apiErr.Body, "GAME_RESET") {
					b.syncOwnedStores(ctx)
				}
			}
			slog.Debug("brute-force: bet rejected", "store", a.StoreName, "err", err)
			return
		}
		return
	}
}

func (b *BruteForceBot) trackSupplierExpiries(snap Snapshot) {
	for _, c := range snap.Contracts {
		b.contractByID[c.ContractId] = c.SupplierId
	}
	for id := range snap.ExpiredIDs {
		if !b.seenExpired[id] {
			b.seenExpired[id] = true
			if supID, ok := b.contractByID[id]; ok {
				if b.supplierBump[supID] < 6 {
					b.supplierBump[supID]++
					slog.Debug("brute-force: contract expired, bumping supplier offer", "supplierId", supID, "bump", b.supplierBump[supID])
				}
			}
		}
	}
}

func (b *BruteForceBot) handlePricingSweep(ctx context.Context, snap Snapshot) {
	if len(snap.MyStores) == 0 {
		return
	}
	b.initPriceLadder(snap.Suppliers)
	if len(b.priceLadder) == 0 {
		return
	}

	revDelta := snap.TotalRevenue - b.prevRevenue
	b.prevRevenue = snap.TotalRevenue

	// Record revenue earned under the current ladder step.
	if b.sweeping && b.ladderIdx < len(b.priceLadder) {
		b.scoreByIdx[b.ladderIdx] += revDelta
	}

	// Periodic re-sweep to adapt if competitor behavior changes.
	if !b.sweeping && b.cfg.SweepInterval > 0 && snap.Tick-b.ladderStart >= b.cfg.SweepInterval {
		b.sweeping = true
		b.ladderIdx = 0
		b.ladderStart = snap.Tick
		b.scoreByIdx = make(map[int]int64)
		slog.Info("brute-force: starting new price-bet sweep", "tick", snap.Tick)
	}

	var targetPrice int64
	if b.sweeping {
		// Spend 2 ticks per candidate price to get a clean revenue signal.
		ticksOnStep := snap.Tick - b.ladderStart
		desiredIdx := int(ticksOnStep / 2)
		if desiredIdx >= len(b.priceLadder) {
			// Pick the winning price bet from the sweep!
			bestIdx := 0
			bestScore := int64(-1)
			for i := 0; i < len(b.priceLadder); i++ {
				if b.scoreByIdx[i] > bestScore {
					bestScore = b.scoreByIdx[i]
					bestIdx = i
				}
			}
			b.bestPriceIdx = bestIdx
			b.sweeping = false
			b.ladderStart = snap.Tick
			targetPrice = b.priceLadder[bestIdx]
			slog.Info("brute-force: locked winning price bet", "price", targetPrice, "sweepRevenue", bestScore)
		} else {
			b.ladderIdx = desiredIdx
			targetPrice = b.priceLadder[desiredIdx]
		}
	} else {
		targetPrice = b.priceLadder[b.bestPriceIdx]
	}

	for _, st := range snap.MyStores {
		b.storeCaps[st.StoreId] = st.ShelfCapacity
		if b.currentPrices[st.StoreId] != targetPrice {
			if err := b.client.SetPricing(ctx, st.StoreId, "PRODUCE", "STANDARD", targetPrice); err == nil {
				b.currentPrices[st.StoreId] = targetPrice
				slog.Info("brute-force: testing price bet", "store", st.StoreName, "price", targetPrice, "sweeping", b.sweeping)
			}
		}
	}
}

func (b *BruteForceBot) handleContractsRotation(ctx context.Context, snap Snapshot) {
	if (len(snap.MyStores) == 0 && len(b.ownedStores) == 0) || len(snap.Suppliers) == 0 {
		return
	}

	stores := snap.MyStores
	if len(stores) == 0 {
		for id, ps := range b.ownedStores {
			capVal := b.storeCaps[id]
			if capVal <= 0 {
				capVal = 300
			}
			stores = append(stores, StoreState{StoreId: id, StoreName: ps.Name, ShelfCapacity: capVal})
		}
	}

	incomingByStore := make(map[int64]int)
	liveContracts := 0
	for _, c := range snap.Contracts {
		if c.Status == "ACTIVE" || c.Status == "QUEUED" {
			liveContracts++
			incomingByStore[c.StoreId] += c.QuantityPerTick
		}
	}
	if liveContracts >= 200 {
		return
	}

	sups := append([]Supplier{}, snap.Suppliers...)
	sort.Slice(sups, func(i, j int) bool { return sups[i].Id < sups[j].Id })

	cashLeft := snap.Balance
	dur := b.maxDuration
	if dur < 2 {
		dur = 2
	}

	for _, st := range stores {
		if st.ShelfCapacity <= 0 {
			continue
		}
		targetFlow := int(float64(st.ShelfCapacity) * 0.75)
		needed := targetFlow - incomingByStore[st.StoreId]
		if needed < 15 {
			continue
		}

		// Rotate through every supplier in order, placing uniform bets across them.
		batchSize := needed / 2
		if batchSize < 25 {
			batchSize = needed
		}

		for tried := 0; tried < len(sups) && needed > 0 && cashLeft > 0; tried++ {
			sup := sups[b.supplierCursor%len(sups)]
			b.supplierCursor++

			qty := batchSize
			if qty > needed {
				qty = needed
			}
			if qty > sup.CapacityPerTick {
				qty = sup.CapacityPerTick
			}
			if qty <= 0 {
				continue
			}

			offer := sup.PricePerUnit + b.supplierBump[sup.Id]
			useDur := dur
			cost := offer * int64(qty) * int64(useDur)
			if cost > cashLeft {
				affordableQty := int(cashLeft / (offer * int64(useDur)))
				if affordableQty < 5 && useDur > 2 {
					useDur = 2
					affordableQty = int(cashLeft / (offer * int64(useDur)))
				}
				if affordableQty < 1 {
					continue
				}
				qty = affordableQty
				cost = offer * int64(qty) * int64(useDur)
			}

			err := b.client.SubmitContract(ctx, sup.Id, st.StoreId, qty, offer, useDur)
			if err != nil {
				var apiErr *APIError
				if errors.As(err, &apiErr) {
					if m := durationLimitRe.FindStringSubmatch(apiErr.Body); len(m) == 2 {
						if lim, convErr := strconv.Atoi(m[1]); convErr == nil && lim > 0 {
							b.maxDuration = lim
							dur = lim
							if lim >= 2 && lim < useDur {
								if retryErr := b.client.SubmitContract(ctx, sup.Id, st.StoreId, qty, offer, lim); retryErr == nil {
									cashLeft -= offer * int64(qty) * int64(lim)
									incomingByStore[st.StoreId] += qty
									needed -= qty
									slog.Info("brute-force: placed contract bet", "store", st.StoreName, "supplier", sup.Name, "qty", qty, "offer", offer, "dur", lim)
								}
							}
							continue
						}
					}
				}
				slog.Warn("brute-force: contract bet rejected", "supplier", sup.Name, "err", err)
				continue
			}

			cashLeft -= cost
			incomingByStore[st.StoreId] += qty
			needed -= qty
			slog.Info("brute-force: placed contract bet", "store", st.StoreName, "supplier", sup.Name, "qty", qty, "offer", offer, "dur", useDur)
		}
	}
}

func (b *BruteForceBot) logFinal(snap Snapshot) {
	for i, e := range snap.Leaderboard {
		if e.TeamName == snap.TeamName {
			slog.Info("brute-force finished", "rank", i+1, "score", e.Score, "balance", e.Balance, "revenue", e.TotalRevenue)
			return
		}
	}
	slog.Info("brute-force finished", "balance", snap.Balance)
}

func main() {
	serverURL := flag.String("server", "http://localhost:8080", "Game server base URL")
	apiKey := flag.String("api-key", os.Getenv("API_KEY"), "Team API key (or API_KEY env var)")
	displayName := flag.String("display-name", "", "Optional lobby display name")
	bidStep := flag.Int64("bid-step", 25, "Increment over current high bid per attempt")
	reserveCash := flag.Int64("reserve-cash", 8000, "Minimum cash kept out of auction bids")
	contractDur := flag.Int("contract-dur", 4, "Preferred contract duration in ticks (auto-clamped to server cap)")
	sweepInterval := flag.Int64("sweep-interval", 16, "Ticks between full price-bet re-sweeps")
	logLevel := flag.String("log-level", "info", "Log level: debug, info, error")
	flag.Parse()

	if *apiKey == "" {
		slog.Error("--api-key is required")
		os.Exit(1)
	}

	level := slog.LevelInfo
	switch strings.ToLower(*logLevel) {
	case "debug":
		level = slog.LevelDebug
	case "error":
		level = slog.LevelError
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	c := NewClient(*serverURL, *apiKey)
	suppliers, err := c.GetSuppliers(ctx)
	if err != nil {
		slog.Error("failed to fetch suppliers", "err", err)
		os.Exit(1)
	}
	me, err := c.GetMe(ctx)
	if err != nil {
		slog.Error("failed to identify team", "err", err)
		os.Exit(1)
	}
	gs, err := c.GetGameState(ctx)
	if err != nil {
		slog.Warn("failed to fetch initial game state", "err", err)
	} else if gs.Phase == "FINISHED" {
		slog.Info("game already finished, exiting")
		return
	}

	if *displayName != "" && (gs == nil || gs.Phase == "LOBBY") {
		if err := c.SetDisplayName(ctx, *displayName); err != nil {
			slog.Warn("could not set display name", "err", err)
		}
	}

	slog.Info("Brute Force Machine ready", "team", me.TeamName, "balance", me.Balance, "suppliers", len(suppliers))

	state := NewState(me.TeamName, me.Balance, suppliers, gs)
	bot := NewBruteForceBot(BruteConfig{
		BidStep:       *bidStep,
		ReserveCash:   *reserveCash,
		ContractDur:   *contractDur,
		SweepInterval: *sweepInterval,
	}, c, state)
	bot.syncOwnedStores(ctx)

	events := c.StreamEvents(ctx)
	wakeCh := make(chan bool, 1)
	finished := make(chan struct{})
	var finishOnce sync.Once
	markFinished := func() { finishOnce.Do(func() { close(finished) }) }

	go func() {
		for ev := range events {
			closed := state.Apply(ev)
			if ev.Tick != nil || ev.Auction != nil || ev.Market != nil {
				select {
				case wakeCh <- closed:
				default:
					if closed {
						select {
						case <-wakeCh:
						default:
						}
						select {
						case wakeCh <- true:
						default:
						}
					}
				}
			}
			if ev.Tick != nil && ev.Tick.Phase == "FINISHED" {
				markFinished()
			}
		}
	}()

	// Persistent auction retry ticker so Brute Force Machine always keeps trying its bets.
	go func() {
		ticker := time.NewTicker(550 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-finished:
				return
			case <-ticker.C:
				if state.Snapshot().Phase == "AUCTION" {
					select {
					case wakeCh <- false:
					default:
					}
				}
			}
		}
	}()

	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-finished:
				return
			case <-ticker.C:
				if st, err := c.GetGameState(ctx); err == nil && st.Phase == "FINISHED" {
					markFinished()
					return
				}
			}
		}
	}()

	go func() {
		for refresh := range wakeCh {
			bot.OnEvent(ctx, refresh)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	select {
	case <-finished:
		bot.OnEvent(ctx, false)
	case <-sigCh:
		slog.Info("shutting down")
	}
	cancel()
}
