// Package client implements GameClient: REST API and SSE communication
// with The Spice Rush game server.
package client

// Product identifiers used by the game server API.
const (
	ProductCategoryProduce = "PRODUCE"
	QualityTierStandard    = "STANDARD"
)

// Game phase constants.
const (
	PhaseLobby    = "LOBBY"
	PhaseAuction  = "AUCTION"
	PhasePlaying  = "PLAYING"
	PhaseFinished = "FINISHED"
)

// Auction round status constants.
const (
	AuctionStatusOpen   = "OPEN"
	AuctionStatusClosed = "CLOSED"
)

// Auction win outcome constants (populated on CLOSED events).
const (
	WinOutcomeHighBidder = "HIGH_BIDDER"
	WinOutcomeFallback   = "FALLBACK"
	WinOutcomeNoBids     = "NO_BIDS"
	WinOutcomeNoWinner   = "NO_WINNER"
)

// Contract status constants.
const (
	ContractStatusQueued    = "QUEUED"
	ContractStatusActive    = "ACTIVE"
	ContractStatusCancelled = "CANCELLED"
	ContractStatusExpired   = "EXPIRED"
)

// --- SSE Event Payloads (received from GET /stream) ---

// TickEvent is broadcast every simulation tick (and on connect / cancel).
type TickEvent struct {
	Tick        int64              `json:"tick"`
	Phase       string             `json:"phase"`
	Leaderboard []LeaderboardEntry `json:"leaderboard"`
}

// LeaderboardEntry is one participating team's standing.
type LeaderboardEntry struct {
	TeamName             string `json:"teamName"`
	Score                int64  `json:"score"`
	Balance              int64  `json:"balance"`
	TotalRevenue         int64  `json:"totalRevenue"`
	ClassificationStatus string `json:"classificationStatus,omitempty"`
	DsqReason            string `json:"dsqReason,omitempty"`
}

// AuctionEvent is broadcast when an auction round opens, updates, or closes.
type AuctionEvent struct {
	RoundID        int64    `json:"roundId"`
	StoreName      string   `json:"storeName"`
	ShelfCapacity  int      `json:"shelfCapacity"`
	CurrentHighBid int64    `json:"currentHighBid"`
	CurrentLeader  string   `json:"currentLeader"`
	EndsAtEpochMs  int64    `json:"endsAtEpochMs"`
	Restricted     bool     `json:"restricted"`
	Status         string   `json:"status"` // "OPEN" or "CLOSED"
	ZoneNames      []string `json:"zoneNames"`
	WinOutcome     string   `json:"winOutcome,omitempty"`
}

// MarketEvent carries private inventory and rating state for this team's owned stores.
type MarketEvent struct {
	Stores []MarketStoreState `json:"stores"`
}

// MarketStoreState is one owned store's state in a MarketEvent.
type MarketStoreState struct {
	StoreID        int64           `json:"storeId"`
	StoreName      string          `json:"storeName"`
	Rating         float64         `json:"rating"`
	ShelfCapacity  int             `json:"shelfCapacity"`
	UsedShelfSpace int             `json:"usedShelfSpace"`
	Inventory      []InventoryItem `json:"inventory"`
}

// InventoryItem represents one SKU slot in a store's inventory.
type InventoryItem struct {
	ProductCategory string `json:"productCategory"`
	QualityTier     string `json:"qualityTier"`
	Quantity        int    `json:"quantity"`
}

// ContractsEvent carries this team's live (QUEUED/ACTIVE) contracts plus terminal IDs.
type ContractsEvent struct {
	Contracts []ContractState `json:"contracts"`
	Expired   []int64         `json:"expired,omitempty"`
	Cancelled []int64         `json:"cancelled,omitempty"`
}

