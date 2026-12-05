// Greedy Muncher — standalone training robot for The Spice Rush.
//
// Persona: Uses a greedy approach each time.
//   - Auction: Computes immediate value-per-coin (population * shelf / nextBid)
//     and greedily bids the minimum +1 increment on the best open store.
//   - Contracts: Greedy fractional-knapsack fill — sorts suppliers strictly by
//     lowest pricePerUnit with free capacity and munches as much cheap supply
//     as fits on the shelf right now using short durations.
//   - Pricing: Every tick, runs an exact myopic argmax over integer prices
//     to maximize single-tick profit (p - cost) * min(stock, willingDemand(p)),
//     taking the highest immediate gain without sacrificing today for tomorrow.
//
// Run standalone (no other files needed):
//   go run greedy_muncher.go --server http://localhost:8080 --api-key <YOUR_KEY>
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
	MyStores       []StoreState
	Contracts      []ContractState
	Leaderboard    []LeaderboardEntry
	ActiveAuctions map[int64]*AuctionEvent
	Suppliers      []Supplier
	Zones          []ZoneStat
	ZonePopByName  map[string]int
	Settings       AuctionSettings
}

type Snapshot struct {
	TeamName       string
	Phase          string
	Tick           int64
	Balance        int64
	MyStores       []StoreState
	Contracts      []ContractState
	Leaderboard    []LeaderboardEntry
	ActiveAuctions map[int64]*AuctionEvent
	Suppliers      []Supplier
	Zones          []ZoneStat
	ZonePopByName  map[string]int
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
	zonePop := make(map[string]int)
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
		for _, z := range gs.Zones {
			zonePop[z.Name] = z.Population
		}
	}
	return &State{
		TeamName:       teamName,
		Phase:          phase,
		Tick:           tick,
		Balance:        balance,
		ActiveAuctions: make(map[int64]*AuctionEvent),
		Suppliers:      suppliers,
		ZonePopByName:  zonePop,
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
				break
			}
		}
	case ev.Market != nil:
		s.MyStores = ev.Market.Stores
	case ev.Contracts != nil:
		s.Contracts = ev.Contracts.Contracts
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
	case ev.ZoneStats != nil:
		s.Zones = ev.ZoneStats.Zones
		for _, z := range ev.ZoneStats.Zones {
			s.ZonePopByName[z.ZoneName] = z.Population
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
	for _, z := range gs.Zones {
		s.ZonePopByName[z.Name] = z.Population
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
	zp := make(map[string]int, len(s.ZonePopByName))
	for k, v := range s.ZonePopByName {
		zp[k] = v
	}
	return Snapshot{
		TeamName:       s.TeamName,
		Phase:          s.Phase,
		Tick:           s.Tick,
		Balance:        s.Balance,
		MyStores:       append([]StoreState{}, s.MyStores...),
		Contracts:      append([]ContractState{}, s.Contracts...),
		Leaderboard:    append([]LeaderboardEntry{}, s.Leaderboard...),
		ActiveAuctions: auctions,
		Suppliers:      append([]Supplier{}, s.Suppliers...),
		Zones:          append([]ZoneStat{}, s.Zones...),
		ZonePopByName:  zp,
		Settings:       s.Settings,
	}
}

// --- Greedy Muncher Strategy ---

var durationLimitRe = regexp.MustCompile(`limit of (\d+) ticks`)

type GreedyConfig struct {
	MaxBidFrac  float64
	ContractDur int
}

type GreedyMuncherBot struct {
	cfg            GreedyConfig
	client         *Client
	state          *State
	ownedStores    map[int64]PublicStore
	storeCaps      map[int64]int
	currentPrices  map[int64]int64
	lastBidAt      time.Time
	cooldownUntil  time.Time
	maxDuration    int
	lastPhase      string
	lastTick       int64
	loggedFinished bool
}

func NewGreedyMuncherBot(cfg GreedyConfig, c *Client, s *State) *GreedyMuncherBot {
	return &GreedyMuncherBot{
		cfg:           cfg,
		client:        c,
		state:         s,
		ownedStores:   make(map[int64]PublicStore),
		storeCaps:     make(map[int64]int),
		currentPrices: make(map[int64]int64),
		maxDuration:   cfg.ContractDur,
		lastTick:      -1,
	}
}

func (b *GreedyMuncherBot) OnEvent(ctx context.Context, refreshOwnership bool) {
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
		b.handleGreedyContracts(ctx, snap)
		b.handleGreedyPricing(ctx, snap)
	case "FINISHED":
		if !b.loggedFinished {
			b.loggedFinished = true
			b.logFinal(snap)
		}
	}
}

