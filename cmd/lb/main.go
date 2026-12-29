// Command lb is an HTTP load balancer.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/abizermurtuza/go-rate-limiter/client"

	"loadbalancer/internal/ratelimit"
)

func main() {
	cfgPath := flag.String("config", "config.json", "path to the JSON config file")
	metricsAddr := flag.String("metrics", "", "address to serve Prometheus metrics on, e.g. :9100 (off if empty)")
	flag.Parse()
	if err := run(*cfgPath, *metricsAddr); err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(cfgPath, metricsAddr string) error {
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		return err
	}
	cfg, err := parseConfig(data)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var lb balancer
	lb.apply(ctx, cfg)
	go lb.watchConfig(ctx, cfgPath, data, 2*time.Second, cfg)

	var handler http.Handler = lb.handler
	var limits *ratelimit.Middleware
	if rl := cfg.RateLimit; rl != nil {
		c, err := client.New(ctx, client.Config{Nodes: rl.Limiters, Rule: rl.Rule, Timeout: time.Duration(rl.Timeout), Fallback: rl.Fallback, Batch: rl.Batch})
		if err != nil {
			return err
		}
		limits = ratelimit.New(lb.handler, c, rl.trusted)
		handler = limits
		slog.Info("rate limiting", "limiters", len(rl.Limiters), "rule", rl.Rule)
	}

	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		// shortcut: these cap uploads and downloads at about a minute, raise them for large files or streaming
		ReadTimeout:  60 * time.Second,
		WriteTimeout: 90 * time.Second,
		IdleTimeout:  120 * time.Second,
	}
	errc := make(chan error, 2)
	go func() { errc <- srv.ListenAndServe() }()
	slog.Info("listening", "addr", cfg.Listen, "algorithm", cfg.Algorithm, "backends", len(cfg.urls))

	// a separate listener, so /metrics never shadows a backend path and can stay off the public port
	serveMetrics := func(w http.ResponseWriter, r *http.Request) {
		lb.handler.ServeMetrics(w, r)
		if limits != nil {
			limits.WriteMetrics(w)
		}
	}
	metrics := &http.Server{Addr: metricsAddr, Handler: http.HandlerFunc(serveMetrics), ReadHeaderTimeout: 10 * time.Second}
	if metricsAddr != "" {
		go func() { errc <- metrics.ListenAndServe() }()
		slog.Info("serving metrics", "addr", metricsAddr)
	}

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	slog.Info("shutting down, draining in-flight requests")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_ = metrics.Close()
	if err := srv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
