// Package world maintains the bot's unified view of the map, zones, outposts,
// suppliers, and live game state assembled from REST snapshots and SSE events.
package world

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/hackathon/sapibot/internal/client"
	"github.com/hackathon/sapibot/internal/telemetry"
)

// Zone represents a market zone (tribe) and the outposts serving it.
type Zone struct {
	ID         int64
	Name       string
	Population int
	StoreNames []string // sorted unique outpost names serving this zone
}

// Outpost represents a retail store on the map.
type Outpost struct {
	ID            int64
	Name          string
	ShelfCapacity int
	Rating        float64
	Owner         string
	Zones         []string // sorted unique zone names served by this outpost
	AuctionClosed bool     // true once its auction round closes
	WinOutcome    string   // HIGH_BIDDER, FALLBACK, NO_BIDS, NO_WINNER
}

// SupplyMarket aggregates wholesale supplier metrics for the active map.
type SupplyMarket struct {
	Suppliers        []client.Supplier
	AvgWholesale     float64 // arithmetic mean of pricePerUnit (used in reservation price formula)
	MinPrice         int64   // cheapest supplier pricePerUnit (used in end-of-game inventory valuation)
	MaxPrice         int64
	TotalCapacity    int
	TotalUsed        int
	TotalQueued      int64
	HasQueuedMetrics bool
}

// RivalStatus summarizes one competing house's remaining auction capacity.
type RivalStatus struct {
	TeamName      string
	OwnedStores   int
	SlotsLeft     int
	SpentCash     int64
	EstCashLeft   int64
	StillInMarket bool // true if the rival still has store slots left and can afford >= minBid
}

// Snapshot is an immutable point-in-time copy of the world model safe for strategy/valuation reads.
type Snapshot struct {
	TeamName         string
	DisplayName      string
	Balance          int64
	Phase            string
	Tick             int64
	GameName         string
	MapID            *int64
	AuctionSettings  client.AuctionSettings
	ParticipantCount int
	ParticipantNames []string // sorted participating non-Spectator team names

	ZonesByName    map[string]Zone
	OutpostsByName map[string]Outpost
	OutpostsByID   map[int64]Outpost
	Supply         SupplyMarket
	MyStores       []client.MarketStoreState
	Contracts      []client.ContractState
	ActiveAuctions map[int64]client.AuctionEvent
	StoreSalePrice map[string]int64 // storeName -> known winning auction bid
}

// OwnedCount returns how many outposts are currently owned by our team.
func (s Snapshot) OwnedCount() int {
	if len(s.MyStores) > 0 {
		return len(s.MyStores)
	}
	count := 0
	for _, o := range s.OutpostsByName {
		if o.Owner != "" && o.Owner == s.TeamName {
			count++
		}
	}
	return count
}

// OwnedCountByTeam returns how many outposts each team currently owns.
func (s Snapshot) OwnedCountByTeam() map[string]int {
	counts := make(map[string]int)
	for _, o := range s.OutpostsByName {
		if o.Owner != "" {
			counts[o.Owner]++
		}
	}
	return counts
}

