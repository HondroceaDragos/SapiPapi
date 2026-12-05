package telemetry

import (
	"testing"
	"time"
)

func TestTrackerAggregatesAndFormats(t *testing.T) {
	// Nil receiver must be a safe no-op.
	var nilTracker *Tracker
	nilTracker.Record("ignored", time.Millisecond)
	if got := nilTracker.Summaries(); len(got) != 0 {
		t.Fatalf("expected nil tracker summaries to be empty, got %+v", got)
	}

	tr := NewTracker()
	tr.Record("bid_decision", 200*time.Microsecond)
	tr.Record("bid_decision", 600*time.Microsecond)
	tr.Record("bid_decision", 400*time.Microsecond)
	tr.Record("map_load", 15*time.Millisecond)

	sums := tr.Summaries()
	if len(sums) != 2 {
		t.Fatalf("expected 2 metrics, got %d", len(sums))
	}
	if sums[0].Name != "bid_decision" || sums[0].Count != 3 ||
		sums[0].Min != 200*time.Microsecond || sums[0].Max != 600*time.Microsecond ||
		sums[0].Avg != 400*time.Microsecond {
		t.Fatalf("unexpected bid_decision summary: %+v", sums[0])
	}
	if sums[1].Name != "map_load" || sums[1].Count != 1 || sums[1].Total != 15*time.Millisecond {
		t.Fatalf("unexpected map_load summary: %+v", sums[1])
	}

	if got := FormatDuration(250 * time.Microsecond); got != "250.0µs" {
		t.Fatalf("FormatDuration(250us) = %q", got)
	}
	if got := FormatDuration(12500 * time.Microsecond); got != "12.50ms" {
		t.Fatalf("FormatDuration(12.5ms) = %q", got)
	}
	if got := FormatDuration(1500 * time.Millisecond); got != "1.50s" {
		t.Fatalf("FormatDuration(1.5s) = %q", got)
	}
}
