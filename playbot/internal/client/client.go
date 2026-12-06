// Package client handles all HTTP communication with the game server.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Client sends REST requests to the game server on behalf of one team.
type Client struct {
	baseURL       string
	apiKey        string
	restHTTP      *http.Client
	sseHTTP       *http.Client
	limiter       *RateLimiter
	clockOffsetMs atomic.Int64 // serverEpochMs - localEpochMs
	rttMs         atomic.Int64 // smoothed RTT in milliseconds
	rttJitterMs   atomic.Int64 // estimated one-sided RTT jitter (p95 - median) in milliseconds
	hasClockSync  atomic.Bool
}

// New creates a Client for the given server URL and team API key.
func New(baseURL, apiKey string) *Client {
	transport := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   5 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:        16,
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     90 * time.Second,
	}
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  apiKey,
		restHTTP: &http.Client{
			Timeout:   10 * time.Second,
			Transport: transport,
		},
		sseHTTP: &http.Client{
			// No overall timeout for long-lived SSE stream.
			Transport: transport,
		},
		limiter: NewRateLimiter(),
	}
}

// Limiter returns the client's rate limiter.
func (c *Client) Limiter() *RateLimiter {
	return c.limiter
}

// ClockOffsetMs returns the estimated (serverEpochMs - localEpochMs) offset.
func (c *Client) ClockOffsetMs() int64 {
	return c.clockOffsetMs.Load()
}

// ServerNowMs returns the current estimated server epoch time in milliseconds.
func (c *Client) ServerNowMs() int64 {
	return time.Now().UnixMilli() + c.clockOffsetMs.Load()
}

// RTTMs returns the smoothed HTTP round-trip time in milliseconds (default 25ms).
func (c *Client) RTTMs() int64 {
	v := c.rttMs.Load()
	if v <= 0 {
		return 25
	}
	return v
}

// RTTJitterMs returns the estimated RTT jitter (p95 - median) in milliseconds.
func (c *Client) RTTJitterMs() int64 {
	v := c.rttJitterMs.Load()
	if v < 0 {
		return 0
	}
	return v
}

// ProbeRTT sends a small number of lightweight GET /teams/me probes (respecting
// rate limits) to warm the keep-alive connection and measure median RTT + jitter
// before auctions start.
func (c *Client) ProbeRTT(ctx context.Context, samples int) (medianMs, jitterMs int64) {
	if samples <= 0 {
		samples = 6
	}
	rtts := make([]int64, 0, samples)
	for i := 0; i < samples; i++ {
		if ctx.Err() != nil {
			break
		}
		t0 := time.Now()
		var info TeamInfo
		if err := c.get(ctx, "/teams/me", &info); err != nil {
			// Respect rate limits / transient errors without hammering.
			break
		}
		rtts = append(rtts, time.Since(t0).Milliseconds())
		if i+1 < samples {
			if err := sleepWithContext(ctx, 100*time.Millisecond); err != nil {
				break
			}
		}
	}
	if len(rtts) == 0 {
		return c.RTTMs(), c.RTTJitterMs()
	}
	sort.Slice(rtts, func(i, j int) bool { return rtts[i] < rtts[j] })
	medianMs = rtts[len(rtts)/2]
	p95Idx := (len(rtts)*95 + 99) / 100 - 1
	if p95Idx < 0 {
		p95Idx = 0
	}
	if p95Idx >= len(rtts) {
		p95Idx = len(rtts) - 1
	}
	jitterMs = rtts[p95Idx] - medianMs
	if jitterMs < 0 {
		jitterMs = 0
	}
	if jitterMs > 250 {
		jitterMs = 250
	}
	c.rttMs.Store(medianMs)
	c.rttJitterMs.Store(jitterMs)
	return medianMs, jitterMs
}

