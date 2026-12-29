package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// named starts a server that answers with its name.
func named(t *testing.T, name string) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, name)
	}))
	t.Cleanup(s.Close)
	return s.URL
}

func cfgJSON(urls ...string) string {
	return fmt.Sprintf(`{"listen": ":8080", "algorithm": "round-robin", "retries": 2,
		"backends": ["%s"], "health": {"path": "/", "interval": "1h", "timeout": "1s"}}`,
		strings.Join(urls, `", "`))
}

func mustParse(t *testing.T, js string) *config {
	t.Helper()
	c, err := parseConfig([]byte(js))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func body(t *testing.T, url string) string {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

func TestApplyReusesBackends(t *testing.T) {
	a, b, c := named(t, "a"), named(t, "b"), named(t, "c")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var lb balancer
	lb.apply(ctx, mustParse(t, cfgJSON(a, b)))
	kept := lb.backends[a]
	kept.Acquire() // an in-flight request that must stay counted across the reload
	defer kept.Release()

	lb.apply(ctx, mustParse(t, cfgJSON(a, c)))
	if lb.backends[a] != kept || kept.Active() != 1 {
		t.Fatal("a backend that stayed in the config should keep its state")
	}
	if _, ok := lb.backends[b]; ok || lb.backends[c] == nil {
		t.Fatalf("backends after reload: %v", lb.backends)
	}
}

func TestWatchConfig(t *testing.T) {
	a, b := named(t, "a"), named(t, "b")
	path := filepath.Join(t.TempDir(), "config.json")
	write := func(s string) {
		if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	first := cfgJSON(a)
	write(first)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var lb balancer
	lb.apply(ctx, mustParse(t, first))
	go lb.watchConfig(ctx, path, []byte(first), 10*time.Millisecond, mustParse(t, first))
	srv := httptest.NewServer(lb.handler)
	defer srv.Close()

	write(`{"listen": ":8080", "algorithm": "nope"`) // a broken edit
	time.Sleep(100 * time.Millisecond)
	if got := body(t, srv.URL); got != "a" {
		t.Fatalf("after invalid edit: got %q, want the old config to keep serving", got)
	}

	write(cfgJSON(b))
	for deadline := time.Now().Add(2 * time.Second); body(t, srv.URL) != "b"; {
		if time.Now().After(deadline) {
			t.Fatal("valid edit was not applied")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestReloadUnderLoad swaps the backend set while clients are sending requests and
// checks that no request fails and the removed backend stops getting traffic.
func TestReloadUnderLoad(t *testing.T) {
	a, b, c := named(t, "a"), named(t, "b"), named(t, "c")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var lb balancer
	lb.apply(ctx, mustParse(t, cfgJSON(a, b)))
	srv := httptest.NewServer(lb.handler)
	defer srv.Close()

	var reloaded atomic.Bool
	var ok, failed, staleAfterReload atomic.Int64
	deadline := time.Now().Add(1500 * time.Millisecond)
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for time.Now().Before(deadline) {
				startedAfter := reloaded.Load()
				resp, err := http.Get(srv.URL)
				if err != nil {
					failed.Add(1)
					continue
				}
				got, err := io.ReadAll(resp.Body)
				resp.Body.Close()
				switch {
				case err != nil || resp.StatusCode != http.StatusOK:
					failed.Add(1)
				case startedAfter && string(got) == "a":
					staleAfterReload.Add(1)
				default:
					ok.Add(1)
				}
			}
		}()
	}
	time.Sleep(500 * time.Millisecond)
	lb.apply(ctx, mustParse(t, cfgJSON(b, c)))
	reloaded.Store(true)
	wg.Wait()

	t.Logf("%d ok, %d failed, %d served by the removed backend after reload", ok.Load(), failed.Load(), staleAfterReload.Load())
	if failed.Load() != 0 || staleAfterReload.Load() != 0 {
		t.Fatal("reload under load must not fail requests or keep using a removed backend")
	}
}
