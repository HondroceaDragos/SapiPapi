package client

import (
	"context"
	"sync"
	"time"
)

type tokenBucket struct {
	rate   float64
	burst  float64
	tokens float64
	last   time.Time
}

func newTokenBucket(rate, burst float64) tokenBucket {
	return tokenBucket{
		rate:   rate,
		burst:  burst,
		tokens: burst,
		last:   time.Now(),
	}
}

func (b *tokenBucket) takeDelay(now time.Time) time.Duration {
	elapsed := now.Sub(b.last).Seconds()
	if elapsed > 0 {
		b.tokens += elapsed * b.rate
		if b.tokens > b.burst {
			b.tokens = b.burst
		}
		b.last = now
	}
	if b.tokens >= 1.0 {
		b.tokens -= 1.0
		return 0
	}
	deficit := 1.0 - b.tokens
	b.tokens = 0
	return time.Duration(deficit / b.rate * float64(time.Second))
}

// RateLimiter enforces client-side pacing below the server's request, mutation,
// and auction bid cooldown limits, and respects server-sent 429 backoffs.
type RateLimiter struct {
	mu           sync.Mutex
	requests     tokenBucket
	mutations    tokenBucket
	bidCooldown  time.Duration
	nextBidAt    time.Time
	backoffUntil time.Time
}

// NewRateLimiter creates a limiter tuned slightly below the server defaults
// (1,000 req/s, 100 writes/s, 500 ms auction bid cooldown).
func NewRateLimiter() *RateLimiter {
	return &RateLimiter{
		requests:    newTokenBucket(900, 1500),
		mutations:   newTokenBucket(90, 180),
		bidCooldown: 500 * time.Millisecond,
	}
}

// SetBidCooldown updates the auction bid cooldown (e.g., from auctionSettings.bidCooldownMs).
func (r *RateLimiter) SetBidCooldown(ms int64) {
	if ms <= 0 {
		return
	}
	r.mu.Lock()
	r.bidCooldown = time.Duration(ms) * time.Millisecond
	r.mu.Unlock()
}

// BidCooldownMs returns the configured auction bid cooldown in milliseconds.
func (r *RateLimiter) BidCooldownMs() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.bidCooldown.Milliseconds()
}

// Wait blocks until a request of the given kind is allowed, or ctx is cancelled.
func (r *RateLimiter) Wait(ctx context.Context, isMutation bool) error {
	for {
		r.mu.Lock()
		now := time.Now()
		var wait time.Duration
		if r.backoffUntil.After(now) {
			wait = r.backoffUntil.Sub(now)
		} else {
			wait = r.requests.takeDelay(now)
			if isMutation {
				if mutWait := r.mutations.takeDelay(now); mutWait > wait {
					wait = mutWait
				}
			}
		}
		r.mu.Unlock()

		if wait <= 0 {
			return nil
		}
		if err := sleepWithContext(ctx, wait); err != nil {
			return err
		}
	}
}

// ReserveBidSlot waits for the auction bid cooldown and marks a bid attempt.
// Note: the server counts even rejected attempts toward the cooldown, so
// reserving before sending prevents 429 BID_RATE_LIMITED bursts.
func (r *RateLimiter) ReserveBidSlot(ctx context.Context) error {
	for {
		r.mu.Lock()
		now := time.Now()
		var wait time.Duration
		if r.nextBidAt.After(now) {
			wait = r.nextBidAt.Sub(now)
		} else {
			// Reserve now with a tiny 15ms safety pad for clock skew / jitter.
			r.nextBidAt = now.Add(r.bidCooldown + 15*time.Millisecond)
		}
		r.mu.Unlock()

		if wait <= 0 {
			return nil
		}
		if err := sleepWithContext(ctx, wait); err != nil {
			return err
		}
	}
}

// CanBidNow reports whether a bid slot is currently free without waiting.
func (r *RateLimiter) CanBidNow() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return !r.nextBidAt.After(time.Now())
}

// NotifyRateLimited pushes out the limiter's backoff/cooldown when the server returns 429.
func (r *RateLimiter) NotifyRateLimited(err *APIError) {
	if err == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	if err.Code == "BID_RATE_LIMITED" {
		wait := time.Duration(err.RetryAfterMs) * time.Millisecond
		if wait <= 0 {
			wait = r.bidCooldown
		}
		until := now.Add(wait + 15*time.Millisecond)
		if until.After(r.nextBidAt) {
			r.nextBidAt = until
		}
		return
	}
	wait := err.RetryAfter
	if wait <= 0 {
		wait = time.Second
	}
	until := now.Add(wait)
	if until.After(r.backoffUntil) {
		r.backoffUntil = until
	}
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
