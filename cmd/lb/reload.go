package main

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"reflect"
	"time"

	"loadbalancer/internal/pool"
	"loadbalancer/internal/proxy"
)

// balancer owns what a config reload replaces. Only one goroutine calls apply at a time.
type balancer struct {
	handler    *proxy.Handler
	backends   map[string]*pool.Backend // by URL, so a reload keeps their state
	stopHealth context.CancelFunc
}

// apply builds a pool from cfg and swaps it in. A backend whose URL was already in use is
// reused, so its health state and in-flight count carry over; health checks restart.
func (b *balancer) apply(ctx context.Context, cfg *config) {
	next := make(map[string]*pool.Backend, len(cfg.urls))
	list := make([]*pool.Backend, 0, len(cfg.urls))
	for _, u := range cfg.urls {
		be := b.backends[u.String()]
		if be == nil {
			be = pool.NewBackend(u)
		}
		next[u.String()] = be
		list = append(list, be)
	}
	pick := pool.LeastConn
	if cfg.Algorithm == "round-robin" {
		pick = pool.RoundRobin()
	}
	p := pool.New(list, pick)

	if b.stopHealth != nil {
		b.stopHealth()
	}
	hctx, cancel := context.WithCancel(ctx)
	go p.HealthCheck(hctx, cfg.Health.Path, time.Duration(cfg.Health.Interval), time.Duration(cfg.Health.Timeout))

	if b.handler == nil {
		b.handler = proxy.New(p, cfg.Retries)
	} else {
		b.handler.Update(p, cfg.Retries)
	}
	b.backends, b.stopHealth = next, cancel
}

// watchConfig polls path and applies the config whenever the file's contents change.
// An invalid edit is logged and ignored, so the balancer keeps running on the last good config.
// Polling instead of SIGHUP works the same on Windows, Linux and in containers.
// first is the config the process started with, for the settings that need a restart.
func (b *balancer) watchConfig(ctx context.Context, path string, last []byte, every time.Duration, first *config) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		data, err := os.ReadFile(path)
		if err != nil || bytes.Equal(data, last) {
			continue // unreadable mid-save or unchanged: try again next tick
		}
		last = data
		cfg, err := parseConfig(data)
		if err != nil {
			slog.Error("config reload rejected, keeping the current config", "err", err)
			continue
		}
		if cfg.Listen != first.Listen {
			slog.Warn("changing the listen address needs a restart", "current", first.Listen, "new", cfg.Listen)
		}
		// shortcut: the limiter client is built once at startup, rebuild it in apply if ratelimit edits must apply live
		if !reflect.DeepEqual(cfg.RateLimit, first.RateLimit) {
			slog.Warn("changing ratelimit needs a restart; the old settings stay in force")
		}
		b.apply(ctx, cfg)
		slog.Info("config reloaded", "algorithm", cfg.Algorithm, "retries", cfg.Retries, "backends", len(cfg.urls))
	}
}