// Rivals returns per-competitor slot and estimated cash-left status for every participating
// team other than our own.
func (s Snapshot) Rivals() []RivalStatus {
	ownedByTeam := s.OwnedCountByTeam()
	spentByTeam := make(map[string]int64)
	for storeName, price := range s.StoreSalePrice {
		if o, ok := s.OutpostsByName[storeName]; ok && o.Owner != "" {
			spentByTeam[o.Owner] += price
		}
	}

	// Collect known rival names from ParticipantNames plus any store owners seen so far.
	rivalSet := make(map[string]struct{})
	for _, name := range s.ParticipantNames {
		if name != "" && name != "Spectator" && name != s.TeamName {
			rivalSet[name] = struct{}{}
		}
	}
	for owner := range ownedByTeam {
		if owner != "" && owner != "Spectator" && owner != s.TeamName {
			rivalSet[owner] = struct{}{}
		}
	}

	maxStores := s.AuctionSettings.MaxStoresPerTeam
	startBal := s.AuctionSettings.StartingBalance
	minBid := s.AuctionSettings.MinBid
	if minBid <= 0 {
		minBid = 1
	}

	names := make([]string, 0, len(rivalSet))
	for name := range rivalSet {
		names = append(names, name)
	}
	sort.Strings(names)

	rivals := make([]RivalStatus, 0, len(names))
	for _, name := range names {
		owned := ownedByTeam[name]
		slotsLeft := 0
		if maxStores > 0 {
			slotsLeft = maxStores - owned
			if slotsLeft < 0 {
				slotsLeft = 0
			}
		} else {
			slotsLeft = 1
		}
		spent := spentByTeam[name]
		estLeft := startBal - spent
		if estLeft < 0 {
			estLeft = 0
		}
		canBid := slotsLeft > 0 && (startBal <= 0 || estLeft >= minBid)
		rivals = append(rivals, RivalStatus{
			TeamName:      name,
			OwnedStores:   owned,
			SlotsLeft:     slotsLeft,
			SpentCash:     spent,
			EstCashLeft:   estLeft,
			StillInMarket: canBid,
		})
	}
	return rivals
}

// ActiveCompetitorCount returns how many rival teams can still buy at least one more outpost.
// If individual team names were not provided, falls back to ParticipantCount - 1 adjusted for
// rival-owned stores.
func (s Snapshot) ActiveCompetitorCount() int {
	rivals := s.Rivals()
	if len(rivals) > 0 {
		active := 0
		for _, r := range rivals {
			if r.StillInMarket {
				active++
			}
		}
		// Account for any unnamed participants if ParticipantCount > len(rivals)+1.
		unnamed := s.ParticipantCount - 1 - len(rivals)
		if unnamed > 0 {
			active += unnamed
		}
		return active
	}
	if s.ParticipantCount <= 1 {
		return 0
	}
	return s.ParticipantCount - 1
}

// RemainingRivalSlots returns the total number of outpost slots still available to all rivals.
func (s Snapshot) RemainingRivalSlots() int {
	maxStores := s.AuctionSettings.MaxStoresPerTeam
	if maxStores <= 0 {
		return s.ActiveCompetitorCount()
	}

	rivals := s.Rivals()
	if len(rivals) > 0 {
		total := 0
		for _, r := range rivals {
			if r.StillInMarket {
				total += r.SlotsLeft
			}
		}
		unnamed := s.ParticipantCount - 1 - len(rivals)
		if unnamed > 0 {
			total += unnamed * maxStores
		}
		return total
	}

	if s.ParticipantCount <= 1 {
		return 0
	}
	totalRivalSlots := (s.ParticipantCount - 1) * maxStores
	rivalOwned := 0
	for owner, count := range s.OwnedCountByTeam() {
		if owner != s.TeamName {
			rivalOwned += count
		}
	}
	rem := totalRivalSlots - rivalOwned
	if rem < 0 {
		return 0
	}
	return rem
}

