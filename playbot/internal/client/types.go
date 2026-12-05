// Package client contains all types that mirror the game server's JSON API.
// The `json:"fieldName"` tags tell Go's JSON library what field names to use
// when encoding/decoding — they must match the server's Java record fields exactly.
package client

import (
	"fmt"
	"time"
)

// --- SSE event types (received from GET /stream) ---

// TickEvent is broadcast every game tick. It carries the current phase,
// tick number, and the public leaderboard.
type TickEvent struct {
	Tick        int64              `json:"tick"`
	Phase       string             `json:"phase"`
	Leaderboard []LeaderboardEntry `json:"leaderboard"`
}

// LeaderboardEntry is one team's public standing.
type LeaderboardEntry struct {
	TeamName             string `json:"teamName"`
	Score                int64  `json:"score"`
	Balance              int64  `json:"balance"`
	TotalRevenue         int64  `json:"totalRevenue"`
	ClassificationStatus string `json:"classificationStatus,omitempty"`
	DsqReason            string `json:"dsqReason,omitempty"`
}

// AuctionEvent is broadcast when an auction round is open or closes.
type AuctionEvent struct {
	RoundId        int64    `json:"roundId"`
	StoreName      string   `json:"storeName"`
	ShelfCapacity  int      `json:"shelfCapacity"`
	CurrentHighBid int64    `json:"currentHighBid"`
	CurrentLeader  string   `json:"currentLeader"`
	EndsAtEpochMs  int64    `json:"endsAtEpochMs"`
	Restricted     bool     `json:"restricted"`
	Status         string   `json:"status"` // "OPEN" or "CLOSED"
	ZoneNames      []string `json:"zoneNames,omitempty"`
	WinOutcome     string   `json:"winOutcome,omitempty"` // "HIGH_BIDDER", "FALLBACK", "NO_BIDS", "NO_WINNER"
}

// MarketEvent carries inventory/rating info for the calling team's stores.
type MarketEvent struct {
	Stores []StoreState `json:"stores"`
}

// StoreState is the state of one store in a MarketEvent.
type StoreState struct {
	StoreId        int64           `json:"storeId"`
	StoreName      string          `json:"storeName"`
	Rating         float64         `json:"rating"`
	ShelfCapacity  int             `json:"shelfCapacity"`
	UsedShelfSpace int             `json:"usedShelfSpace"`
	Inventory      []InventoryItem `json:"inventory"`
}

// InventoryItem is one product/quality slot in a store's inventory.
type InventoryItem struct {
	ProductCategory string `json:"productCategory"`
	QualityTier     string `json:"qualityTier"`
	Quantity        int    `json:"quantity"`
}

// ContractsEvent carries the calling team's active and queued contracts.
type ContractsEvent struct {
	Contracts []ContractState `json:"contracts"`
	Expired   []int64         `json:"expired,omitempty"`
	Cancelled []int64         `json:"cancelled,omitempty"`
}

// ContractState is one supplier contract's current state.
type ContractState struct {
	ContractId      int64  `json:"contractId"`
	SupplierId      int64  `json:"supplierId"`
	SupplierName    string `json:"supplierName"`
	StoreId         int64  `json:"storeId"`
	QuantityPerTick int    `json:"quantityPerTick"`
	OfferedPrice    int64  `json:"offeredPrice"`
	DurationTicks   int    `json:"durationTicks"`
	StartTick       *int64 `json:"startTick"` // pointer because it can be null (QUEUED contracts)
	EndTick         int64  `json:"endTick"`
	Status          string `json:"status"` // "QUEUED", "ACTIVE", "CANCELLED", "EXPIRED"
}

// ZoneStatsEvent carries public zone and store data every tick.
type ZoneStatsEvent struct {
	Zones []ZoneStat `json:"zones"`
}

// ZoneStat is one zone's demographics and its stores.
type ZoneStat struct {
	ZoneId     int64       `json:"zoneId"`
	ZoneName   string      `json:"zoneName"`
	Population int         `json:"population"`
	Stores     []StoreStat `json:"stores"`
}

// StoreStat is one store's public info within a zone.
type StoreStat struct {
	StoreId   int64   `json:"storeId"`
	StoreName string  `json:"storeName"`
	Rating    float64 `json:"rating"`
	OwnerTeam string  `json:"ownerTeam"` // empty string if unowned
}

// --- REST request/response types ---

// Supplier is returned by GET /suppliers.
type Supplier struct {
	Id              int64    `json:"id"`
	Name            string   `json:"name"`
	ProductCategory string   `json:"productCategory"`
	QualityTier     string   `json:"qualityTier"`
	PricePerUnit    int64    `json:"pricePerUnit"`
	CapacityPerTick int      `json:"capacityPerTick"`
	UsedCapacity    int      `json:"usedCapacity"`
	ActiveTeams     []string `json:"activeTeams,omitempty"`
	QueuedQuantity  *int64   `json:"queuedQuantity,omitempty"`
}