func (b *GreedyMuncherBot) syncOwnedStores(ctx context.Context) {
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

func (b *GreedyMuncherBot) wholesaleStats(suppliers []Supplier) (minCost int64, avgCost float64) {
	if len(suppliers) == 0 {
		return 18, 20
	}
	minCost = math.MaxInt64
	var sum int64
	for _, s := range suppliers {
		if s.PricePerUnit < minCost {
			minCost = s.PricePerUnit
		}
		sum += s.PricePerUnit
	}
	return minCost, float64(sum) / float64(len(suppliers))
}

func (b *GreedyMuncherBot) ensureAuctionPrices(ctx context.Context, snap Snapshot) {
	if len(b.ownedStores) == 0 {
		return
	}
	minCost, avgCost := b.wholesaleStats(snap.Suppliers)
	// Myopic single-tick profit optimum with full shelf: (avgCost*3 + minCost) / 2.
	initialPrice := int64(math.Round((avgCost*3.0 + float64(minCost)) / 2.0))
	if initialPrice < minCost+1 {
		initialPrice = minCost + 1
	}
	for storeID, st := range b.ownedStores {
		if b.currentPrices[storeID] > 0 {
			continue
		}
		if err := b.client.SetPricing(ctx, storeID, "PRODUCE", "STANDARD", initialPrice); err == nil {
			b.currentPrices[storeID] = initialPrice
			slog.Info("greedy-muncher: set initial myopic-peak price", "store", st.Name, "price", initialPrice)
		}
	}
}

func (b *GreedyMuncherBot) handleAuction(ctx context.Context, snap Snapshot) {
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
	if now.Sub(b.lastBidAt) < cooldown {
		return
	}

	leadingCount := 0
	for _, a := range snap.ActiveAuctions {
		if a.CurrentLeader == snap.TeamName {
			leadingCount++
		}
	}
	slotsNeeded := snap.Settings.MaxStoresPerTeam - len(b.ownedStores) - leadingCount
	if slotsNeeded <= 0 {
		return
	}

	// Greedy budget per needed slot.
	budgetCap := int64(float64(snap.Balance) * b.cfg.MaxBidFrac / float64(slotsNeeded))
	if budgetCap > snap.Settings.MaxBid {
		budgetCap = snap.Settings.MaxBid
	}

	// Pick the open round with maximum immediate value-per-coin ratio.
	var best *AuctionEvent
	bestRatio := -1.0
	for _, a := range snap.ActiveAuctions {
		if a.Status != "OPEN" || a.CurrentLeader == snap.TeamName {
			continue
		}
		nextBid := a.CurrentHighBid + 1
		if nextBid < snap.Settings.MinBid {
			nextBid = snap.Settings.MinBid
		}
		if nextBid > budgetCap || nextBid > snap.Balance {
			continue
		}
		pop := 0
		for _, zn := range a.ZoneNames {
			pop += snap.ZonePopByName[zn]
		}
		if pop == 0 {
			pop = 300
		}
		shelf := a.ShelfCapacity
		if shelf <= 0 {
			shelf = 300
		}
		ratio := float64(pop*shelf) / float64(nextBid)
		if ratio > bestRatio {
			bestRatio = ratio
			best = a
		}
	}
	if best == nil {
		return
	}

	bid := best.CurrentHighBid + 1
	if bid < snap.Settings.MinBid {
		bid = snap.Settings.MinBid
	}

	b.lastBidAt = time.Now()
	slog.Info("greedy-muncher: greedy +1 bid", "store", best.StoreName, "bid", bid, "valueRatio", fmt.Sprintf("%.1f", bestRatio))
	if err := b.client.PlaceBid(ctx, best.RoundId, bid); err != nil {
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
		slog.Debug("greedy-muncher: bid rejected", "store", best.StoreName, "err", err)
	}
}

// handleGreedyContracts performs a pure greedy knapsack pass:
// always munches the cheapest available supplier capacity first up to free shelf space.
func (b *GreedyMuncherBot) handleGreedyContracts(ctx context.Context, snap Snapshot) {
	if len(snap.MyStores) == 0 && len(b.ownedStores) == 0 {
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

	// Greedy sort: strictly cheapest PricePerUnit first, then largest free capacity.
	sups := append([]Supplier{}, snap.Suppliers...)
	sort.Slice(sups, func(i, j int) bool {
		if sups[i].PricePerUnit != sups[j].PricePerUnit {
			return sups[i].PricePerUnit < sups[j].PricePerUnit
		}
		return (sups[i].CapacityPerTick - sups[i].UsedCapacity) > (sups[j].CapacityPerTick - sups[j].UsedCapacity)
	})

	// Track free capacity locally as we greedily allocate across stores this tick.
	freeCap := make(map[int64]int, len(sups))
	for _, s := range sups {
		rem := s.CapacityPerTick - s.UsedCapacity
		if rem < 0 {
			rem = 0
		}
		freeCap[s.Id] = rem
	}

	cashLeft := snap.Balance
	dur := b.maxDuration
	if dur < 2 {
		dur = 2
	}

	for _, st := range stores {
		if st.ShelfCapacity <= 0 {
			continue
		}
		// Greedy fill: fill up to remaining free shelf space + small turnover buffer.
		freeShelf := st.ShelfCapacity - st.UsedShelfSpace
		if freeShelf < 20 {
			continue
		}
		needed := freeShelf - incomingByStore[st.StoreId]
		if needed < 10 {
			continue
		}

		for _, sup := range sups {
			if needed <= 0 || cashLeft <= 0 {
				break
			}
			avail := freeCap[sup.Id]
			if avail <= 0 {
				continue // Skip full suppliers greedily without paying queue premiums.
			}
			qty := needed
			if qty > avail {
				qty = avail
			}
			if qty <= 0 {
				continue
			}

			offer := sup.PricePerUnit // Pure greedy: pay minimum legal cost only!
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
									freeCap[sup.Id] -= qty
									incomingByStore[st.StoreId] += qty
									needed -= qty
									slog.Info("greedy-muncher: munched cheapest supply", "store", st.StoreName, "supplier", sup.Name, "cost", offer, "qty", qty, "dur", lim)
								}
							}
							continue
						}
					}
				}
				slog.Warn("greedy-muncher: contract failed", "supplier", sup.Name, "err", err)
				continue
			}

			cashLeft -= cost
			freeCap[sup.Id] -= qty
			incomingByStore[st.StoreId] += qty
			needed -= qty
			slog.Info("greedy-muncher: munched cheapest supply", "store", st.StoreName, "supplier", sup.Name, "cost", offer, "qty", qty, "dur", useDur)
		}
	}
}