// ObserveRoundOpen refines clock offset when a new sequential auction round opens.
// EndsAtEpochMs == serverOpenMs + roundDurationSec*1000; we add estimated one-way
// SSE propagation latency (RTT/2) so serverNow isn't underestimated on WAN.
func (c *Client) ObserveRoundOpen(endsAtEpochMs int64, roundDurationSec int) {
	if endsAtEpochMs <= 0 || roundDurationSec <= 0 {
		return
	}
	oneWayMs := c.RTTMs() / 2
	estServerNow := endsAtEpochMs - int64(roundDurationSec)*1000 + oneWayMs
	localNow := time.Now().UnixMilli()
	offset := estServerNow - localNow
	// Only accept plausible offsets (within 30 seconds) or when first syncing.
	if !c.hasClockSync.Load() {
		c.clockOffsetMs.Store(offset)
		c.hasClockSync.Store(true)
		return
	}
	prev := c.clockOffsetMs.Load()
	// Smooth gently so a late SSE arrival doesn't drag clock offset backward.
	if offset > prev-500 && offset < prev+500 {
		c.clockOffsetMs.Store((prev*3 + offset) / 4)
	}
}

// GetSuppliers fetches the full supplier list from GET /suppliers.
func (c *Client) GetSuppliers(ctx context.Context) ([]Supplier, error) {
	var suppliers []Supplier
	if err := c.get(ctx, "/suppliers", &suppliers); err != nil {
		return nil, err
	}
	return suppliers, nil
}

// GetMyTeamName resolves the real team name for this bot's API key via GET /teams/me.
func (c *Client) GetMyTeamName(ctx context.Context) (string, error) {
	me, err := c.GetMe(ctx)
	if err != nil {
		return "", err
	}
	return me.TeamName, nil
}

