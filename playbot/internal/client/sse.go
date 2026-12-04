package client

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// Event is a discriminated union of all possible SSE event types.
// Connected is true when an SSE connection (or reconnect) has been established.
type Event struct {
	Connected bool
	Tick      *TickEvent
	Auction   *AuctionEvent
	Market    *MarketEvent
	Contracts *ContractsEvent
	ZoneStats *ZoneStatsEvent
}

// StreamEvents opens GET /stream and sends parsed events to the returned channel.
// It reconnects automatically with exponential backoff if the connection drops.
// The channel is closed when ctx is cancelled.
func (c *Client) StreamEvents(ctx context.Context) <-chan Event {
	ch := make(chan Event, 256)

	go func() {
		defer close(ch)

		backoff := 500 * time.Millisecond
		const maxBackoff = 15 * time.Second
		var lastOpen time.Time

		for {
			select {
			case <-ctx.Done():
				return
			default:
			}

			// Honor the server's 12 reconnects/min allowance (~5s steady-state spacing)
			// when reconnecting repeatedly after short-lived connections.
			if !lastOpen.IsZero() {
				sinceLast := time.Since(lastOpen)
				if sinceLast < 5200*time.Millisecond && backoff < 5200*time.Millisecond {
					backoff = 5200 * time.Millisecond
				}
			}
			lastOpen = time.Now()

			connStart := time.Now()
			err := c.readStream(ctx, ch)
			if ctx.Err() != nil {
				return
			}

			// If the stream stayed healthy for >= 30s, reset backoff.
			if time.Since(connStart) >= 30*time.Second {
				backoff = 500 * time.Millisecond
			}
			if apiErr, ok := AsAPIError(err); ok && apiErr.StatusCode == http.StatusTooManyRequests {
				wait := apiErr.RetryAfter
				if wait < 5*time.Second {
					wait = 5 * time.Second
				}
				backoff = wait
			}

			slog.Warn("SSE stream disconnected, reconnecting", "err", err, "backoff", backoff)
			if sleepErr := sleepWithContext(ctx, backoff); sleepErr != nil {
				return
			}

			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
		}
	}()

	return ch
}

// readStream opens one SSE connection and reads events until EOF or error.
func (c *Client) readStream(ctx context.Context, ch chan<- Event) error {
	url := fmt.Sprintf("%s/stream", c.baseURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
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
		apiErr := parseAPIError(http.MethodGet, "/stream", resp)
		return apiErr
	}

	slog.Info("SSE stream connected")
	select {
	case ch <- Event{Connected: true}:
	case <-ctx.Done():
		return ctx.Err()
	}

	var eventName string
	var dataLines []string
	scanner := bufio.NewScanner(resp.Body)
	// Support large payloads (many zones/stores/teams) up to 4 MiB.
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	flushEvent := func() {
		if len(dataLines) == 0 {
			eventName = ""
			return
		}
		data := strings.Join(dataLines, "\n")
		name := eventName
		eventName = ""
		dataLines = nil

		if name == "heartbeat" {
			return
		}
		ev, parseErr := parseEvent(name, data)
		if parseErr != nil {
			slog.Debug("failed to parse SSE event", "name", name, "err", parseErr)
			return
		}
		select {
		case ch <- ev:
		case <-ctx.Done():
		}
	}

	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			flushEvent()
			continue
		}
		if strings.HasPrefix(line, ":") {
			// SSE comment
			continue
		}
		if strings.HasPrefix(line, "event:") {
			eventName = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			continue
		}
		if strings.HasPrefix(line, "data:") {
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	flushEvent()

	if err := scanner.Err(); err != nil {
		return err
	}
	return fmt.Errorf("stream closed by server (EOF)")
}

// parseEvent decodes a raw SSE data string into a typed Event.
func parseEvent(name, data string) (Event, error) {
	switch name {
	case "tick":
		var e TickEvent
		return Event{Tick: &e}, json.Unmarshal([]byte(data), &e)
	case "auction":
		var e AuctionEvent
		return Event{Auction: &e}, json.Unmarshal([]byte(data), &e)
	case "market":
		var e MarketEvent
		return Event{Market: &e}, json.Unmarshal([]byte(data), &e)
	case "contracts":
		var e ContractsEvent
		return Event{Contracts: &e}, json.Unmarshal([]byte(data), &e)
	case "zone-stats":
		var e ZoneStatsEvent
		return Event{ZoneStats: &e}, json.Unmarshal([]byte(data), &e)
	default:
		return Event{}, fmt.Errorf("unknown event: %q", name)
	}
}
