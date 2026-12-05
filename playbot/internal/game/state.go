// Package game holds the bot's current understanding of the game world.
// It is shared between the SSE/refresh goroutines and the strategy goroutine,
// so all access is protected by a sync.RWMutex.
package game

import (
	"maps"
	"slices"
	"sync"

	"github.com/hackathon/playbot/internal/client"
)

// WorldStore combines store info discovered from /game/state, /stores/{id},
// auction events, and zone-stats.
type WorldStore struct {
	Id            int64
	Name          string
	Rating        float64
	ShelfCapacity int
	Owner         string
	ZoneNames     []string
	Pricing       []client.StorePrice
	Financials    *client.StoreFinancials
}

// State holds everything the bot knows about the current game.
type State struct {
	mu sync.RWMutex

	Phase    string
	Tick     int64
	MapId    *int64
	TeamName string
	Balance  int64

	TotalRevenue    int64
	LastTickRevenue int64

	AuctionSettings    *client.AuctionSettings
	TeamDisplayNames   map[string]string
	PublicStoreVisible bool
	ExposeQueuedDemand bool
	StoreRevVisible    bool
	SupplierAssoc      bool

	Suppliers   []client.Supplier
	WorldStores map[int64]WorldStore
	StoresByName map[string]int64
	Zones       map[int64]client.ZoneStat
	ZonesByName map[string]int64

	MyStores       []client.StoreState
	PrevMyStores   map[int64]client.StoreState
	Contracts      []client.ContractState
	ExpiredIDs     map[int64]bool
	CancelledIDs   map[int64]bool
	Leaderboard    []client.LeaderboardEntry
	ActiveAuctions        map[int64]*client.AuctionEvent
	ClosedAuctions        map[int64]*client.AuctionEvent
	deductedAuctionRounds map[int64]bool

	// WonStores tracks how many stores we own (or won in closed auctions before
	// MarketEvent/GameState catches up).
	WonStores int
}

// New creates a State pre-populated with the static supplier list and team name.
func New(teamName string, balance int64, suppliers []client.Supplier) *State {
	return &State{
		TeamName:         teamName,
		Balance:          balance,
		TeamDisplayNames: make(map[string]string),
		Suppliers:        append([]client.Supplier{}, suppliers...),
		WorldStores:    make(map[int64]WorldStore),
		StoresByName:   make(map[string]int64),
		Zones:          make(map[int64]client.ZoneStat),
		ZonesByName:    make(map[string]int64),
		PrevMyStores:   make(map[int64]client.StoreState),
		ExpiredIDs:     make(map[int64]bool),
		CancelledIDs:   make(map[int64]bool),
		ActiveAuctions:        make(map[int64]*client.AuctionEvent),
		ClosedAuctions:        make(map[int64]*client.AuctionEvent),
		deductedAuctionRounds: make(map[int64]bool),
	}
}

// ApplyGameState merges a full GET /game/state response into State.
func (s *State) ApplyGameState(gs *client.GameStateInfo) {
	if gs == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	s.Phase = gs.Phase
	s.Tick = gs.Tick
	s.MapId = gs.MapId
	s.AuctionSettings = gs.AuctionSettings
	if len(gs.TeamDisplayNames) > 0 {
		s.TeamDisplayNames = maps.Clone(gs.TeamDisplayNames)
	}
	s.StoreRevVisible = gs.StoreRevenueVisible || gs.StoreRevenueSummaryVisible
	s.SupplierAssoc = gs.SupplierAssociationsVisible

	for _, st := range gs.Stores {
		existing := s.WorldStores[st.Id]
		existing.Id = st.Id
		existing.Name = st.Name
		existing.Rating = st.Rating
		existing.Owner = st.Owner
		if st.Pricing != nil && st.Owner != s.TeamName {
			s.PublicStoreVisible = true
		}
		existing.Pricing = append([]client.StorePrice{}, st.Pricing...)
		existing.Financials = st.Financials
		s.WorldStores[st.Id] = existing
		s.StoresByName[st.Name] = st.Id
	}

	for _, z := range gs.Zones {
		existing := s.Zones[z.Id]
		existing.ZoneId = z.Id
		existing.ZoneName = z.Name
		existing.Population = z.Population
		if len(z.StoreIds) > 0 {
			stores := make([]client.StoreStat, 0, len(z.StoreIds))
			for _, sid := range z.StoreIds {
				ws := s.WorldStores[sid]
				if !slices.Contains(ws.ZoneNames, z.Name) {
					ws.ZoneNames = append(ws.ZoneNames, z.Name)
					s.WorldStores[sid] = ws
				}
				stores = append(stores, client.StoreStat{
					StoreId:   sid,
					StoreName: ws.Name,
					Rating:    ws.Rating,
					OwnerTeam: ws.Owner,
				})
			}
			existing.Stores = stores
		}
		s.Zones[z.Id] = existing
		s.ZonesByName[z.Name] = z.Id
	}

	s.recomputeWonStoresLocked()
}

