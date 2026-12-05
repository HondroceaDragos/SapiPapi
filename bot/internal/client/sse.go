package client

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	sseInitialScannerBuf = 64 * 1024
	sseMaxScannerBuf     = 4 * 1024 * 1024 // 4 MiB max line size for large maps/leaderboards
)

// StreamStatus describes an SSE connection lifecycle transition.
type StreamStatus struct {
	Connected bool
	Attempt   int
	Err       error
}

// Event is a discriminated union of SSE events and connection lifecycle updates
// emitted by GameClient.StreamEvents. Exactly one pointer field is non-nil.
type Event struct {
	Name       string
	ReceivedAt time.Time

	Tick      *TickEvent
	Auction   *AuctionEvent
	Market    *MarketEvent
	Contracts *ContractsEvent
	ZoneStats *ZoneStatsEvent
	Heartbeat *HeartbeatEvent
	Status    *StreamStatus
}

// StreamEvents opens GET /stream and delivers parsed events on the returned channel.
// It automatically reconnects with exponential backoff + jitter (honoring Retry-After
// on 429/503) and closes the channel when ctx is cancelled or authentication fails (401).
func (c *GameClient) StreamEvents(ctx context.Context) <-chan Event {
	ch := make(chan Event, c.opts.EventBufferSize)

	go func() {
		defer close(ch)

		backoff := c.opts.InitialBackoff
		attempt := 0
		consecutiveFailures := 0

		for {
			if ctx.Err() != nil {
				return
			}

			attempt++
			receivedAny, err := c.readStream(ctx, ch, attempt)
			if ctx.Err() != nil {
				return
			}

			// Emit disconnected status so callers can observe dropouts.
			if !emitEvent(ctx, ch, Event{
				Name:       "status",
				ReceivedAt: time.Now(),
				Status:     &StreamStatus{Connected: false, Attempt: attempt, Err: err},
			}) {
				return
			}

			// Do not loop on invalid credentials — avoids tripping the server's per-IP failed-auth cap.
			if apiErr, ok := AsAPIError(err); ok && apiErr.IsUnauthorized() {
				slog.Error("SSE authentication failed (401); stopping stream", "err", err)
				return
			}

			if receivedAny {
				backoff = c.opts.InitialBackoff
				consecutiveFailures = 0
			} else {
				consecutiveFailures++
				if c.opts.MaxReconnectAttempts > 0 && consecutiveFailures >= c.opts.MaxReconnectAttempts {
					slog.Error("SSE reconnect limit reached; stopping stream",
						"consecutiveFailures", consecutiveFailures,
						"maxAttempts", c.opts.MaxReconnectAttempts,
						"err", err,
					)
					return
				}
			}

			wait := computeReconnectDelay(backoff, err, c.opts.MaxBackoff)
			slog.Warn("SSE stream disconnected; reconnecting",
				"attempt", attempt,
				"wait", wait.Round(time.Millisecond),
				"err", err,
			)

			if err := sleepWithContext(ctx, wait); err != nil {
				return
			}

			backoff = minDuration(backoff*2, c.opts.MaxBackoff)
		}
	}()

	return ch
}