// ContractState is one supplier contract's current state.
type ContractState struct {
	ContractID      int64  `json:"contractId"`
	SupplierID      int64  `json:"supplierId"`
	SupplierName    string `json:"supplierName"`
	StoreID         int64  `json:"storeId"`
	QuantityPerTick int    `json:"quantityPerTick"`
	OfferedPrice    int64  `json:"offeredPrice"`
	DurationTicks   int    `json:"durationTicks"`
	StartTick       *int64 `json:"startTick"` // nil while QUEUED
	EndTick         int64  `json:"endTick"`
	Status          string `json:"status"` // QUEUED, ACTIVE, CANCELLED, EXPIRED
}

// ZoneStatsEvent carries public zone demographics and store ratings/owners each tick.
type ZoneStatsEvent struct {
	Zones []ZoneStat `json:"zones"`
}

// ZoneStat is one zone's population and participating stores.
type ZoneStat struct {
	ZoneID     int64       `json:"zoneId"`
	ZoneName   string      `json:"zoneName"`
	Population int         `json:"population"`
	Stores     []StoreStat `json:"stores"`
}

// StoreStat is one store's public status within a zone.
type StoreStat struct {
	StoreID   int64   `json:"storeId"`
	StoreName string  `json:"storeName"`
	Rating    float64 `json:"rating"`
	OwnerTeam string  `json:"ownerTeam"` // empty if unowned
}

// HeartbeatEvent represents a keep-alive SSE frame.
type HeartbeatEvent struct{}

// --- REST Response Types ---

// TeamInfo is returned by GET /teams/me and PUT /teams/me.
type TeamInfo struct {
	TeamName    string `json:"teamName"`
	DisplayName string `json:"displayName"`
	Balance     int64  `json:"balance"`
}

// AuctionSettings holds effective auction rules from GET /game/state.
type AuctionSettings struct {
	StartingBalance      int64 `json:"startingBalance"`
	RoundDurationSeconds int   `json:"roundDurationSeconds"`
	PollIntervalMs       int64 `json:"pollIntervalMs"`
	BidCooldownMs        int64 `json:"bidCooldownMs"`
	MaxStoresPerTeam     int   `json:"maxStoresPerTeam"`
	MinBid               int64 `json:"minBid"`
	MaxBid               int64 `json:"maxBid"`
}

// LobbyTeam describes a team listed in GET /game/state during LOBBY.
type LobbyTeam struct {
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
	Connected   bool   `json:"connected"`
}

// StorePrice is one SKU price entry on a store.
type StorePrice struct {
	ProductCategory string `json:"productCategory"`
	QualityTier     string `json:"qualityTier"`
	Price           int64  `json:"price"`
}

// StoreFinancials holds optional store revenue summaries when enabled by game settings.
type StoreFinancials struct {
	Tick            int64  `json:"tick"`
	TotalRevenue    *int64 `json:"totalRevenue,omitempty"`
	WindowTicks     *int   `json:"windowTicks,omitempty"`
	RecentRevenue   *int64 `json:"recentRevenue,omitempty"`
	PreviousRevenue *int64 `json:"previousRevenue,omitempty"`
}

// StoreSummary is one store entry returned in GET /game/state.
type StoreSummary struct {
	ID         int64            `json:"id"`
	Name       string           `json:"name"`
	Rating     float64          `json:"rating"`
	Owner      string           `json:"owner"`
	Pricing    []StorePrice     `json:"pricing,omitempty"`
	Financials *StoreFinancials `json:"financials,omitempty"`
}

// ZoneSummary is one zone entry returned in GET /game/state.
type ZoneSummary struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Population int    `json:"population"`
}

