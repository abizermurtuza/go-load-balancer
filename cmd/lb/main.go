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

	"loadbalancer/internal/pool"
	"loadbalancer/internal/proxy"
)

func main() {
	cfgPath := flag.String("config", "config.json", "path to the JSON config file")
	flag.Parse()
	if err := run(*cfgPath); err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(cfgPath string) error {
	cfg, err := loadConfig(cfgPath)
	if err != nil {
		return err
	}

	backends := make([]*pool.Backend, len(cfg.urls))
	for i, u := range cfg.urls {
		backends[i] = pool.NewBackend(u)
	}
	pick := pool.LeastConn
	if cfg.Algorithm == "round-robin" {
		pick = pool.RoundRobin()
	}
	p := pool.New(backends, pick)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go p.HealthCheck(ctx, cfg.Health.Path, time.Duration(cfg.Health.Interval), time.Duration(cfg.Health.Timeout))

	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           proxy.New(p, cfg.Retries),
		ReadHeaderTimeout: 10 * time.Second,
		// shortcut: these cap uploads and downloads at about a minute, raise them for large files or streaming
		ReadTimeout:  60 * time.Second,
		WriteTimeout: 90 * time.Second,
		IdleTimeout:  120 * time.Second,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	slog.Info("listening", "addr", cfg.Listen, "algorithm", cfg.Algorithm, "backends", len(backends))

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	slog.Info("shutting down, draining in-flight requests")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
