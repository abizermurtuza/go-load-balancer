// Package pool holds the backend servers and decides which one gets the next request.
package pool

import (
	"net/url"
	"slices"
	"sync/atomic"
	"time"
)

// Backend is one upstream server. All fields are safe for concurrent use.
type Backend struct {
	URL    *url.URL
	alive  atomic.Bool
	active atomic.Int64 // in-flight requests
	fails  atomic.Int32 // consecutive failed requests since the last success

	// for metrics
	Latency   Histogram        // time until the backend's response headers
	responses [5]atomic.Uint64 // by status class: 1xx..5xx
	errors    atomic.Uint64    // requests that got no response: refused, reset, timed out
}

// NewBackend returns a backend that starts out alive.
func NewBackend(u *url.URL) *Backend {
	b := &Backend{URL: u}
	b.alive.Store(true)
	return b
}

func (b *Backend) Alive() bool   { return b.alive.Load() }
func (b *Backend) Active() int64 { return b.active.Load() }
func (b *Backend) Acquire()      { b.active.Add(1) }
func (b *Backend) Release()      { b.active.Add(-1) }

// SetAlive sets the state and reports whether it changed. Marking a backend alive
// clears its failure count, so a recovered backend gets a fresh threshold.
func (b *Backend) SetAlive(v bool) bool {
	if v {
		b.fails.Store(0)
	}
	return b.alive.Swap(v) != v
}

// RecordFailure counts one failed request. On the threshold-th failure in a row the
// backend is marked dead, and RecordFailure reports whether that just happened.
func (b *Backend) RecordFailure(threshold int32) bool {
	b.errors.Add(1)
	if b.fails.Add(1) < threshold {
		return false
	}
	return b.SetAlive(false)
}

// RecordResponse counts a response that took d to arrive and resets the consecutive
// failure count: any response, even a 500, means the backend is reachable.
func (b *Backend) RecordResponse(code int, d time.Duration) {
	b.fails.Store(0)
	if c := code/100 - 1; c >= 0 && c < len(b.responses) {
		b.responses[c].Add(1)
	}
	b.Latency.Observe(d)
}

// Responses returns how many responses arrived per status class, 1xx first.
func (b *Backend) Responses() (byClass [5]uint64) {
	for i := range b.responses {
		byClass[i] = b.responses[i].Load()
	}
	return byClass
}

// Errors returns how many requests got no response at all.
func (b *Backend) Errors() uint64 { return b.errors.Load() }

// Picker chooses an alive backend, or returns nil if there is none.
type Picker func(backends []*Backend) *Backend

// Pool is a fixed set of backends plus the strategy that picks between them.
type Pool struct {
	Backends []*Backend
	pick     Picker
}

func New(backends []*Backend, pick Picker) *Pool {
	return &Pool{Backends: backends, pick: pick}
}

// Next returns the backend for the next request, skipping any in exclude,
// or nil if no other backend is alive.
func (p *Pool) Next(exclude ...*Backend) *Backend {
	if len(exclude) == 0 {
		return p.pick(p.Backends)
	}
	bs := make([]*Backend, 0, len(p.Backends))
	for _, b := range p.Backends {
		if !slices.Contains(exclude, b) {
			bs = append(bs, b)
		}
	}
	return p.pick(bs)
}
