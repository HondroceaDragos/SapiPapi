// Package client handles all HTTP communication with the game server.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

// Client sends REST requests to the game server on behalf of one team.
type Client struct {
	baseURL string
	apiKey  string
	http    *http.Client // reuse one HTTP client for connection pooling
}

// New creates a Client for the given server URL and team API key.
func New(baseURL, apiKey string) *Client {
	return &Client{
		baseURL: baseURL,
		apiKey:  apiKey,
		http:    &http.Client{},
	}
}

// GetSuppliers fetches the full supplier list from GET /suppliers.
// Called once at startup — the supplier list never changes during a game.
func (c *Client) GetSuppliers(ctx context.Context) ([]Supplier, error) {
	var suppliers []Supplier
	if err := c.get(ctx, "/suppliers", &suppliers); err != nil {
		return nil, err
	}
	return suppliers, nil
}

// GetMyTeamName resolves the real team name for this bot's API key via GET /teams/me.
// Called once at startup so the state can match leaderboard entries by name.
func (c *Client) GetMyTeamName(ctx context.Context) (string, error) {
	me, err := c.GetMe(ctx)
	if err != nil {
		return "", err
	}
	return me.TeamName, nil
}

// GetMe fetches the team name and current balance via GET /teams/me.
func (c *Client) GetMe(ctx context.Context) (*TeamInfo, error) {
	var result TeamInfo
	if err := c.get(ctx, "/teams/me", &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// GetGameState fetches the current phase and tick via GET /game/state.
func (c *Client) GetGameState(ctx context.Context) (*GameStateInfo, error) {
	var result GameStateInfo
	if err := c.get(ctx, "/game/state", &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// PlaceBid submits a bid for the current auction round via POST /auction/bid.
func (c *Client) PlaceBid(ctx context.Context, roundId, amount int64) error {
	return c.post(ctx, "/auction/bid", BidRequest{RoundId: roundId, Amount: amount})
}

// SubmitContract submits a supplier contract via POST /contracts.
func (c *Client) SubmitContract(ctx context.Context, req ContractRequest) error {
	return c.post(ctx, "/contracts", req)
}

// SetPricing sets the shelf price for one product/quality slot via PUT /stores/{id}/pricing.
func (c *Client) SetPricing(ctx context.Context, storeId int64, req PricingRequest) error {
	return c.put(ctx, fmt.Sprintf("/stores/%d/pricing", storeId), req)
}

// --- internal helpers ---

func (c *Client) get(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-Api-Key", c.apiKey)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("GET %s: HTTP %d", path, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (c *Client) post(ctx context.Context, path string, body any) error {
	return c.sendJSON(ctx, http.MethodPost, path, body)
}

func (c *Client) put(ctx context.Context, path string, body any) error {
	return c.sendJSON(ctx, http.MethodPut, path, body)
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
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("%s %s: HTTP %d", method, path, resp.StatusCode)
	}
	return nil
}
