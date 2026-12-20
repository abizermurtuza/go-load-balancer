package pool

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

// HealthCheck probes every backend at path once per interval until ctx is done.
// A backend is alive while its probe answers 2xx or 3xx within timeout.
func (p *Pool) HealthCheck(ctx context.Context, path string, interval, timeout time.Duration) {
	client := &http.Client{Timeout: timeout}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		p.checkAll(ctx, client, path)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (p *Pool) checkAll(ctx context.Context, client *http.Client, path string) {
	var wg sync.WaitGroup
	for _, b := range p.Backends {
		wg.Add(1)
		go func() {
			defer wg.Done()
			up := probe(ctx, client, b.URL.JoinPath(path).String())
			if ctx.Err() != nil {
				return // shutting down: a cancelled probe says nothing about the backend
			}
			if b.SetAlive(up) {
				slog.Info("backend state changed", "backend", b.URL, "alive", up)
			}
		}()
	}
	wg.Wait()
}

func probe(ctx context.Context, client *http.Client, url string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096)) // drain so the connection is reused
	return resp.StatusCode < 400
}
