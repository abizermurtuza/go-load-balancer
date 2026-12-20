package proxy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"loadbalancer/internal/pool"
)

// newBackend starts a server that replies with its name and the X-Forwarded-For it saw.
func newBackend(t *testing.T, name string) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, name+" "+r.Header.Get("X-Forwarded-For"))
	}))
	t.Cleanup(s.Close)
	return s
}

func backendFor(t testing.TB, s *httptest.Server) *pool.Backend {
	t.Helper()
	u, err := url.Parse(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	return pool.NewBackend(u)
}

func get(t *testing.T, url string) (int, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func first(bs []*pool.Backend) *pool.Backend { return bs[0] }

func TestProxiesToBackend(t *testing.T) {
	b := backendFor(t, newBackend(t, "a"))
	lb := httptest.NewServer(New(pool.New([]*pool.Backend{b}, first), 0))
	defer lb.Close()

	code, body := get(t, lb.URL)
	if code != 200 || body != "a 127.0.0.1" {
		t.Fatalf("got %d %q, want 200 \"a 127.0.0.1\"", code, body)
	}
	if b.Active() != 0 {
		t.Fatalf("active = %d after request, want 0", b.Active())
	}
}

func TestRoundRobinAndNoHealthyBackend(t *testing.T) {
	a, b := backendFor(t, newBackend(t, "a")), backendFor(t, newBackend(t, "b"))
	lb := httptest.NewServer(New(pool.New([]*pool.Backend{a, b}, pool.RoundRobin()), 0))
	defer lb.Close()

	for _, want := range []string{"a", "b", "a"} {
		if _, body := get(t, lb.URL); body[:1] != want {
			t.Fatalf("got %q, want backend %s", body, want)
		}
	}

	a.SetAlive(false)
	b.SetAlive(false)
	if code, _ := get(t, lb.URL); code != http.StatusServiceUnavailable {
		t.Fatalf("all dead: got %d, want 503", code)
	}
}

// deadBackend returns a backend whose server is already closed, so every dial fails.
func deadBackend(t *testing.T) *pool.Backend {
	s := httptest.NewServer(http.NotFoundHandler())
	b := backendFor(t, s)
	s.Close()
	return b
}

func TestRetryOnDeadBackend(t *testing.T) {
	dead, live := deadBackend(t), backendFor(t, newBackend(t, "live"))
	lb := httptest.NewServer(New(pool.New([]*pool.Backend{dead, live}, pool.RoundRobin()), 2))
	defer lb.Close()

	for i := 0; i < 4; i++ {
		if code, body := get(t, lb.URL); code != 200 || !strings.HasPrefix(body, "live") {
			t.Fatalf("request %d: got %d %q, want 200 from live", i, code, body)
		}
	}
	if dead.Alive() {
		t.Fatal("failed backend should be marked dead")
	}
	if dead.Active() != 0 || live.Active() != 0 {
		t.Fatal("active counters leaked")
	}
}

func TestNoRetryForRequestWithBody(t *testing.T) {
	var hits atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer s.Close()
	// round-robin starts at index 0, so the first try goes to the dead backend
	lb := httptest.NewServer(New(pool.New([]*pool.Backend{deadBackend(t), backendFor(t, s)}, pool.RoundRobin()), 2))
	defer lb.Close()

	resp, err := http.Post(lb.URL, "text/plain", strings.NewReader("payload"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("got %d, want 502", resp.StatusCode)
	}
	if hits.Load() != 0 {
		t.Fatal("POST with body was replayed to another backend")
	}
}

func TestRetrySkipsBackendThatFailed(t *testing.T) {
	var hits atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		panic(http.ErrAbortHandler) // drop the connection without a response
	}))
	defer s.Close()
	b := backendFor(t, s)
	lb := httptest.NewServer(New(pool.New([]*pool.Backend{b}, pool.RoundRobin()), 2))
	defer lb.Close()

	if code, _ := get(t, lb.URL); code != http.StatusBadGateway {
		t.Fatalf("only backend failed: got %d, want 502", code)
	}
	if hits.Load() != 1 {
		t.Fatalf("backend hit %d times, want 1: a retry went back to the backend that failed", hits.Load())
	}
	if !b.Alive() {
		t.Fatal("one failure is below the threshold: want still alive")
	}
}

func TestUpdateSwapsPool(t *testing.T) {
	a, b := backendFor(t, newBackend(t, "a")), backendFor(t, newBackend(t, "b"))
	h := New(pool.New([]*pool.Backend{a}, pool.RoundRobin()), 0)
	lb := httptest.NewServer(h)
	defer lb.Close()

	if _, body := get(t, lb.URL); !strings.HasPrefix(body, "a") {
		t.Fatalf("before update: got %q", body)
	}
	h.Update(pool.New([]*pool.Backend{b}, pool.RoundRobin()), 0)
	if _, body := get(t, lb.URL); !strings.HasPrefix(body, "b") {
		t.Fatalf("after update: got %q", body)
	}
}
