package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"
)

const (
	defaultRequestTimeout  = 10 * time.Second
	defaultSSEIdleTimeout  = 45 * time.Second // Server sends heartbeats every 15s
	defaultMaxErrorBytes   = 64 * 1024
	defaultMaxGetRetries   = 2
	defaultMinRetryWait    = 100 * time.Millisecond
	defaultMaxRetryWait    = 5 * time.Second
	defaultInitialBackoff       = 500 * time.Millisecond
	defaultMaxBackoff           = 10 * time.Second
	defaultMaxReconnectAttempts = 5
	defaultEventBufferSize      = 64
)

// Options configures GameClient timeouts, retries, and SSE reconnect behavior.
type Options struct {
	// RequestTimeout is the timeout for individual REST requests. Defaults to 10s.
	RequestTimeout time.Duration
	// SSEIdleTimeout forces an SSE reconnect if no bytes (including heartbeats) arrive
	// within this duration. Defaults to 45s (server heartbeat interval is 15s).
	SSEIdleTimeout time.Duration
	// MaxGetRetries is the max retry count for idempotent GET requests hitting HTTP 429 or 503.
	// Defaults to 2. Set to -1 to disable automatic GET retries.
	MaxGetRetries int
	// InitialBackoff is the initial SSE reconnect delay. Defaults to 500ms.
	InitialBackoff time.Duration
	// MaxBackoff is the maximum SSE reconnect delay. Defaults to 10s.
	MaxBackoff time.Duration
	// MaxReconnectAttempts caps consecutive failed SSE attempts before closing the event channel.
	// Resets whenever a connection receives at least one event. Defaults to 5. Set to -1 for unlimited.
	MaxReconnectAttempts int
	// EventBufferSize is the buffer capacity for the SSE event channel. Defaults to 64.
	EventBufferSize int
	// HTTPClient optionally overrides the REST HTTP client (useful for tests).
	HTTPClient *http.Client
	// StreamHTTPClient optionally overrides the SSE HTTP client (useful for tests).
	StreamHTTPClient *http.Client
}

// GameClient handles all REST API calls and SSE event streaming for one team.
type GameClient struct {
	baseURL      string
	apiKey       string
	restClient   *http.Client
	streamClient *http.Client
	opts         Options
}