// GetMe fetches the team name, display name, and current balance via GET /teams/me.
func (c *Client) GetMe(ctx context.Context) (*TeamInfo, error) {
	var result TeamInfo
	if err := c.get(ctx, "/teams/me", &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// GetGameState fetches the current phase, tick, auction settings, stores, and zones via GET /game/state.
func (c *Client) GetGameState(ctx context.Context) (*GameStateInfo, error) {
	var result GameStateInfo
	if err := c.get(ctx, "/game/state", &result); err != nil {
		return nil, err
	}
	if result.AuctionSettings != nil && result.AuctionSettings.BidCooldownMs > 0 {
		c.limiter.SetBidCooldown(result.AuctionSettings.BidCooldownMs)
	}
	return &result, nil
}

// GetStore fetches detailed store info (including shelfCapacity) via GET /stores/{id}.
func (c *Client) GetStore(ctx context.Context, storeId int64) (*StoreDetail, error) {
	var result StoreDetail
	if err := c.get(ctx, fmt.Sprintf("/stores/%d", storeId), &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// GetLeaderboard fetches the current rankings via GET /leaderboard.
func (c *Client) GetLeaderboard(ctx context.Context) ([]LeaderboardEntry, error) {
	var result []LeaderboardEntry
	if err := c.get(ctx, "/leaderboard", &result); err != nil {
		return nil, err
	}
	return result, nil
}

// PlaceBid submits a bid for the given auction round via POST /auction/bid.
// Respects the auction bid cooldown before sending.
func (c *Client) PlaceBid(ctx context.Context, roundId, amount int64) error {
	if err := c.limiter.ReserveBidSlot(ctx); err != nil {
		return err
	}
	return c.post(ctx, "/auction/bid", BidRequest{RoundId: roundId, Amount: amount})
}

// SubmitContract submits a supplier contract via POST /contracts.
func (c *Client) SubmitContract(ctx context.Context, req ContractRequest) error {
	return c.post(ctx, "/contracts", req)
}

// CancelContract cancels an existing QUEUED or ACTIVE contract via DELETE /contracts/{id}.
func (c *Client) CancelContract(ctx context.Context, contractId int64) error {
	return c.doJSON(ctx, http.MethodDelete, fmt.Sprintf("/contracts/%d", contractId), nil, nil)
}

// SetPricing sets the shelf price for one product/quality slot via PUT /stores/{id}/pricing.
func (c *Client) SetPricing(ctx context.Context, storeId int64, req PricingRequest) error {
	return c.put(ctx, fmt.Sprintf("/stores/%d/pricing", storeId), req)
}

// --- internal helpers ---

func (c *Client) get(ctx context.Context, path string, out any) error {
	return c.doJSON(ctx, http.MethodGet, path, nil, out)
}

func (c *Client) post(ctx context.Context, path string, body any) error {
	return c.doJSON(ctx, http.MethodPost, path, body, nil)
}

func (c *Client) put(ctx context.Context, path string, body any) error {
	return c.doJSON(ctx, http.MethodPut, path, body, nil)
}

func (c *Client) doJSON(ctx context.Context, method, path string, body any, out any) error {
	isMutation := method != http.MethodGet && method != http.MethodHead
	var payload []byte
	if body != nil {
		var err error
		payload, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}

	const maxAttempts = 2
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err := c.limiter.Wait(ctx, isMutation); err != nil {
			return err
		}

		var bodyReader io.Reader
		if payload != nil {
			bodyReader = bytes.NewReader(payload)
		}
		req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
		if err != nil {
			return err
		}
		req.Header.Set("X-Api-Key", c.apiKey)
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}

		t0 := time.Now()
		resp, err := c.restHTTP.Do(req)
		if err != nil {
			return err
		}
		rtt := time.Since(t0).Milliseconds()
		if rtt >= 0 {
			prev := c.rttMs.Load()
			if prev <= 0 {
				c.rttMs.Store(rtt)
			} else {
				c.rttMs.Store((prev*3 + rtt) / 4)
			}
		}
		if dateStr := resp.Header.Get("Date"); dateStr != "" {
			if serverTime, parseErr := http.ParseTime(dateStr); parseErr == nil {
				// Date header has 1s granularity (+500ms midpoint estimate).
				estOffset := serverTime.UnixMilli() + 500 - time.Now().UnixMilli()
				if !c.hasClockSync.Load() {
					c.clockOffsetMs.Store(estOffset)
				}
			}
		}

		if resp.StatusCode >= 400 {
			apiErr := parseAPIError(method, path, resp)
			resp.Body.Close()
			if resp.StatusCode == http.StatusTooManyRequests {
				c.limiter.NotifyRateLimited(apiErr)
				// Retry transient global/mutation request limit once after backoff;
				// surface BID_RATE_LIMITED and CONTRACT_LIMIT directly to caller.
				if apiErr.Code != "BID_RATE_LIMITED" && apiErr.Code != "CONTRACT_LIMIT" && attempt+1 < maxAttempts {
					continue
				}
			}
			return apiErr
		}

		if out != nil {
			err = json.NewDecoder(resp.Body).Decode(out)
		}
		resp.Body.Close()
		return err
	}
	return nil
}

func parseAPIError(method, path string, resp *http.Response) *APIError {
	apiErr := &APIError{
		Method:      method,
		Path:        path,
		StatusCode:  resp.StatusCode,
		LimitBudget: resp.Header.Get("X-Limit-Budget"),
	}
	if ra := resp.Header.Get("Retry-After"); ra != "" {
		if secs, err := strconv.Atoi(strings.TrimSpace(ra)); err == nil && secs > 0 {
			apiErr.RetryAfter = time.Duration(secs) * time.Second
		}
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if len(raw) > 0 {
		var body struct {
			Code         string            `json:"code"`
			Error        string            `json:"error"`
			RetryAfterMs int64             `json:"retryAfterMs"`
			Errors       map[string]string `json:"errors"`
		}
		if json.Unmarshal(raw, &body) == nil {
			apiErr.Code = body.Code
			apiErr.Message = body.Error
			apiErr.RetryAfterMs = body.RetryAfterMs
			apiErr.FieldErrors = body.Errors
		} else {
			apiErr.Message = strings.TrimSpace(string(raw))
		}
	}
	return apiErr
}

// AsAPIError extracts *APIError from err if present.
func AsAPIError(err error) (*APIError, bool) {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr, true
	}
	return nil, false
}
