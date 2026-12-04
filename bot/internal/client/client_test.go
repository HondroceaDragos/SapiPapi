package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRESTEndpointsAndAuthHeader(t *testing.T) {
	const testKey = "alpha-key-0000000100000000000000"

	mux := http.NewServeMux()
	requireKey := func(w http.ResponseWriter, r *http.Request) bool {
		if got := r.Header.Get("X-Api-Key"); got != testKey {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":"INVALID_API_KEY","error":"bad key"}`))
			return false
		}
		return true
	}

	mux.HandleFunc("GET /teams/me", func(w http.ResponseWriter, r *http.Request) {
		if !requireKey(w, r) {
			return
		}
		_ = json.NewEncoder(w).Encode(TeamInfo{TeamName: "Team Alpha", DisplayName: "House Alpha", Balance: 100000})
	})
	mux.HandleFunc("PUT /teams/me", func(w http.ResponseWriter, r *http.Request) {
		if !requireKey(w, r) {
			return
		}
		var req DisplayNameRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode PUT /teams/me: %v", err)
		}
		_ = json.NewEncoder(w).Encode(TeamInfo{TeamName: "Team Alpha", DisplayName: req.DisplayName, Balance: 100000})
	})
	mux.HandleFunc("GET /game/state", func(w http.ResponseWriter, r *http.Request) {
		if !requireKey(w, r) {
			return
		}
		mapID := int64(7)
		_ = json.NewEncoder(w).Encode(GameState{
			Phase:    PhaseLobby,
			GameName: "Local Test",
			MapID:    &mapID,
			Tick:     0,
			AuctionSettings: AuctionSettings{
				StartingBalance:      100000,
				RoundDurationSeconds: 10,
				BidCooldownMs:        500,
				MaxStoresPerTeam:     2,
				MinBid:               1,
				MaxBid:               1000000,
			},
			Stores: []StoreSummary{{ID: 1, Name: "Malachite Salt Shop", Rating: 3.0}},
			Zones:  []ZoneSummary{{ID: 10, Name: "Sandsong Ridge", Population: 450}},
		})
	})
	mux.HandleFunc("GET /stores/1", func(w http.ResponseWriter, r *http.Request) {
		if !requireKey(w, r) {
			return
		}
		_ = json.NewEncoder(w).Encode(StoreDetail{
			ID:            1,
			Name:          "Malachite Salt Shop",
			Rating:        3.0,
			ShelfCapacity: 440,
			Owner:         "Team Alpha",
		})
	})
	mux.HandleFunc("GET /suppliers", func(w http.ResponseWriter, r *http.Request) {
		if !requireKey(w, r) {
			return
		}
		queued := int64(50)
		_ = json.NewEncoder(w).Encode([]Supplier{{
			ID:              2,
			Name:            "Sandfire Spice Company",
			ProductCategory: ProductCategoryProduce,
			QualityTier:     QualityTierStandard,
			PricePerUnit:    18,
			CapacityPerTick: 593,
			UsedCapacity:    100,
			QueuedQuantity:  &queued,
		}})
	})
	mux.HandleFunc("GET /leaderboard", func(w http.ResponseWriter, r *http.Request) {
		if !requireKey(w, r) {
			return
		}
		_ = json.NewEncoder(w).Encode([]LeaderboardEntry{{TeamName: "Team Alpha", Score: 120000, Balance: 100000, TotalRevenue: 20000}})
	})
	mux.HandleFunc("GET /game/map", func(w http.ResponseWriter, r *http.Request) {
		if !requireKey(w, r) {
			return
		}
		mapID := int64(7)
		_ = json.NewEncoder(w).Encode(GameMapBundle{
			MapID: &mapID,
			Data: &MapData{
				Zones:  []MapZone{{Name: "Sandsong Ridge", Population: 450}},
				Stores: []MapStore{{Name: "Malachite Salt Shop", ShelfCapacity: 440, Zones: []string{"Sandsong Ridge", "Flint Ridge"}}},
			},
		})
	})
	mux.HandleFunc("GET /admin/supplier-links", func(w http.ResponseWriter, r *http.Request) {
		if !requireKey(w, r) {
			return
		}
		_ = json.NewEncoder(w).Encode([]SupplierLink{{SupplierID: 2, StoreID: 1, TeamName: "Team Alpha", Status: ContractStatusActive}})
	})
	mux.HandleFunc("POST /auction/bid", func(w http.ResponseWriter, r *http.Request) {
		if !requireKey(w, r) {
			return
		}
		var req BidRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.RoundID != 5 || req.Amount != 15000 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("POST /contracts", func(w http.ResponseWriter, r *http.Request) {
		if !requireKey(w, r) {
			return
		}
		var req ContractRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.SupplierID != 2 || req.StoreID != 1 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("DELETE /contracts/42", func(w http.ResponseWriter, r *http.Request) {
		if !requireKey(w, r) {
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("PUT /stores/1/pricing", func(w http.ResponseWriter, r *http.Request) {
		if !requireKey(w, r) {
			return
		}
		var req PricingRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Price != 45 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusOK)
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	gc := NewGameClient(srv.URL, testKey)
	ctx := context.Background()

	me, err := gc.GetMe(ctx)
	if err != nil || me.TeamName != "Team Alpha" || me.Balance != 100000 {
		t.Fatalf("GetMe = (%+v, %v)", me, err)
	}
	updated, err := gc.SetDisplayName(ctx, "Spice Lords")
	if err != nil || updated.DisplayName != "Spice Lords" {
		t.Fatalf("SetDisplayName = (%+v, %v)", updated, err)
	}
	gs, err := gc.GetGameState(ctx)
	if err != nil || gs.Phase != PhaseLobby || gs.AuctionSettings.MaxStoresPerTeam != 2 || len(gs.Stores) != 1 {
		t.Fatalf("GetGameState = (%+v, %v)", gs, err)
	}
	store, err := gc.GetStore(ctx, 1)
	if err != nil || store.ShelfCapacity != 440 {
		t.Fatalf("GetStore = (%+v, %v)", store, err)
	}
	suppliers, err := gc.GetSuppliers(ctx)
	if err != nil || len(suppliers) != 1 || suppliers[0].QueuedQuantity == nil || *suppliers[0].QueuedQuantity != 50 {
		t.Fatalf("GetSuppliers = (%+v, %v)", suppliers, err)
	}
	lb, err := gc.GetLeaderboard(ctx)
	if err != nil || len(lb) != 1 || lb[0].Score != 120000 {
		t.Fatalf("GetLeaderboard = (%+v, %v)", lb, err)
	}
	gm, err := gc.GetGameMap(ctx)
	if err != nil || gm.Data == nil || len(gm.Data.Stores[0].Zones) != 2 {
		t.Fatalf("GetGameMap = (%+v, %v)", gm, err)
	}
	links, err := gc.GetSupplierLinks(ctx)
	if err != nil || len(links) != 1 || links[0].SupplierID != 2 {
		t.Fatalf("GetSupplierLinks = (%+v, %v)", links, err)
	}
	if err := gc.PlaceBid(ctx, 5, 15000); err != nil {
		t.Fatalf("PlaceBid: %v", err)
	}
	if err := gc.SubmitContract(ctx, ContractRequest{
		SupplierID: 2, StoreID: 1, QuantityPerTick: 50, OfferedPrice: 20, DurationTicks: 5,
	}); err != nil {
		t.Fatalf("SubmitContract: %v", err)
	}
	if err := gc.CancelContract(ctx, 42); err != nil {
		t.Fatalf("CancelContract: %v", err)
	}
	if err := gc.SetPricing(ctx, 1, PricingRequest{
		ProductCategory: ProductCategoryProduce, QualityTier: QualityTierStandard, Price: 45,
	}); err != nil {
		t.Fatalf("SetPricing: %v", err)
	}
}

func TestAPIErrorParsingAndGetRetry(t *testing.T) {
	var getAttempts atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auction/bid":
			w.Header().Set("Retry-After", "1")
			w.Header().Set("X-Limit-Budget", "auction_bid")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"code":"BID_RATE_LIMITED","error":"Wait before bidding again","retryAfterMs":325}`))
		case "/suppliers":
			if getAttempts.Add(1) == 1 {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"code":"RATE_LIMITED","error":"slow down","retryAfterMs":10}`))
				return
			}
			_ = json.NewEncoder(w).Encode([]Supplier{{ID: 1, Name: "OK", PricePerUnit: 18}})
		default:
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"code":"WRONG_PHASE","error":"not playing"}`))
		}
	}))
	defer srv.Close()

	gc := NewGameClient(srv.URL, "key")
	ctx := context.Background()

	// POST /auction/bid should NOT silently retry; it must expose retryAfterMs cleanly.
	err := gc.PlaceBid(ctx, 1, 100)
	apiErr, ok := AsAPIError(err)
	if !ok {
		t.Fatalf("expected *APIError, got %T (%v)", err, err)
	}
	if !apiErr.IsRateLimited() || apiErr.Code != ErrCodeBidRateLimited || apiErr.RetryAfter != 325*time.Millisecond || apiErr.LimitBudget != "auction_bid" {
		t.Fatalf("unexpected bid APIError: %+v", apiErr)
	}

	// GET /suppliers should automatically retry once on 429 and succeed.
	suppliers, err := gc.GetSuppliers(ctx)
	if err != nil || len(suppliers) != 1 || getAttempts.Load() != 2 {
		t.Fatalf("expected GET retry success: suppliers=%+v err=%v attempts=%d", suppliers, err, getAttempts.Load())
	}

	// WRONG_PHASE helper check.
	err = gc.CancelContract(ctx, 1)
	if !HasErrorCode(err, ErrCodeWrongPhase) {
		t.Fatalf("expected WRONG_PHASE, got %v", err)
	}
}

func TestSSEStreamParsingReconnectAndLargePayload(t *testing.T) {
	var connections atomic.Int32

	// Build a zone-stats payload larger than bufio.Scanner's default 64 KiB limit.
	largeStores := make([]StoreStat, 0, 1200)
	for i := 0; i < 1200; i++ {
		largeStores = append(largeStores, StoreStat{
			StoreID:   int64(i + 1),
			StoreName: fmt.Sprintf("Outpost-With-Long-Descriptive-Name-%04d", i),
			Rating:    3.5,
			OwnerTeam: "Team Alpha",
		})
	}
	largeZoneJSON, err := json.Marshal(ZoneStatsEvent{
		Zones: []ZoneStat{{ZoneID: 1, ZoneName: "Huge Basin", Population: 9000, Stores: largeStores}},
	})
	if err != nil {
		t.Fatalf("marshal large zone-stats: %v", err)
	}
	if len(largeZoneJSON) <= 64*1024 {
		t.Fatalf("expected payload > 64KiB, got %d", len(largeZoneJSON))
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "text/event-stream" {
			t.Errorf("missing SSE Accept header: %q", r.Header.Get("Accept"))
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)

		connNum := connections.Add(1)
		if connNum == 1 {
			// First connection: send auction + heartbeat + large zone-stats, then close to trigger reconnect.
			_, _ = fmt.Fprint(w, ": comment keepalive\n")
			_, _ = fmt.Fprint(w, "event: auction\n")
			_, _ = fmt.Fprint(w, "data: {\"roundId\":9,\"storeName\":\"Malachite Salt Shop\",\n")
			_, _ = fmt.Fprint(w, "data: \"shelfCapacity\":440,\"currentHighBid\":5000,\"currentLeader\":\"Team Alpha\",\n")
			_, _ = fmt.Fprint(w, "data: \"endsAtEpochMs\":1700000000000,\"status\":\"OPEN\",\"zoneNames\":[\"Sandsong Ridge\",\"Flint Ridge\"]}\n\n")
			_, _ = fmt.Fprint(w, "event: heartbeat\ndata: {}\n\n")
			_, _ = fmt.Fprintf(w, "event: zone-stats\ndata: %s\n\n", largeZoneJSON)
			if flusher != nil {
				flusher.Flush()
			}
			return
		}

		// Second connection: send contracts (with expired/cancelled) + FINISHED tick.
		_, _ = fmt.Fprint(w, "event: contracts\ndata: {\"contracts\":[],\"expired\":[11,12],\"cancelled\":[13]}\n\n")
		_, _ = fmt.Fprint(w, "event: tick\ndata: {\"tick\":50,\"phase\":\"FINISHED\",\"leaderboard\":[{\"teamName\":\"Team Alpha\",\"score\":150000,\"balance\":140000,\"totalRevenue\":90000}]}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		<-r.Context().Done()
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	gc := NewGameClient(srv.URL, "key", Options{
		InitialBackoff: 20 * time.Millisecond,
		MaxBackoff:     50 * time.Millisecond,
	})

	events := gc.StreamEvents(ctx)

	var (
		gotAuction   bool
		gotHeartbeat bool
		gotLargeZone bool
		gotContracts bool
		gotFinished  bool
		connectCount int
	)

	for ev := range events {
		switch {
		case ev.Status != nil && ev.Status.Connected:
			connectCount++
		case ev.Auction != nil:
			if ev.Auction.RoundID == 9 && len(ev.Auction.ZoneNames) == 2 {
				gotAuction = true
			}
		case ev.Heartbeat != nil:
			gotHeartbeat = true
		case ev.ZoneStats != nil:
			if len(ev.ZoneStats.Zones) == 1 && len(ev.ZoneStats.Zones[0].Stores) == 1200 {
				gotLargeZone = true
			}
		case ev.Contracts != nil:
			if len(ev.Contracts.Expired) == 2 && len(ev.Contracts.Cancelled) == 1 {
				gotContracts = true
			}
		case ev.Tick != nil && ev.Tick.Phase == PhaseFinished:
			gotFinished = true
			cancel()
		}
	}

	if connectCount < 2 || !gotAuction || !gotHeartbeat || !gotLargeZone || !gotContracts || !gotFinished {
		t.Fatalf("missing expected SSE events: connects=%d auction=%v heartbeat=%v largeZone=%v contracts=%v finished=%v",
			connectCount, gotAuction, gotHeartbeat, gotLargeZone, gotContracts, gotFinished)
	}
}

func TestSSEStopsOnUnauthorized(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":"INVALID_API_KEY","error":"bad key"}`))
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	gc := NewGameClient(srv.URL, "wrong-key", Options{InitialBackoff: 10 * time.Millisecond})
	var lastErr error
	for ev := range gc.StreamEvents(ctx) {
		if ev.Status != nil && !ev.Status.Connected {
			lastErr = ev.Status.Err
		}
	}

	if attempts.Load() != 1 {
		t.Fatalf("expected SSE to stop after 1 unauthorized attempt, got %d", attempts.Load())
	}
	if apiErr, ok := AsAPIError(lastErr); !ok || !apiErr.IsUnauthorized() {
		t.Fatalf("expected 401 APIError on status event, got %v", lastErr)
	}
}

