// Package telemetry provides lightweight, thread-safe timing histograms
// for logging bot decision and I/O latencies.
package telemetry

import (
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"
)

// MetricSummary holds aggregated timing statistics for one named operation.
type MetricSummary struct {
	Name  string
	Count int64
	Total time.Duration
	Min   time.Duration
	Max   time.Duration
	Avg   time.Duration
}

type bucket struct {
	count int64
	total time.Duration
	min   time.Duration
	max   time.Duration
}

// Tracker records operation durations safely across goroutines.
type Tracker struct {
	mu      sync.Mutex
	buckets map[string]*bucket
}

// NewTracker creates an empty Tracker.
func NewTracker() *Tracker {
	return &Tracker{buckets: make(map[string]*bucket)}
}

// Record adds one timing sample for name. Safe to call on a nil Tracker (no-op).
func (t *Tracker) Record(name string, d time.Duration) {
	if t == nil {
		return
	}
	if d < 0 {
		d = 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	b, ok := t.buckets[name]
	if !ok {
		t.buckets[name] = &bucket{count: 1, total: d, min: d, max: d}
		return
	}
	b.count++
	b.total += d
	if d < b.min {
		b.min = d
	}
	if d > b.max {
		b.max = d
	}
}

// Summaries returns sorted snapshots of all recorded metrics.
func (t *Tracker) Summaries() []MetricSummary {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	names := make([]string, 0, len(t.buckets))
	for name := range t.buckets {
		names = append(names, name)
	}
	sort.Strings(names)

	out := make([]MetricSummary, 0, len(names))
	for _, name := range names {
		b := t.buckets[name]
		avg := time.Duration(0)
		if b.count > 0 {
			avg = b.total / time.Duration(b.count)
		}
		out = append(out, MetricSummary{
			Name:  name,
			Count: b.count,
			Total: b.total,
			Min:   b.min,
			Max:   b.max,
			Avg:   avg,
		})
	}
	return out
}

// LogSummary emits a structured summary of all recorded timings via slog.Info.
func (t *Tracker) LogSummary() {
	summaries := t.Summaries()
	if len(summaries) == 0 {
		return
	}
	slog.Info("timing summary (end of session)", "metrics", len(summaries))
	for _, s := range summaries {
		slog.Info("timing metric",
			"op", s.Name,
			"count", s.Count,
			"avg", FormatDuration(s.Avg),
			"min", FormatDuration(s.Min),
			"max", FormatDuration(s.Max),
			"total", FormatDuration(s.Total),
		)
	}
}

// FormatDuration formats sub-millisecond durations in µs and larger ones in ms/s cleanly.
func FormatDuration(d time.Duration) string {
	switch {
	case d < time.Millisecond:
		return fmt.Sprintf("%.1fµs", float64(d.Nanoseconds())/1000.0)
	case d < time.Second:
		return fmt.Sprintf("%.2fms", float64(d.Nanoseconds())/1e6)
	default:
		return fmt.Sprintf("%.2fs", d.Seconds())
	}
}
