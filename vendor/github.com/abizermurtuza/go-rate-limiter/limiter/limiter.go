// Package limiter is an in-memory GCRA rate limiter. GCRA is a token bucket stored as a
// single number per key: the theoretical arrival time (TAT) of the key's next request.
package limiter

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Rule is a sustained rate plus how many requests an idle key may send at once.
type Rule struct {
	Rate  float64 `json:"rate"`  // requests per second
	Burst int     `json:"burst"` // requests allowed back to back from an idle key
}

// Validate keeps Rate and Burst in a range where the nanosecond arithmetic cannot overflow.
func (r Rule) Validate() error {
	var errs []error
	if r.Rate < 0.001 || r.Rate > 1e6 {
		errs = append(errs, errors.New("rate must be between 0.001 and 1e6 per second"))
	}
	if r.Burst < 1 || r.Burst > 1e6 {
		errs = append(errs, errors.New("burst must be between 1 and 1e6"))
	}
	return errors.Join(errs...)
}

// Result is the decision for one request.
type Result struct {
	Allowed    bool
	Remaining  int           // requests the key may still send right now
	RetryAfter time.Duration // when denied: how long until one request would be allowed
}

// take applies GCRA for up to n tokens at once to a key whose stored TAT is tat. Both are
// nanoseconds on one monotonic clock. It grants as many as are available, at most n, and
// returns the TAT to store, which is tat unchanged when nothing is granted.
func (r Rule) take(tat, now int64, n int) (int64, int, Result) {
	interval := max(int64(float64(time.Second)/r.Rate), 1)
	window := interval * int64(r.Burst)
	base := max(tat, now)
	avail := int((now - (base - window)) / interval) // never negative: a stored TAT is at most now+window
	if avail == 0 {
		return tat, 0, Result{RetryAfter: time.Duration(base - window + interval - now)}
	}
	granted := min(n, avail)
	return base + int64(granted)*interval, granted, Result{Allowed: true, Remaining: avail - granted}
}

// Limiter holds one TAT per key. Safe for concurrent use.
type Limiter struct {
	mu    sync.Mutex
	tats  map[string]int64
	clock func() int64 // nanoseconds, monotonic
}

func New() *Limiter {
	start := time.Now()
	return &Limiter{tats: map[string]int64{}, clock: func() int64 { return int64(time.Since(start)) }}
}

// Allow decides one request for key under rule r and records it if allowed.
func (l *Limiter) Allow(key string, r Rule) Result {
	_, res := l.Take(key, r, 1)
	return res
}

// Take grants up to n tokens for key at once (n < 1 counts as 1) and reports how many it
// granted. Nothing granted means denied, with RetryAfter until one token is available.
func (l *Limiter) Take(key string, r Rule, n int) (int, Result) {
	l.mu.Lock()
	defer l.mu.Unlock()
	tat, granted, res := r.take(l.tats[key], l.clock(), max(n, 1))
	if granted > 0 {
		l.tats[key] = tat
	}
	return granted, res
}

// Len is the number of keys held.
func (l *Limiter) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.tats)
}

// Sweep deletes keys whose bucket has refilled completely: forgetting them changes no decision.
// shortcut: scans the whole map under the lock, shard the map if millions of keys make this pause noticeable
func (l *Limiter) Sweep() {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.clock()
	for k, tat := range l.tats {
		if tat <= now {
			delete(l.tats, k)
		}
	}
}

// SweepEvery calls Sweep on an interval until ctx is done.
func (l *Limiter) SweepEvery(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			l.Sweep()
		}
	}
}
