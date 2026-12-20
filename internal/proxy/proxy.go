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
}

type Handler struct {
	pool *pool.Pool
	rp   *httputil.ReverseProxy
}

func New(p *pool.Pool) *Handler {
	h := &Handler{pool: p}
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

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b := h.pool.Next()
	if b == nil {
		http.Error(w, "no healthy backend", http.StatusServiceUnavailable)
		return
	}
	b.Acquire()
	defer b.Release()
	h.rp.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, target{backend: b})))
}

func (h *Handler) handleError(w http.ResponseWriter, r *http.Request, err error) {
	t := r.Context().Value(ctxKey{}).(target)
	slog.Warn("proxy error", "backend", t.backend.URL, "err", err)
	http.Error(w, "bad gateway", http.StatusBadGateway)
}