func TestSSEIdleTimeoutReconnects(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		if attempts.Add(1) == 1 {
			// Stall silently until client idle timeout fires.
			if flusher != nil {
				flusher.Flush()
			}
			<-r.Context().Done()
			return
		}
		_, _ = fmt.Fprint(w, "event: tick\ndata: {\"tick\":1,\"phase\":\"PLAYING\",\"leaderboard\":[]}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		<-r.Context().Done()
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	gc := NewGameClient(srv.URL, "key", Options{
		SSEIdleTimeout: 120 * time.Millisecond,
		InitialBackoff: 15 * time.Millisecond,
		MaxBackoff:     30 * time.Millisecond,
	})

	var sawIdleErr, sawTick bool
	for ev := range gc.StreamEvents(ctx) {
		if ev.Status != nil && !ev.Status.Connected && ev.Status.Err != nil && strings.Contains(ev.Status.Err.Error(), "idle timeout") {
			sawIdleErr = true
		}
		if ev.Tick != nil && ev.Tick.Tick == 1 {
			sawTick = true
			cancel()
		}
	}

	if !sawIdleErr || !sawTick {
		t.Fatalf("expected idle timeout reconnect and tick: sawIdleErr=%v sawTick=%v attempts=%d", sawIdleErr, sawTick, attempts.Load())
	}
}

func TestSSEStopsAfterMaxReconnectAttempts(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"server unavailable"}`))
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	gc := NewGameClient(srv.URL, "key", Options{
		InitialBackoff:       5 * time.Millisecond,
		MaxBackoff:           15 * time.Millisecond,
		MaxReconnectAttempts: 5,
	})

	disconnects := 0
	for ev := range gc.StreamEvents(ctx) {
		if ev.Status != nil && !ev.Status.Connected {
			disconnects++
		}
	}

	if attempts.Load() != 5 || disconnects != 5 {
		t.Fatalf("expected exactly 5 attempts and 5 disconnect events, got attempts=%d disconnects=%d", attempts.Load(), disconnects)
	}
}
