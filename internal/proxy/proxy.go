// Package proxy is the HTTP handler that forwards requests to the pool.
package proxy

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"slices"
	"sync/atomic"
	"time"

	"loadbalancer/internal/pool"
)

type ctxKey struct{}

// maxFails is how many failed requests in a row mark a backend dead before its health check does.
// shortcut: hardcoded, move to config if different backends need different tolerances
const maxFails = 3

// target is the per-attempt state carried in the request context.
type target struct {
	backend *pool.Backend
	rt      *routing        // the config snapshot this request uses for every attempt
	tried   []*pool.Backend // backends that already failed this request
	orig    *http.Request   // the client's request, untouched, for retries
	start   time.Time       // when this attempt was sent
}

// routing is the part of the config that a reload swaps.
type routing struct {
	pool    *pool.Pool
	retries int
}

type Handler struct {
	rt atomic.Pointer[routing]
	rp *httputil.ReverseProxy

	// for metrics
	retries    atomic.Uint64
	badGateway atomic.Uint64 // 502s the balancer sent because no backend answered
	noBackend  atomic.Uint64 // 503s the balancer sent because none was alive
}

// New returns a handler that retries a failed request on another backend up to retries times.
func New(p *pool.Pool, retries int) *Handler {
	h := &Handler{}
	h.Update(p, retries)
	h.rp = &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(pr.In.Context().Value(ctxKey{}).(target).backend.URL)
			pr.SetXForwarded()
		},
		Transport: &http.Transport{
			DialContext:         (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			TLSHandshakeTimeout: 5 * time.Second,
			// shortcut: hardcoded, move to config if backends legitimately take longer
			ResponseHeaderTimeout: 30 * time.Second,
			IdleConnTimeout:       90 * time.Second,
			MaxIdleConns:          100,
			MaxIdleConnsPerHost:   32,
			ForceAttemptHTTP2:     true,
		},
		ModifyResponse: func(resp *http.Response) error {
			t := resp.Request.Context().Value(ctxKey{}).(target)
			t.backend.RecordResponse(resp.StatusCode, time.Since(t.start))
			return nil
		},
		ErrorHandler: h.handleError,
	}
	return h
}

// Update swaps in a new pool and retry count. Requests already running finish with the old ones.
func (h *Handler) Update(p *pool.Pool, retries int) {
	h.rt.Store(&routing{pool: p, retries: retries})
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.serve(w, r, h.rt.Load(), nil) }

func (h *Handler) serve(w http.ResponseWriter, r *http.Request, rt *routing, tried []*pool.Backend) {
	b := rt.pool.Next(tried...)
	if b == nil {
		if len(tried) > 0 {
			h.badGateway.Add(1)
			http.Error(w, "bad gateway", http.StatusBadGateway) // every candidate failed
		} else {
			h.noBackend.Add(1)
			http.Error(w, "no healthy backend", http.StatusServiceUnavailable)
		}
		return
	}
	b.Acquire()
	defer b.Release()
	h.rp.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, target{backend: b, rt: rt, tried: tried, orig: r, start: time.Now()})))
}

func (h *Handler) handleError(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		return // client went away: not the backend's fault, nobody to answer
	}
	t := r.Context().Value(ctxKey{}).(target)
	slog.Warn("proxy error", "backend", t.backend.URL, "attempt", len(t.tried), "err", err)
	if t.backend.RecordFailure(maxFails) {
		slog.Info("backend state changed", "backend", t.backend.URL, "alive", false)
	}
	if len(t.tried) < t.rt.retries && replayable(t.orig) {
		h.retries.Add(1)
		h.serve(w, t.orig, t.rt, append(slices.Clip(t.tried), t.backend))
		return
	}
	h.badGateway.Add(1)
	http.Error(w, "bad gateway", http.StatusBadGateway)
}

// replayable reports whether sending r again cannot duplicate a side effect or lose a body.
func replayable(r *http.Request) bool {
	idempotent := r.Method == http.MethodGet || r.Method == http.MethodHead
	return idempotent && (r.Body == nil || r.Body == http.NoBody)
}