// handleGreedyPricing computes the exact myopic single-tick profit optimum
// given current shelf stock and estimated zone demand, ignoring long-term rating.
func (b *GreedyMuncherBot) handleGreedyPricing(ctx context.Context, snap Snapshot) {
	if len(snap.MyStores) == 0 {
		return
	}
	minCost, avgCost := b.wholesaleStats(snap.Suppliers)
	reservation := avgCost * 3.0 // default demandElasticityK = 3
	maxCandidate := int64(math.Floor(reservation)) - 1
	if maxCandidate <= minCost {
		maxCandidate = minCost + 10
	}

	// Estimate expected customers per store from ZoneStats.
	estCustomers := make(map[int64]float64)
	for _, z := range snap.Zones {
		var sumRating float64
		for _, zs := range z.Stores {
			if zs.OwnerTeam != "" {
				sumRating += zs.Rating
			}
		}
		if sumRating <= 0 {
			continue
		}
		for _, zs := range z.Stores {
			if zs.OwnerTeam == snap.TeamName {
				estCustomers[zs.StoreId] += float64(z.Population) * (zs.Rating / sumRating)
			}
		}
	}

	// Expected incoming units next tick from active contracts.
	activeIn := make(map[int64]int)
	for _, c := range snap.Contracts {
		if c.Status == "ACTIVE" {
			activeIn[c.StoreId] += c.QuantityPerTick
		}
	}

	for _, st := range snap.MyStores {
		b.storeCaps[st.StoreId] = st.ShelfCapacity
		cust := estCustomers[st.StoreId]
		if cust <= 0 {
			cust = 100
		}
		maxDemand := cust * 1.5 // default demandPerCustomer = 1.5
		availStock := st.UsedShelfSpace + activeIn[st.StoreId]
		if availStock > st.ShelfCapacity && st.ShelfCapacity > 0 {
			availStock = st.ShelfCapacity
		}

		// Pure greedy search over integer prices p in [minCost+1 .. maxCandidate]:
		// maximize single-tick profit = (p - minCost) * min(availStock, willingDemand(p)).
		bestPrice := b.currentPrices[st.StoreId]
		if bestPrice == 0 {
			bestPrice = int64(math.Round(avgCost * 1.5))
		}
		bestObj := -1.0

		if availStock <= 0 {
			// Shelf empty right now: greedily set peak revenue price for incoming stock.
			bestPrice = int64(math.Round((reservation + float64(minCost)) / 2.0))
		} else {
			for p := minCost + 1; p <= maxCandidate; p++ {
				willing := math.Round(maxDemand * math.Max(0, 1.0-float64(p)/reservation))
				sold := math.Min(willing, float64(availStock))
				profit := float64(p-minCost) * sold
				if profit > bestObj {
					bestObj = profit
					bestPrice = p
				}
			}
		}

		if bestPrice < 1 {
			bestPrice = 1
		}
		if bestPrice != b.currentPrices[st.StoreId] {
			if err := b.client.SetPricing(ctx, st.StoreId, "PRODUCE", "STANDARD", bestPrice); err == nil {
				b.currentPrices[st.StoreId] = bestPrice
				slog.Info("greedy-muncher: myopic argmax price", "store", st.StoreName, "price", bestPrice, "availStock", availStock, "estCustomers", int(cust))
			} else {
				slog.Warn("greedy-muncher: pricing failed", "store", st.StoreName, "err", err)
			}
		}
	}
}

