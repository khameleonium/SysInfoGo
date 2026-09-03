package metrics

import (
	"math"
	"testing"
	"time"
)

func approx(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func TestTrackerFirstSampleIsZero(t *testing.T) {
	tr := NewTracker()
	if got := tr.Mbps("x", 1000, time.Unix(0, 0)); got != 0 {
		t.Fatalf("first sample: got %v, want 0", got)
	}
}

func TestTrackerMbps(t *testing.T) {
	tr := NewTracker()
	t0 := time.Unix(0, 0)
	tr.Mbps("eth0", 0, t0)
	// 1_000_000 bytes over 1s = 8 Mbit / 1s = 8 Mbps
	got := tr.Mbps("eth0", 1_000_000, t0.Add(time.Second))
	if !approx(got, 8) {
		t.Fatalf("Mbps: got %v, want 8", got)
	}
}

func TestTrackerMBps(t *testing.T) {
	tr := NewTracker()
	t0 := time.Unix(0, 0)
	tr.MBps("disk", 0, t0)
	// 5_000_000 bytes over 2s = 2.5 MB/s
	got := tr.MBps("disk", 5_000_000, t0.Add(2*time.Second))
	if !approx(got, 2.5) {
		t.Fatalf("MBps: got %v, want 2.5", got)
	}
}

func TestTrackerCounterResetYieldsZero(t *testing.T) {
	tr := NewTracker()
	t0 := time.Unix(0, 0)
	tr.Mbps("if", 1_000_000, t0)
	if got := tr.Mbps("if", 10, t0.Add(time.Second)); got != 0 {
		t.Fatalf("counter reset: got %v, want 0", got)
	}
}

func TestTrackerForget(t *testing.T) {
	tr := NewTracker()
	now := time.Unix(0, 0)
	tr.Mbps("a", 1, now)
	tr.Mbps("b", 1, now)
	tr.Forget(map[string]struct{}{"a": {}})
	// "b" was dropped, so its next sample is treated as first -> 0
	if got := tr.Mbps("b", 1_000_000, now.Add(time.Second)); got != 0 {
		t.Fatalf("forgotten key: got %v, want 0", got)
	}
	// "a" retained
	if got := tr.Mbps("a", 1_000_001, now.Add(time.Second)); got == 0 {
		t.Fatal("retained key should produce a non-zero rate")
	}
}