// GameState is returned by GET /game/state.
type GameState struct {
	Phase                       string            `json:"phase"`
	GameName                    string            `json:"gameName"`
	MapID                       *int64            `json:"mapId"`
	Tick                        int64             `json:"tick"`
	AuctionSettings             AuctionSettings   `json:"auctionSettings"`
	TeamDisplayNames            map[string]string `json:"teamDisplayNames"`
	LobbyTeams                  []LobbyTeam       `json:"lobbyTeams,omitempty"`
	StoreRevenueVisible         bool              `json:"storeRevenueVisible"`
	StoreRevenueSummaryVisible  bool              `json:"storeRevenueSummaryVisible"`
	SupplierAssociationsVisible bool              `json:"supplierAssociationsVisible"`
	Stores                      []StoreSummary    `json:"stores"`
	Zones                       []ZoneSummary     `json:"zones"`
}

// StoreDetail is returned by GET /stores/{id}.
type StoreDetail struct {
	ID            int64            `json:"id"`
	Name          string           `json:"name"`
	Rating        float64          `json:"rating"`
	ShelfCapacity int              `json:"shelfCapacity"`
	Owner         string           `json:"owner"`
	Inventory     []InventoryItem  `json:"inventory,omitempty"`
	Pricing       []StorePrice     `json:"pricing,omitempty"`
	Financials    *StoreFinancials `json:"financials,omitempty"`
}

// Supplier is returned by GET /suppliers.
type Supplier struct {
	ID              int64    `json:"id"`
	Name            string   `json:"name"`
	ProductCategory string   `json:"productCategory"`
	QualityTier     string   `json:"qualityTier"`
	PricePerUnit    int64    `json:"pricePerUnit"`
	CapacityPerTick int      `json:"capacityPerTick"`
	UsedCapacity    int      `json:"usedCapacity"`
	ActiveTeams     []string `json:"activeTeams,omitempty"`
	QueuedQuantity  *int64   `json:"queuedQuantity,omitempty"`
}

// GameMapBundle is returned by GET /game/map. Data may be nil if no renderer geometry exists.
type GameMapBundle struct {
	MapID *int64   `json:"mapId"`
	Data  *MapData `json:"data"`
}

// MapData holds map geometry and explicit store-to-zone memberships when available.
type MapData struct {
	Zones  []MapZone  `json:"zones"`
	Stores []MapStore `json:"stores"`
}

// MapZone is one zone record in GET /game/map.
type MapZone struct {
	Name         string    `json:"name"`
	Population   int       `json:"population"`
	Center       []float64 `json:"center,omitempty"`
	RadiusMeters float64   `json:"radiusMeters,omitempty"`
}

// MapStore is one store record in GET /game/map, including explicit zone memberships.
type MapStore struct {
	Name          string   `json:"name"`
	ShelfCapacity int      `json:"shelfCapacity"`
	Lng           float64  `json:"lng,omitempty"`
	Lat           float64  `json:"lat,omitempty"`
	Zones         []string `json:"zones"`
}

// SupplierLink is returned by GET /admin/supplier-links when player visibility is enabled.
type SupplierLink struct {
	SupplierID int64  `json:"supplierId"`
	StoreID    int64  `json:"storeId"`
	TeamName   string `json:"teamName"`
	Status     string `json:"status"`
}

// --- REST Request Types ---

// DisplayNameRequest is the body for PUT /teams/me.
type DisplayNameRequest struct {
	DisplayName string `json:"displayName"`
}

// BidRequest is the body for POST /auction/bid.
type BidRequest struct {
	RoundID int64 `json:"roundId"`
	Amount  int64 `json:"amount"`
}

// ContractRequest is the body for POST /contracts.
type ContractRequest struct {
	SupplierID      int64 `json:"supplierId"`
	StoreID         int64 `json:"storeId"`
	QuantityPerTick int   `json:"quantityPerTick"`
	OfferedPrice    int64 `json:"offeredPrice"`
	DurationTicks   int   `json:"durationTicks"`
}

// PricingRequest is the body for PUT /stores/{id}/pricing.
type PricingRequest struct {
	ProductCategory string `json:"productCategory"`
	QualityTier     string `json:"qualityTier"`
	Price           int64  `json:"price"`
}