// TeamInfo is returned by GET /teams/me.
type TeamInfo struct {
	TeamName    string `json:"teamName"`
	DisplayName string `json:"displayName"`
	Balance     int64  `json:"balance"`
}

// AuctionSettings mirrors the server's auctionSettings object in GET /game/state.
type AuctionSettings struct {
	StartingBalance      int64 `json:"startingBalance"`
	RoundDurationSeconds int   `json:"roundDurationSeconds"`
	PollIntervalMs       int64 `json:"pollIntervalMs"`
	BidCooldownMs        int64 `json:"bidCooldownMs"`
	MaxStoresPerTeam     int   `json:"maxStoresPerTeam"`
	MinBid               int64 `json:"minBid"`
	MaxBid               int64 `json:"maxBid"`
}

// StorePrice is a product price on a store.
type StorePrice struct {
	ProductCategory string `json:"productCategory"`
	QualityTier     string `json:"qualityTier"`
	Price           int64  `json:"price"`
}

// StoreFinancials holds optional store revenue visibility data.
type StoreFinancials struct {
	Tick            int64  `json:"tick"`
	TotalRevenue    *int64 `json:"totalRevenue,omitempty"`
	WindowTicks     *int   `json:"windowTicks,omitempty"`
	RecentRevenue   *int64 `json:"recentRevenue,omitempty"`
	PreviousRevenue *int64 `json:"previousRevenue,omitempty"`
}

// StoreSummary is one store entry in GET /game/state.
type StoreSummary struct {
	Id         int64            `json:"id"`
	Name       string           `json:"name"`
	Rating     float64          `json:"rating"`
	Owner      string           `json:"owner"`
	Pricing    []StorePrice     `json:"pricing"`
	Financials *StoreFinancials `json:"financials"`
}

// StoreDetail is returned by GET /stores/{id}.
type StoreDetail struct {
	Id            int64            `json:"id"`
	Name          string           `json:"name"`
	Rating        float64          `json:"rating"`
	ShelfCapacity int              `json:"shelfCapacity"`
	Owner         string           `json:"owner"`
	Inventory     []InventoryItem  `json:"inventory"`
	Pricing       []StorePrice     `json:"pricing"`
	Financials    *StoreFinancials `json:"financials"`
}

// ZoneSummary is one zone entry in GET /game/state.
type ZoneSummary struct {
	Id         int64   `json:"id"`
	Name       string  `json:"name"`
	Population int     `json:"population"`
	StoreIds   []int64 `json:"storeIds"`
}

// GameStateInfo is returned by GET /game/state.
type GameStateInfo struct {
	Phase                         string            `json:"phase"`
	Tick                          int64             `json:"tick"`
	GameName                      string            `json:"gameName"`
	MapId                         *int64            `json:"mapId"`
	AuctionSettings               *AuctionSettings  `json:"auctionSettings"`
	TeamDisplayNames              map[string]string `json:"teamDisplayNames"`
	Stores                        []StoreSummary    `json:"stores"`
	Zones                         []ZoneSummary     `json:"zones"`
	StoreRevenueVisible           bool              `json:"storeRevenueVisible"`
	StoreRevenueSummaryVisible    bool              `json:"storeRevenueSummaryVisible"`
	SupplierAssociationsVisible   bool              `json:"supplierAssociationsVisible"`
}

// BidRequest is the body for POST /auction/bid.
type BidRequest struct {
	RoundId int64 `json:"roundId"`
	Amount  int64 `json:"amount"`
}

// ContractRequest is the body for POST /contracts.
type ContractRequest struct {
	SupplierId      int64 `json:"supplierId"`
	StoreId         int64 `json:"storeId"`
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

// APIError represents a structured HTTP >= 400 response from the game server.
type APIError struct {
	Method       string
	Path         string
	StatusCode   int
	Code         string
	Message      string
	RetryAfterMs int64
	RetryAfter   time.Duration
	LimitBudget  string
	FieldErrors  map[string]string
}

func (e *APIError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("%s %s: HTTP %d (%s): %s", e.Method, e.Path, e.StatusCode, e.Code, e.Message)
	}
	if e.Message != "" {
		return fmt.Sprintf("%s %s: HTTP %d: %s", e.Method, e.Path, e.StatusCode, e.Message)
	}
	return fmt.Sprintf("%s %s: HTTP %d", e.Method, e.Path, e.StatusCode)
}
