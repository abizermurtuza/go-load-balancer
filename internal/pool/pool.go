// Package pool holds the backend servers and decides which one gets the next request.
package pool

import (
	"net/url"
	"sync/atomic"
)

// Backend is one upstream server. All fields are safe for concurrent use.
type Backend struct {
	URL    *url.URL
	alive  atomic.Bool
	active atomic.Int64 // in-flight requests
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

// SetAlive sets the state and reports whether it changed.
func (b *Backend) SetAlive(v bool) bool { return b.alive.Swap(v) != v }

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

// Next returns the backend for the next request, or nil if none is alive.
func (p *Pool) Next() *Backend { return p.pick(p.Backends) }