func (b *GreedyMuncherBot) logFinal(snap Snapshot) {
	for i, e := range snap.Leaderboard {
		if e.TeamName == snap.TeamName {
			slog.Info("greedy-muncher finished", "rank", i+1, "score", e.Score, "balance", e.Balance, "revenue", e.TotalRevenue)
			return
		}
	}
	slog.Info("greedy-muncher finished", "balance", snap.Balance)
}

func main() {
	serverURL := flag.String("server", "http://localhost:8080", "Game server base URL")
	apiKey := flag.String("api-key", os.Getenv("API_KEY"), "Team API key (or API_KEY env var)")
	displayName := flag.String("display-name", "", "Optional lobby display name")
	maxBidFrac := flag.Float64("max-bid-frac", 0.55, "Max fraction of balance to spend across remaining store slots")
	contractDur := flag.Int("contract-dur", 3, "Short greedy contract duration in ticks (auto-clamped to server cap)")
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

	slog.Info("Greedy Muncher ready", "team", me.TeamName, "balance", me.Balance, "suppliers", len(suppliers))

	state := NewState(me.TeamName, me.Balance, suppliers, gs)
	bot := NewGreedyMuncherBot(GreedyConfig{
		MaxBidFrac:  *maxBidFrac,
		ContractDur: *contractDur,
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

	go func() {
		ticker := time.NewTicker(300 * time.Millisecond)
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