// ApplyStoreDetail merges GET /stores/{id} into WorldStores.
func (s *State) ApplyStoreDetail(d *client.StoreDetail) {
	if d == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	ws := s.WorldStores[d.Id]
	ws.Id = d.Id
	ws.Name = d.Name
	ws.Rating = d.Rating
	ws.ShelfCapacity = d.ShelfCapacity
	ws.Owner = d.Owner
	if len(d.Pricing) > 0 {
		ws.Pricing = append([]client.StorePrice{}, d.Pricing...)
	}
	if d.Financials != nil {
		ws.Financials = d.Financials
	}
	s.WorldStores[d.Id] = ws
	s.StoresByName[d.Name] = d.Id
	s.recomputeWonStoresLocked()
}

// ApplySuppliers replaces the live supplier list (preserving fresh UsedCapacity / QueuedQuantity).
func (s *State) ApplySuppliers(suppliers []client.Supplier) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Suppliers = append([]client.Supplier{}, suppliers...)
	for _, sup := range suppliers {
		if sup.QueuedQuantity != nil {
			s.ExposeQueuedDemand = true
			break
		}
	}
}

// ApplyTeamInfo updates Balance from GET /teams/me.
func (s *State) ApplyTeamInfo(me *client.TeamInfo) {
	if me == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.TeamName = me.TeamName
	s.Balance = me.Balance
}

// AdjustBalance applies an immediate local balance delta (e.g. after submitting
// or cancelling a contract) so subsequent decisions don't act on a stale balance
// before the next TickEvent arrives.
func (s *State) AdjustBalance(delta int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Balance += delta
	if s.Balance < 0 {
		s.Balance = 0
	}
}

// ResetForNewGame clears per-game transient tracking after a GAME_RESET.
func (s *State) ResetForNewGame() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Tick = 0
	s.TotalRevenue = 0
	s.LastTickRevenue = 0
	s.MyStores = nil
	s.PrevMyStores = make(map[int64]client.StoreState)
	s.Contracts = nil
	s.ExpiredIDs = make(map[int64]bool)
	s.CancelledIDs = make(map[int64]bool)
	s.ActiveAuctions = make(map[int64]*client.AuctionEvent)
	s.ClosedAuctions = make(map[int64]*client.AuctionEvent)
	s.deductedAuctionRounds = make(map[int64]bool)
	s.WorldStores = make(map[int64]WorldStore)
	s.StoresByName = make(map[string]int64)
	s.Zones = make(map[int64]client.ZoneStat)
	s.ZonesByName = make(map[string]int64)
	s.WonStores = 0
}