// OwnedOutposts returns all outposts currently owned by our team, sorted by name.
func (s Snapshot) OwnedOutposts() []Outpost {
	var out []Outpost
	for _, o := range s.OutpostsByName {
		if o.Owner != "" && o.Owner == s.TeamName {
			out = append(out, o)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// State holds the thread-safe world model updated by REST bootstrap and SSE events.
type State struct {
	mu sync.RWMutex

	teamName         string
	displayName      string
	balance          int64
	phase            string
	tick             int64
	gameName         string
	mapID            *int64
	auctionSettings  client.AuctionSettings
	participantCount int
	participantNames []string

	zonesByName    map[string]*Zone
	outpostsByName map[string]*Outpost
	outpostsByID   map[int64]*Outpost
	supply         SupplyMarket
	myStores       []client.MarketStoreState
	contracts      []client.ContractState
	activeAuctions map[int64]client.AuctionEvent
	storeSalePrice map[string]int64
}

// New creates an empty world State for the identified team.
func New(me *client.TeamInfo) *State {
	s := &State{
		zonesByName:    make(map[string]*Zone),
		outpostsByName: make(map[string]*Outpost),
		outpostsByID:   make(map[int64]*Outpost),
		activeAuctions: make(map[int64]client.AuctionEvent),
		storeSalePrice: make(map[string]int64),
	}
	if me != nil {
		s.teamName = me.TeamName
		s.displayName = me.DisplayName
		s.balance = me.Balance
	}
	return s
}

// LoadFromServer fetches game state, suppliers, map geometry, and any missing store shelf capacities
// from GameClient and populates the world model, logging a breakdown of map-loading latency.
func LoadFromServer(ctx context.Context, gc *client.GameClient, me *client.TeamInfo) (*State, error) {
	totalStart := time.Now()
	s := New(me)

	t0 := time.Now()
	gs, err := gc.GetGameState(ctx)
	if err != nil {
		return nil, fmt.Errorf("load game state: %w", err)
	}
	gameStateDur := time.Since(t0)
	s.ApplyGameState(gs)

	t1 := time.Now()
	suppliers, err := gc.GetSuppliers(ctx)
	if err != nil {
		return nil, fmt.Errorf("load suppliers: %w", err)
	}
	suppliersDur := time.Since(t1)
	s.ApplySuppliers(suppliers)

	t2 := time.Now()
	hasGeometry := false
	if mapBundle, err := gc.GetGameMap(ctx); err != nil {
		slog.Warn("could not fetch GET /game/map; will learn zone links from auction/zone-stats events", "err", err)
	} else if mapBundle != nil {
		hasGeometry = mapBundle.Data != nil
		s.ApplyGameMap(mapBundle)
	}
	gameMapDur := time.Since(t2)

	// Fetch GET /stores/{id} for any outpost whose shelf capacity is still unknown
	// (for example when GET /game/map has data=null on a YAML-only map).
	t3 := time.Now()
	missingIDs := s.outpostIDsMissingCapacity()
	for _, id := range missingIDs {
		detail, err := gc.GetStore(ctx, id)
		if err != nil {
			slog.Warn("could not fetch store detail", "storeId", id, "err", err)
			continue
		}
		s.ApplyStoreDetail(detail)
	}
	storeDetailsDur := time.Since(t3)

	slog.Info("timing: read map",
		"total", telemetry.FormatDuration(time.Since(totalStart)),
		"gameState", telemetry.FormatDuration(gameStateDur),
		"suppliers", telemetry.FormatDuration(suppliersDur),
		"gameMap", telemetry.FormatDuration(gameMapDur),
		"hasGeometry", hasGeometry,
		"storeDetails", telemetry.FormatDuration(storeDetailsDur),
		"storeDetailsFetched", len(missingIDs),
	)

	return s, nil
}

func (s *State) outpostIDsMissingCapacity() []int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var ids []int64
	for _, o := range s.outpostsByName {
		if o.ShelfCapacity <= 0 && o.ID > 0 {
			ids = append(ids, o.ID)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// ApplyTeamInfo synchronizes team identity and exact cash balance from GET /teams/me.
func (s *State) ApplyTeamInfo(me *client.TeamInfo) {
	if me == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if me.TeamName != "" {
		s.teamName = me.TeamName
	}
	if me.DisplayName != "" {
		s.displayName = me.DisplayName
	}
	s.balance = me.Balance
}

// ApplyGameState merges a GET /game/state snapshot into the world model.
func (s *State) ApplyGameState(gs *client.GameState) {
	if gs == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	s.phase = gs.Phase
	s.tick = gs.Tick
	s.gameName = gs.GameName
	s.mapID = gs.MapID
	s.auctionSettings = gs.AuctionSettings

	if len(gs.LobbyTeams) > 0 {
		s.participantCount = len(gs.LobbyTeams)
		var names []string
		for _, lt := range gs.LobbyTeams {
			if lt.Name != "" && lt.Name != "Spectator" {
				names = appendUniqueSorted(names, lt.Name)
			}
		}
		if len(names) > 0 {
			s.participantNames = names
		}
	} else if len(gs.TeamDisplayNames) > 0 {
		var names []string
		for name := range gs.TeamDisplayNames {
			if name != "" && name != "Spectator" {
				names = appendUniqueSorted(names, name)
			}
		}
		if len(names) > 0 {
			s.participantCount = len(names)
			s.participantNames = names
		}
	}

	// If we are still in LOBBY and our balance is 0, use auctionSettings.StartingBalance for pre-auction planning.
	if s.phase == client.PhaseLobby && s.balance == 0 && gs.AuctionSettings.StartingBalance > 0 {
		s.balance = gs.AuctionSettings.StartingBalance
	}

	for _, z := range gs.Zones {
		zone := s.ensureZoneLocked(z.Name)
		zone.ID = z.ID
		zone.Population = z.Population
	}

	for _, st := range gs.Stores {
		outpost := s.ensureOutpostLocked(st.Name)
		outpost.ID = st.ID
		outpost.Rating = st.Rating
		outpost.Owner = st.Owner
		if st.ID > 0 {
			s.outpostsByID[st.ID] = outpost
		}
	}
}

// ApplyGameMap merges optional GET /game/map geometry and store-to-zone memberships.
func (s *State) ApplyGameMap(bundle *client.GameMapBundle) {
	if bundle == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if bundle.MapID != nil {
		s.mapID = bundle.MapID
	}
	if bundle.Data == nil {
		return
	}

	for _, mz := range bundle.Data.Zones {
		zone := s.ensureZoneLocked(mz.Name)
		if mz.Population > 0 {
			zone.Population = mz.Population
		}
	}

	for _, ms := range bundle.Data.Stores {
		outpost := s.ensureOutpostLocked(ms.Name)
		if ms.ShelfCapacity > 0 {
			outpost.ShelfCapacity = ms.ShelfCapacity
		}
		for _, zoneName := range ms.Zones {
			s.linkOutpostZoneLocked(outpost.Name, zoneName)
		}
	}
}

// ApplyStoreDetail merges GET /stores/{id} data (such as shelfCapacity).
func (s *State) ApplyStoreDetail(detail *client.StoreDetail) {
	if detail == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	outpost := s.ensureOutpostLocked(detail.Name)
	if detail.ID > 0 {
		outpost.ID = detail.ID
		s.outpostsByID[detail.ID] = outpost
	}
	if detail.ShelfCapacity > 0 {
		outpost.ShelfCapacity = detail.ShelfCapacity
	}
	if detail.Rating > 0 {
		outpost.Rating = detail.Rating
	}
	if detail.Owner != "" {
		outpost.Owner = detail.Owner
	}
}

// ApplySuppliers updates the wholesale supplier market snapshot.
func (s *State) ApplySuppliers(suppliers []client.Supplier) {
	s.mu.Lock()
	defer s.mu.Unlock()

	copied := make([]client.Supplier, len(suppliers))
	copy(copied, suppliers)
	sort.Slice(copied, func(i, j int) bool {
		if copied[i].PricePerUnit != copied[j].PricePerUnit {
			return copied[i].PricePerUnit < copied[j].PricePerUnit
		}
		return copied[i].ID < copied[j].ID
	})

	market := SupplyMarket{
		Suppliers: copied,
	}
	var priceSum int64
	for i, sup := range copied {
		priceSum += sup.PricePerUnit
		if i == 0 || sup.PricePerUnit < market.MinPrice {
			market.MinPrice = sup.PricePerUnit
		}
		if i == 0 || sup.PricePerUnit > market.MaxPrice {
			market.MaxPrice = sup.PricePerUnit
		}
		market.TotalCapacity += sup.CapacityPerTick
		market.TotalUsed += sup.UsedCapacity
		if sup.QueuedQuantity != nil {
			market.HasQueuedMetrics = true
			market.TotalQueued += *sup.QueuedQuantity
		}
	}
	if len(copied) > 0 {
		market.AvgWholesale = float64(priceSum) / float64(len(copied))
	}
	s.supply = market
}

// ApplyEvent updates the world model from an incoming SSE Event.
func (s *State) ApplyEvent(ev client.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()

	switch {
	case ev.Tick != nil:
		s.phase = ev.Tick.Phase
		s.tick = ev.Tick.Tick
		if len(ev.Tick.Leaderboard) > 0 {
			s.participantCount = len(ev.Tick.Leaderboard)
			var names []string
			for _, entry := range ev.Tick.Leaderboard {
				if entry.TeamName != "" && entry.TeamName != "Spectator" {
					names = appendUniqueSorted(names, entry.TeamName)
				}
			}
			if len(names) > 0 {
				s.participantNames = names
			}
		}
		for _, entry := range ev.Tick.Leaderboard {
			if entry.TeamName == s.teamName {
				// In LOBBY before auction start, the server reports balance=0; keep StartingBalance for planning.
				if !(s.phase == client.PhaseLobby && entry.Balance == 0 && s.auctionSettings.StartingBalance > 0) {
					s.balance = entry.Balance
				}
				break
			}
		}

	case ev.Auction != nil:
		a := *ev.Auction
		if s.phase != client.PhaseAuction && s.balance == 0 && s.auctionSettings.StartingBalance > 0 {
			s.balance = s.auctionSettings.StartingBalance
		}
		s.phase = client.PhaseAuction
		outpost := s.ensureOutpostLocked(a.StoreName)
		if a.ShelfCapacity > 0 {
			outpost.ShelfCapacity = a.ShelfCapacity
		}
		for _, zName := range a.ZoneNames {
			s.linkOutpostZoneLocked(outpost.Name, zName)
		}
		if a.Status == client.AuctionStatusClosed {
			delete(s.activeAuctions, a.RoundID)
			outpost.AuctionClosed = true
			outpost.WinOutcome = a.WinOutcome
			// If HIGH_BIDDER won, we know the owner and exact sale price immediately;
			// on FALLBACK, caller refreshes GET /game/state for authoritative owner.
			if a.WinOutcome == client.WinOutcomeHighBidder && a.CurrentLeader != "" {
				outpost.Owner = a.CurrentLeader
				s.storeSalePrice[outpost.Name] = a.CurrentHighBid
				if a.CurrentLeader == s.teamName && s.balance >= a.CurrentHighBid {
					s.balance -= a.CurrentHighBid
				}
			}
		} else {
			s.activeAuctions[a.RoundID] = a
		}

	case ev.Market != nil:
		s.myStores = append([]client.MarketStoreState(nil), ev.Market.Stores...)
		for _, st := range ev.Market.Stores {
			outpost := s.ensureOutpostLocked(st.StoreName)
			if st.StoreID > 0 {
				outpost.ID = st.StoreID
				s.outpostsByID[st.StoreID] = outpost
			}
			outpost.Rating = st.Rating
			if st.ShelfCapacity > 0 {
				outpost.ShelfCapacity = st.ShelfCapacity
			}
			outpost.Owner = s.teamName
		}

	case ev.Contracts != nil:
		s.contracts = append([]client.ContractState(nil), ev.Contracts.Contracts...)

	case ev.ZoneStats != nil:
		for _, z := range ev.ZoneStats.Zones {
			zone := s.ensureZoneLocked(z.ZoneName)
			zone.ID = z.ZoneID
			zone.Population = z.Population
			for _, st := range z.Stores {
				outpost := s.ensureOutpostLocked(st.StoreName)
				if st.StoreID > 0 {
					outpost.ID = st.StoreID
					s.outpostsByID[st.StoreID] = outpost
				}
				outpost.Rating = st.Rating
				outpost.Owner = st.OwnerTeam
				s.linkOutpostZoneLocked(outpost.Name, z.ZoneName)
			}
		}
	}
}

// Snapshot returns a deep-enough immutable copy of the world model for analysis.
func (s *State) Snapshot() Snapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()

	zones := make(map[string]Zone, len(s.zonesByName))
	for name, z := range s.zonesByName {
		zones[name] = Zone{
			ID:         z.ID,
			Name:       z.Name,
			Population: z.Population,
			StoreNames: append([]string(nil), z.StoreNames...),
		}
	}

	outpostsByName := make(map[string]Outpost, len(s.outpostsByName))
	outpostsByID := make(map[int64]Outpost, len(s.outpostsByID))
	for name, o := range s.outpostsByName {
		cp := Outpost{
			ID:            o.ID,
			Name:          o.Name,
			ShelfCapacity: o.ShelfCapacity,
			Rating:        o.Rating,
			Owner:         o.Owner,
			Zones:         append([]string(nil), o.Zones...),
			AuctionClosed: o.AuctionClosed,
			WinOutcome:    o.WinOutcome,
		}
		outpostsByName[name] = cp
		if cp.ID > 0 {
			outpostsByID[cp.ID] = cp
		}
	}

	auctions := make(map[int64]client.AuctionEvent, len(s.activeAuctions))
	for id, a := range s.activeAuctions {
		a.ZoneNames = append([]string(nil), a.ZoneNames...)
		auctions[id] = a
	}

	supply := s.supply
	supply.Suppliers = append([]client.Supplier(nil), s.supply.Suppliers...)

	salePrices := make(map[string]int64, len(s.storeSalePrice))
	for k, v := range s.storeSalePrice {
		salePrices[k] = v
	}

	return Snapshot{
		TeamName:         s.teamName,
		DisplayName:      s.displayName,
		Balance:          s.balance,
		Phase:            s.phase,
		Tick:             s.tick,
		GameName:         s.gameName,
		MapID:            s.mapID,
		AuctionSettings:  s.auctionSettings,
		ParticipantCount: s.participantCount,
		ParticipantNames: append([]string(nil), s.participantNames...),
		ZonesByName:      zones,
		OutpostsByName:   outpostsByName,
		OutpostsByID:     outpostsByID,
		Supply:           supply,
		MyStores:         append([]client.MarketStoreState(nil), s.myStores...),
		Contracts:        append([]client.ContractState(nil), s.contracts...),
		ActiveAuctions:   auctions,
		StoreSalePrice:   salePrices,
	}
}

func (s *State) ensureZoneLocked(name string) *Zone {
	if z, ok := s.zonesByName[name]; ok {
		return z
	}
	z := &Zone{Name: name}
	s.zonesByName[name] = z
	return z
}

func (s *State) ensureOutpostLocked(name string) *Outpost {
	if o, ok := s.outpostsByName[name]; ok {
		return o
	}
	o := &Outpost{Name: name}
	s.outpostsByName[name] = o
	return o
}

func (s *State) linkOutpostZoneLocked(outpostName, zoneName string) {
	if outpostName == "" || zoneName == "" {
		return
	}
	outpost := s.ensureOutpostLocked(outpostName)
	zone := s.ensureZoneLocked(zoneName)
	outpost.Zones = appendUniqueSorted(outpost.Zones, zoneName)
	zone.StoreNames = appendUniqueSorted(zone.StoreNames, outpostName)
}

func appendUniqueSorted(slice []string, item string) []string {
	for _, existing := range slice {
		if existing == item {
			return slice
		}
	}
	slice = append(slice, item)
	sort.Strings(slice)
	return slice
}