// NewGameClient creates a GameClient targeting baseURL with the team's X-Api-Key.
func NewGameClient(baseURL, apiKey string, opts ...Options) *GameClient {
	var cfg Options
	if len(opts) > 0 {
		cfg = opts[0]
	}
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = defaultRequestTimeout
	}
	if cfg.SSEIdleTimeout <= 0 {
		cfg.SSEIdleTimeout = defaultSSEIdleTimeout
	}
	if cfg.MaxGetRetries == 0 {
		cfg.MaxGetRetries = defaultMaxGetRetries
	} else if cfg.MaxGetRetries < 0 {
		cfg.MaxGetRetries = 0
	}
	if cfg.InitialBackoff <= 0 {
		cfg.InitialBackoff = defaultInitialBackoff
	}
	if cfg.MaxBackoff <= 0 {
		cfg.MaxBackoff = defaultMaxBackoff
	}
	if cfg.MaxReconnectAttempts == 0 {
		cfg.MaxReconnectAttempts = defaultMaxReconnectAttempts
	}
	if cfg.EventBufferSize <= 0 {
		cfg.EventBufferSize = defaultEventBufferSize
	}

	restClient := cfg.HTTPClient
	if restClient == nil {
		restClient = &http.Client{
			Timeout: cfg.RequestTimeout,
			Transport: &http.Transport{
				Proxy:                 http.ProxyFromEnvironment,
				DialContext:           (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
				MaxIdleConns:          16,
				MaxIdleConnsPerHost:   16,
				IdleConnTimeout:       90 * time.Second,
				TLSHandshakeTimeout:   5 * time.Second,
				ExpectContinueTimeout: 1 * time.Second,
			},
		}
	}

	streamClient := cfg.StreamHTTPClient
	if streamClient == nil {
		// Streaming client must NOT set Timeout (which would kill long-lived SSE streams).
		streamClient = &http.Client{
			Transport: &http.Transport{
				Proxy:                 http.ProxyFromEnvironment,
				DialContext:           (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
				ResponseHeaderTimeout: 10 * time.Second,
				TLSHandshakeTimeout:   5 * time.Second,
				ForceAttemptHTTP2:     false,
			},
		}
	}

	return &GameClient{
		baseURL:      strings.TrimRight(baseURL, "/"),
		apiKey:       apiKey,
		restClient:   restClient,
		streamClient: streamClient,
		opts:         cfg,
	}
}

// BaseURL returns the normalized server base URL.
func (c *GameClient) BaseURL() string { return c.baseURL }

// --- Read Endpoints (available in all phases) ---

// GetMe calls GET /teams/me. This identifies the team as active in LOBBY (or late in AUCTION/PLAYING).
func (c *GameClient) GetMe(ctx context.Context) (*TeamInfo, error) {
	var out TeamInfo
	if err := c.get(ctx, "/teams/me", &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetGameState calls GET /game/state to retrieve phase, tick, auction settings, stores, and zones.
func (c *GameClient) GetGameState(ctx context.Context) (*GameState, error) {
	var out GameState
	if err := c.get(ctx, "/game/state", &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetStore calls GET /stores/{id} for a single store's shelf capacity, rating, and visible stock/prices.
func (c *GameClient) GetStore(ctx context.Context, storeID int64) (*StoreDetail, error) {
	var out StoreDetail
	if err := c.get(ctx, fmt.Sprintf("/stores/%d", storeID), &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetSuppliers calls GET /suppliers to inspect wholesale prices, total capacity, and used capacity.
func (c *GameClient) GetSuppliers(ctx context.Context) ([]Supplier, error) {
	var out []Supplier
	if err := c.get(ctx, "/suppliers", &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetLeaderboard calls GET /leaderboard to retrieve participating teams sorted by score.
func (c *GameClient) GetLeaderboard(ctx context.Context) ([]LeaderboardEntry, error) {
	var out []LeaderboardEntry
	if err := c.get(ctx, "/leaderboard", &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetGameMap calls GET /game/map to fetch the active map ID and optional renderer/zone geometry.
func (c *GameClient) GetGameMap(ctx context.Context) (*GameMapBundle, error) {
	var out GameMapBundle
	if err := c.get(ctx, "/game/map", &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetSupplierLinks calls GET /admin/supplier-links (succeeds only if playerSupplierAssociationsVisibility is enabled).
func (c *GameClient) GetSupplierLinks(ctx context.Context) ([]SupplierLink, error) {
	var out []SupplierLink
	if err := c.get(ctx, "/admin/supplier-links", &out); err != nil {
		return nil, err
	}
	return out, nil
}

// --- Write Endpoints ---

// SetDisplayName calls PUT /teams/me (LOBBY only) to set a human-friendly display name.
func (c *GameClient) SetDisplayName(ctx context.Context, displayName string) (*TeamInfo, error) {
	var out TeamInfo
	if err := c.doJSON(ctx, http.MethodPut, "/teams/me", DisplayNameRequest{DisplayName: displayName}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// PlaceBid calls POST /auction/bid (AUCTION only) to bid an integer amount on an open round.
func (c *GameClient) PlaceBid(ctx context.Context, roundID, amount int64) error {
	return c.doJSON(ctx, http.MethodPost, "/auction/bid", BidRequest{
		RoundID: roundID,
		Amount:  amount,
	}, nil)
}

// SubmitContract calls POST /contracts (PLAYING only) to create a prepaid supplier contract.
func (c *GameClient) SubmitContract(ctx context.Context, req ContractRequest) error {
	return c.doJSON(ctx, http.MethodPost, "/contracts", req, nil)
}

// CancelContract calls DELETE /contracts/{id} (PLAYING only) to cancel an active or queued contract.
func (c *GameClient) CancelContract(ctx context.Context, contractID int64) error {
	return c.doJSON(ctx, http.MethodDelete, fmt.Sprintf("/contracts/%d", contractID), nil, nil)
}

// SetPricing calls PUT /stores/{id}/pricing (AUCTION or PLAYING) to set a store's selling price.
func (c *GameClient) SetPricing(ctx context.Context, storeID int64, req PricingRequest) error {
	return c.doJSON(ctx, http.MethodPut, fmt.Sprintf("/stores/%d/pricing", storeID), req, nil)
}

// --- Internal HTTP Helpers ---

func (c *GameClient) get(ctx context.Context, path string, out any) error {
	maxAttempts := 1 + c.opts.MaxGetRetries
	for attempt := 0; attempt < maxAttempts; attempt++ {
		err := c.doJSON(ctx, http.MethodGet, path, nil, out)
		if err == nil {
			return nil
		}
		apiErr, ok := AsAPIError(err)
		if !ok || attempt+1 >= maxAttempts {
			return err
		}
		if apiErr.StatusCode != http.StatusTooManyRequests && apiErr.StatusCode != http.StatusServiceUnavailable {
			return err
		}
		wait := clampRetryWait(apiErr.RetryAfter)
		if err := sleepWithContext(ctx, wait); err != nil {
			return err
		}
	}
	return nil
}

func (c *GameClient) doJSON(ctx context.Context, method, path string, body any, out any) error {
	var bodyReader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("%s %s: marshal request: %w", method, path, err)
		}
		bodyReader = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return fmt.Errorf("%s %s: build request: %w", method, path, err)
	}
	req.Header.Set("X-Api-Key", c.apiKey)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	started := time.Now()
	resp, err := c.restClient.Do(req)
	elapsed := time.Since(started)
	if err != nil {
		slog.Debug("http request failed", "method", method, "path", path, "duration", elapsed.Round(time.Microsecond), "err", err)
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()

	slog.Debug("http request", "method", method, "path", path, "status", resp.StatusCode, "duration", elapsed.Round(time.Microsecond))

	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, defaultMaxErrorBytes))
		return parseAPIError(method, path, resp, raw)
	}

	if out == nil || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("%s %s: decode response: %w", method, path, err)
	}
	return nil
}

func clampRetryWait(d time.Duration) time.Duration {
	if d < defaultMinRetryWait {
		return defaultMinRetryWait
	}
	if d > defaultMaxRetryWait {
		return defaultMaxRetryWait
	}
	return d
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
