// Package proxy is the HTTP handler that forwards requests to the pool.
package proxy

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"time"

	"loadbalancer/internal/pool"
)

type ctxKey struct{}

// target is the per-attempt state carried in the request context.
type target struct {
	backend *pool.Backend
	attempt int
	orig    *http.Request // the client's request, untouched, for retries
}

type Handler struct {
	pool    *pool.Pool
	retries int
	rp      *httputil.ReverseProxy
}

// New returns a handler that retries a failed request on another backend up to retries times.
func New(p *pool.Pool, retries int) *Handler {
	h := &Handler{pool: p, retries: retries}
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
		ErrorHandler: h.handleError,
	}
	return h
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.serve(w, r, 0) }

func (h *Handler) serve(w http.ResponseWriter, r *http.Request, attempt int) {
	b := h.pool.Next()
	if b == nil {
		http.Error(w, "no healthy backend", http.StatusServiceUnavailable)
		return
	}
	b.Acquire()
	defer b.Release()
	h.rp.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, target{backend: b, attempt: attempt, orig: r})))
}

func (h *Handler) handleError(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		return // client went away: not the backend's fault, nobody to answer
	}
	t := r.Context().Value(ctxKey{}).(target)
	slog.Warn("proxy error", "backend", t.backend.URL, "attempt", t.attempt, "err", err)
	if t.backend.SetAlive(false) {
		slog.Info("backend state changed", "backend", t.backend.URL, "alive", false)
	}
	if t.attempt < h.retries && replayable(t.orig) {
		h.serve(w, t.orig, t.attempt+1)
		return
	}
	http.Error(w, "bad gateway", http.StatusBadGateway)
}

// replayable reports whether sending r again cannot duplicate a side effect or lose a body.
func replayable(r *http.Request) bool {
	idempotent := r.Method == http.MethodGet || r.Method == http.MethodHead
	return idempotent && (r.Body == nil || r.Body == http.NoBody)
}
