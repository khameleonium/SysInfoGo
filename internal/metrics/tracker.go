// Package metrics turns monotonic byte counters (network, disk I/O) into rates.
//
// One implementation, one set of units, shared by the watch, TUI and web
// front-ends so a given counter reads the same everywhere:
//
//   - network speeds are megabits per second (decimal, 10^6) — the "Mbps" convention
//   - disk throughput is megabytes per second (decimal, 10^6)
package metrics

import (
	"strings"
	"sync"
	"time"
)

const (
	bitsPerByte = 8
	unitMega    = 1e6
)

type sample struct {
	value uint64
	at    time.Time
}

// Tracker records the previous value of each named counter and derives a rate
// on the next sample. It is safe for concurrent use.
type Tracker struct {
	mu   sync.Mutex
	prev map[string]sample
}

func NewTracker() *Tracker {
	return &Tracker{prev: make(map[string]sample)}
}

// perSec returns the change in units per second for key since its previous
// sample. It returns 0 on the first sample, on a counter reset (value went
// backwards, e.g. interface re-created), or if no real time has elapsed.
func (t *Tracker) perSec(key string, value uint64, now time.Time) float64 {
	t.mu.Lock()
	prev, ok := t.prev[key]
	t.prev[key] = sample{value: value, at: now}
	t.mu.Unlock()

	if !ok || value < prev.value {
		return 0
	}
	elapsed := now.Sub(prev.at).Seconds()
	if elapsed <= 0 {
		return 0
	}
	return float64(value-prev.value) / elapsed
}

// Mbps returns the throughput of a byte counter in megabits per second.
func (t *Tracker) Mbps(key string, bytes uint64, now time.Time) float64 {
	return t.perSec(key, bytes, now) * bitsPerByte / unitMega
}

// MBps returns the throughput of a byte counter in megabytes per second.
func (t *Tracker) MBps(key string, bytes uint64, now time.Time) float64 {
	return t.perSec(key, bytes, now) / unitMega
}

// Forget drops any keys not present in keep, so counters for interfaces or
// disks that have gone away stop consuming memory.
func (t *Tracker) Forget(keep map[string]struct{}) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for k := range t.prev {
		if _, ok := keep[k]; !ok {
			delete(t.prev, k)
		}
	}
}

// ForgetPrefix drops keys starting with prefix that are not present in keep,
// allowing independent subsystems (e.g. "net:" and "disk:") to share a Tracker
// without wiping each other's samples.
func (t *Tracker) ForgetPrefix(prefix string, keep map[string]struct{}) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for k := range t.prev {
		if strings.HasPrefix(k, prefix) {
			if _, ok := keep[k]; !ok {
				delete(t.prev, k)
			}
		}
	}
}
