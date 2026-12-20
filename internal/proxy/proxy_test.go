package proxy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"loadbalancer/internal/pool"
)

// newBackend starts a server that replies with its name and the X-Forwarded-For it saw.
func newBackend(t *testing.T, name string) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, name+" "+r.Header.Get("X-Forwarded-For"))
	}))
	t.Cleanup(s.Close)
	return s
}

func backendFor(t *testing.T, s *httptest.Server) *pool.Backend {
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
	lb := httptest.NewServer(New(pool.New([]*pool.Backend{b}, first)))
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
	lb := httptest.NewServer(New(pool.New([]*pool.Backend{a, b}, pool.RoundRobin())))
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