// readStream opens one SSE HTTP request and streams parsed events until EOF, timeout, or error.
// It returns receivedAny=true if the stream connected and delivered at least one event.
func (c *GameClient) readStream(ctx context.Context, ch chan<- Event, attempt int) (receivedAny bool, err error) {
	streamCtx, cancelStream := context.WithCancel(ctx)
	defer cancelStream()

	req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, c.baseURL+"/stream", nil)
	if err != nil {
		return false, fmt.Errorf("GET /stream: build request: %w", err)
	}
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("X-Api-Key", c.apiKey)

	resp, err := c.streamClient.Do(req)
	if err != nil {
		return false, fmt.Errorf("GET /stream: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, defaultMaxErrorBytes))
		return false, parseAPIError(http.MethodGet, "/stream", resp, raw)
	}

	slog.Info("SSE stream connected", "attempt", attempt)
	if !emitEvent(streamCtx, ch, Event{
		Name:       "status",
		ReceivedAt: time.Now(),
		Status:     &StreamStatus{Connected: true, Attempt: attempt},
	}) {
		return false, ctx.Err()
	}

	// Idle watchdog: server sends heartbeat every 15s; force-close if no data arrives within SSEIdleTimeout.
	var (
		idleMu   sync.Mutex
		timedOut bool
	)
	idleTimer := time.AfterFunc(c.opts.SSEIdleTimeout, func() {
		idleMu.Lock()
		timedOut = true
		idleMu.Unlock()
		cancelStream()
		_ = resp.Body.Close()
	})
	defer idleTimer.Stop()

	resetIdle := func() {
		idleTimer.Reset(c.opts.SSEIdleTimeout)
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, sseInitialScannerBuf), sseMaxScannerBuf)

	var (
		eventName string
		dataLines []string
	)

	dispatchFrame := func() bool {
		if len(dataLines) == 0 {
			eventName = ""
			return true
		}
		payload := strings.Join(dataLines, "\n")
		name := eventName
		eventName = ""
		dataLines = dataLines[:0]

		ev, parseErr := parseSSEEvent(name, payload)
		if parseErr != nil {
			slog.Debug("ignoring unrecognized/malformed SSE event", "event", name, "err", parseErr)
			return true
		}
		receivedAny = true
		return emitEvent(streamCtx, ch, ev)
	}

	for scanner.Scan() {
		resetIdle()
		line := strings.TrimSuffix(scanner.Text(), "\r")

		if line == "" {
			if !dispatchFrame() {
				return receivedAny, ctx.Err()
			}
			continue
		}

		// Lines starting with ':' are SSE comments; ignore them (still reset idle timer above).
		if strings.HasPrefix(line, ":") {
			continue
		}

		field, value, found := strings.Cut(line, ":")
		if !found {
			field = line
			value = ""
		} else if strings.HasPrefix(value, " ") {
			// Per SSE spec, strip a single leading space after ':'.
			value = value[1:]
		}

		switch field {
		case "event":
			eventName = strings.TrimSpace(value)
		case "data":
			dataLines = append(dataLines, value)
		}
	}

	// Flush a trailing frame if the stream closed right after a data line without a final blank line.
	if len(dataLines) > 0 && ctx.Err() == nil {
		dispatchFrame()
	}

	idleMu.Lock()
	wasIdleTimeout := timedOut
	idleMu.Unlock()

	if wasIdleTimeout && ctx.Err() == nil {
		return receivedAny, fmt.Errorf("SSE idle timeout after %s without data or heartbeat", c.opts.SSEIdleTimeout)
	}
	if scanErr := scanner.Err(); scanErr != nil {
		return receivedAny, scanErr
	}
	return receivedAny, io.EOF
}

func parseSSEEvent(name, data string) (Event, error) {
	ev := Event{
		Name:       name,
		ReceivedAt: time.Now(),
	}
	switch name {
	case "tick":
		var payload TickEvent
		if err := json.Unmarshal([]byte(data), &payload); err != nil {
			return Event{}, err
		}
		ev.Tick = &payload
		return ev, nil
	case "auction":
		var payload AuctionEvent
		if err := json.Unmarshal([]byte(data), &payload); err != nil {
			return Event{}, err
		}
		ev.Auction = &payload
		return ev, nil
	case "market":
		var payload MarketEvent
		if err := json.Unmarshal([]byte(data), &payload); err != nil {
			return Event{}, err
		}
		ev.Market = &payload
		return ev, nil
	case "contracts":
		var payload ContractsEvent
		if err := json.Unmarshal([]byte(data), &payload); err != nil {
			return Event{}, err
		}
		ev.Contracts = &payload
		return ev, nil
	case "zone-stats":
		var payload ZoneStatsEvent
		if err := json.Unmarshal([]byte(data), &payload); err != nil {
			return Event{}, err
		}
		ev.ZoneStats = &payload
		return ev, nil
	case "heartbeat":
		ev.Heartbeat = &HeartbeatEvent{}
		return ev, nil
	default:
		return Event{}, fmt.Errorf("unknown SSE event %q", name)
	}
}

func emitEvent(ctx context.Context, ch chan<- Event, ev Event) bool {
	select {
	case ch <- ev:
		return true
	case <-ctx.Done():
		return false
	}
}

func computeReconnectDelay(backoff time.Duration, err error, maxBackoff time.Duration) time.Duration {
	delay := backoff
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.RetryAfter > delay {
		delay = apiErr.RetryAfter
	}
	if delay > maxBackoff && (apiErr == nil || apiErr.RetryAfter == 0) {
		delay = maxBackoff
	}
	// Add up to +25% jitter to prevent thundering-herd reconnects across bots.
	if delay > 0 {
		jitter := time.Duration(rand.Int64N(int64(delay/4) + 1))
		delay += jitter
	}
	return delay
}

func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}
