// Package circuit keeps one circuit breaker per key. After Threshold
// consecutive failures a key's circuit opens for Cooldown; once that passes
// the next call is let through as a probe, and its outcome closes or reopens
// the circuit. State lives in process memory.
package circuit

import (
	"sync"
	"time"
)

type State string

const (
	Closed   State = "closed"
	Open     State = "open"
	HalfOpen State = "half_open" // cooldown over, waiting for a probe's outcome
)

// Status is a snapshot of one key's circuit.
type Status[K comparable] struct {
	Key                 K
	State               State
	ConsecutiveFailures int
	OpenUntil           time.Time // zero unless the circuit has opened
	LastFailure         time.Time
}

type Breakers[K comparable] struct {
	threshold int
	cooldown  time.Duration

	mu      sync.Mutex
	entries map[K]*entry
}

type entry struct {
	failures    int
	openUntil   time.Time
	lastFailure time.Time
}

// New returns breakers that open after threshold consecutive failures and
// stay open for cooldown.
func New[K comparable](threshold int, cooldown time.Duration) *Breakers[K] {
	return &Breakers[K]{threshold: threshold, cooldown: cooldown, entries: map[K]*entry{}}
}

// Allow reports whether a call for key should go ahead: false only while its
// circuit is open.
func (b *Breakers[K]) Allow(key K, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	e, ok := b.entries[key]
	return !ok || !now.Before(e.openUntil)
}

// Record stores a call's outcome. A success closes the circuit; a failure
// that reaches the threshold, or fails a probe, opens it.
func (b *Breakers[K]) Record(key K, ok bool, now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ok {
		delete(b.entries, key) // closed with no failures, as an unknown key
		return
	}
	e := b.entries[key]
	if e == nil {
		e = &entry{}
		b.entries[key] = e
	}
	e.failures++
	e.lastFailure = now
	if e.failures >= b.threshold {
		e.openUntil = now.Add(b.cooldown)
	}
}

// Snapshot lists every key with recent failures.
func (b *Breakers[K]) Snapshot(now time.Time) []Status[K] {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]Status[K], 0, len(b.entries))
	for k, e := range b.entries {
		s := Status[K]{Key: k, State: Closed, ConsecutiveFailures: e.failures, OpenUntil: e.openUntil, LastFailure: e.lastFailure}
		switch {
		case now.Before(e.openUntil):
			s.State = Open
		case !e.openUntil.IsZero():
			s.State = HalfOpen
		}
		out = append(out, s)
	}
	return out
}