// Apply updates the state based on a received SSE event.
func (s *State) Apply(ev client.Event) {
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
				if e.TotalRevenue >= s.TotalRevenue {
					s.LastTickRevenue = e.TotalRevenue - s.TotalRevenue
				} else {
					s.LastTickRevenue = 0
				}
				s.TotalRevenue = e.TotalRevenue
				break
			}
		}

	case ev.Market != nil:
		prev := make(map[int64]client.StoreState, len(s.MyStores))
		for _, st := range s.MyStores {
			prev[st.StoreId] = st
		}
		s.PrevMyStores = prev
		s.MyStores = append([]client.StoreState{}, ev.Market.Stores...)
		for _, ms := range ev.Market.Stores {
			ws := s.WorldStores[ms.StoreId]
			ws.Id = ms.StoreId
			ws.Name = ms.StoreName
			ws.Rating = ms.Rating
			ws.ShelfCapacity = ms.ShelfCapacity
			ws.Owner = s.TeamName
			s.WorldStores[ms.StoreId] = ws
			s.StoresByName[ms.StoreName] = ms.StoreId
		}
		s.recomputeWonStoresLocked()

	case ev.Contracts != nil:
		s.Contracts = append([]client.ContractState{}, ev.Contracts.Contracts...)
		for _, id := range ev.Contracts.Expired {
			s.ExpiredIDs[id] = true
		}
		for _, id := range ev.Contracts.Cancelled {
			s.CancelledIDs[id] = true
		}

	case ev.Auction != nil:
		a := ev.Auction
		s.Phase = "AUCTION"
		// Record zoneNames and shelfCapacity discovered from auction events.
		if id, ok := s.StoresByName[a.StoreName]; ok {
			ws := s.WorldStores[id]
			if a.ShelfCapacity > 0 {
				ws.ShelfCapacity = a.ShelfCapacity
			}
			if len(a.ZoneNames) > 0 {
				ws.ZoneNames = append([]string{}, a.ZoneNames...)
			}
			s.WorldStores[id] = ws
		}
		if a.Status == "CLOSED" {
			delete(s.ActiveAuctions, a.RoundId)
			s.ClosedAuctions[a.RoundId] = a
			if (a.WinOutcome == "HIGH_BIDDER" || a.WinOutcome == "FALLBACK") && a.CurrentLeader == s.TeamName {
				if id, ok := s.StoresByName[a.StoreName]; ok {
					ws := s.WorldStores[id]
					ws.Owner = s.TeamName
					s.WorldStores[id] = ws
				}
				if !s.deductedAuctionRounds[a.RoundId] && a.CurrentHighBid > 0 {
					s.deductedAuctionRounds[a.RoundId] = true
					s.Balance -= a.CurrentHighBid
					if s.Balance < 0 {
						s.Balance = 0
					}
				}
			}
			s.recomputeWonStoresLocked()
		} else {
			s.ActiveAuctions[a.RoundId] = a
		}

	case ev.ZoneStats != nil:
		for _, z := range ev.ZoneStats.Zones {
			s.Zones[z.ZoneId] = z
			s.ZonesByName[z.ZoneName] = z.ZoneId
			for _, st := range z.Stores {
				ws := s.WorldStores[st.StoreId]
				ws.Id = st.StoreId
				ws.Name = st.StoreName
				ws.Rating = st.Rating
				ws.Owner = st.OwnerTeam
				if !slices.Contains(ws.ZoneNames, z.ZoneName) {
					ws.ZoneNames = append(ws.ZoneNames, z.ZoneName)
				}
				s.WorldStores[st.StoreId] = ws
				s.StoresByName[st.StoreName] = st.StoreId
			}
		}
		s.recomputeWonStoresLocked()
	}
}

func (s *State) recomputeWonStoresLocked() {
	owned := make(map[string]bool)
	for _, ms := range s.MyStores {
		owned[ms.StoreName] = true
	}
	for _, ws := range s.WorldStores {
		if ws.Owner == s.TeamName && ws.Name != "" {
			owned[ws.Name] = true
		}
	}
	s.WonStores = len(owned)
}

