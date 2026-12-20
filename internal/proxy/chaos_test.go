package proxy

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"loadbalancer/internal/pool"
)

// TestChaosBackendKilledUnderLoad crashes one of three backends while clients are
// sending requests and checks that retries hide the crash from every client.
func TestChaosBackendKilledUnderLoad(t *testing.T) {
	servers := []*httptest.Server{newBackend(t, "a"), newBackend(t, "b"), newBackend(t, "c")}
	var backends []*pool.Backend
	for _, s := range servers {
		backends = append(backends, backendFor(t, s))
	}
	lb := httptest.NewServer(New(pool.New(backends, pool.RoundRobin()), 2))
	defer lb.Close()

	var ok, failed atomic.Int64
	deadline := time.Now().Add(1500 * time.Millisecond)
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for time.Now().Before(deadline) {
				resp, err := http.Get(lb.URL)
				if err != nil || resp.StatusCode != http.StatusOK {
					failed.Add(1)
				} else {
					ok.Add(1)
				}
				if resp != nil {
					resp.Body.Close()
				}
			}
		}()
	}

	time.Sleep(500 * time.Millisecond)
	// hard crash: refuse new connections and cut the open ones, mid-request or not
	_ = servers[0].Listener.Close()
	servers[0].CloseClientConnections()
	wg.Wait()

	t.Logf("%d ok, %d failed", ok.Load(), failed.Load())
	if failed.Load() != 0 {
		t.Fatalf("%d client requests failed after a backend crash, want 0", failed.Load())
	}
	if backends[0].Alive() {
		t.Fatal("crashed backend should be marked dead")
	}
}