// Snapshot returns a consistent copy of the state for the strategy to read.
func (s *State) Snapshot() Snapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()

	auctions := make(map[int64]*client.AuctionEvent, len(s.ActiveAuctions))
	for k, v := range s.ActiveAuctions {
		cp := *v
		cp.ZoneNames = append([]string{}, v.ZoneNames...)
		auctions[k] = &cp
	}

	closed := make(map[int64]*client.AuctionEvent, len(s.ClosedAuctions))
	for k, v := range s.ClosedAuctions {
		cp := *v
		cp.ZoneNames = append([]string{}, v.ZoneNames...)
		closed[k] = &cp
	}

	worldStores := make(map[int64]WorldStore, len(s.WorldStores))
	for id, ws := range s.WorldStores {
		ws.ZoneNames = append([]string{}, ws.ZoneNames...)
		ws.Pricing = append([]client.StorePrice{}, ws.Pricing...)
		worldStores[id] = ws
	}

	zones := make(map[int64]client.ZoneStat, len(s.Zones))
	for id, z := range s.Zones {
		z.Stores = append([]client.StoreStat{}, z.Stores...)
		zones[id] = z
	}

	var auctionSettings *client.AuctionSettings
	if s.AuctionSettings != nil {
		cp := *s.AuctionSettings
		auctionSettings = &cp
	}

	return Snapshot{
		Phase:              s.Phase,
		Tick:               s.Tick,
		MapId:              s.MapId,
		Balance:            s.Balance,
		TotalRevenue:       s.TotalRevenue,
		LastTickRevenue:    s.LastTickRevenue,
		TeamName:           s.TeamName,
		WonStores:          s.WonStores,
		AuctionSettings:    auctionSettings,
		TeamDisplayNames:   maps.Clone(s.TeamDisplayNames),
		PublicStoreVisible: s.PublicStoreVisible,
		ExposeQueuedDemand: s.ExposeQueuedDemand,
		StoreRevVisible:    s.StoreRevVisible,
		SupplierAssoc:      s.SupplierAssoc,
		MyStores:           append([]client.StoreState{}, s.MyStores...),
		PrevMyStores:       maps.Clone(s.PrevMyStores),
		Contracts:          append([]client.ContractState{}, s.Contracts...),
		ExpiredCount:       len(s.ExpiredIDs),
		CancelledCount:     len(s.CancelledIDs),
		Leaderboard:        append([]client.LeaderboardEntry{}, s.Leaderboard...),
		ActiveAuctions:     auctions,
		ClosedAuctions:     closed,
		Suppliers:          append([]client.Supplier{}, s.Suppliers...),
		WorldStores:        worldStores,
		StoresByName:       maps.Clone(s.StoresByName),
		Zones:              zones,
		ZonesByName:        maps.Clone(s.ZonesByName),
	}
}

// Snapshot is an immutable point-in-time copy of the game state.
type Snapshot struct {
	Phase              string
	Tick               int64
	MapId              *int64
	Balance            int64
	TotalRevenue       int64
	LastTickRevenue    int64
	TeamName           string
	WonStores          int
	AuctionSettings    *client.AuctionSettings
	TeamDisplayNames   map[string]string
	PublicStoreVisible bool
	ExposeQueuedDemand bool
	StoreRevVisible    bool
	SupplierAssoc      bool
	MyStores           []client.StoreState
	PrevMyStores       map[int64]client.StoreState
	Contracts          []client.ContractState
	ExpiredCount       int
	CancelledCount     int
	Leaderboard        []client.LeaderboardEntry
	ActiveAuctions     map[int64]*client.AuctionEvent
	ClosedAuctions     map[int64]*client.AuctionEvent
	Suppliers          []client.Supplier
	WorldStores        map[int64]WorldStore
	StoresByName       map[string]int64
	Zones              map[int64]client.ZoneStat
	ZonesByName        map[string]int64
}

// ActiveAuction returns the single currently open sequential auction round, if any.
func (sn Snapshot) ActiveAuction() *client.AuctionEvent {
	var best *client.AuctionEvent
	for _, a := range sn.ActiveAuctions {
		if a == nil || a.Status == "CLOSED" {
			continue
		}
		if best == nil || a.RoundId < best.RoundId {
			best = a
		}
	}
	return best
}

// CompetitorCount returns the number of competing teams (excluding Spectator).
func (sn Snapshot) CompetitorCount() int {
	n := 0
	for name := range sn.TeamDisplayNames {
		if name != "Spectator" {
			n++
		}
	}
	if n == 0 {
		n = len(sn.Leaderboard)
	}
	return n
}
