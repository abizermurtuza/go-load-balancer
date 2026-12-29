package ratelimit

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/abizermurtuza/go-rate-limiter/client"
	"github.com/abizermurtuza/go-rate-limiter/limiter"
)

func TestClientKey(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	tests := []struct {
		name, remote, xff, want string
	}{
		{"ipv4", "203.0.113.7:5000", "", "ip:203.0.113.7"},
		{"spoofed header from an untrusted peer is ignored", "203.0.113.7:5000", "1.1.1.1", "ip:203.0.113.7"},
		{"trusted proxy: client is the rightmost untrusted hop", "10.0.0.2:5000", "1.1.1.1, 198.51.100.9, 10.0.0.5", "ip:198.51.100.9"},
		{"trusted proxy without the header", "10.0.0.2:5000", "", "ip:10.0.0.2"},
		{"trusted proxy, garbage hop", "10.0.0.2:5000", "nonsense", "ip:10.0.0.2"},
		{"ipv6 is keyed by its /64", "[2001:db8:1:2:aaaa::1]:5000", "", "ip:2001:db8:1:2::/64"},
		{"ipv4-mapped ipv6 is ipv4", "[::ffff:203.0.113.7]:5000", "", "ip:203.0.113.7"},
	}
	for _, tc := range tests {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = tc.remote
		if tc.xff != "" {
			r.Header.Set("X-Forwarded-For", tc.xff)
		}
		if got := clientKey(r, trusted); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

// fakeLimiterd answers /check like limiterd does, for one rule.
func fakeLimiterd(t *testing.T, r limiter.Rule) *httptest.Server {
	l := limiter.New()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var in struct{ Key string }
		_ = json.NewDecoder(req.Body).Decode(&in)
		res := l.Allow(in.Key, r)
		_ = json.NewEncoder(w).Encode(map[string]any{"allowed": res.Allowed, "remaining": res.Remaining, "retry_after_ms": res.RetryAfter.Milliseconds() + 1})
	}))
	t.Cleanup(s.Close)
	return s
}

func newMiddleware(t *testing.T, node string) (*Middleware, *int) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	c, err := client.New(ctx, client.Config{Nodes: []string{node}, Rule: "default", Fallback: limiter.Rule{Rate: 0.01, Burst: 1}})
	if err != nil {
		t.Fatal(err)
	}
	var served int
	return New(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served++ }), c, nil), &served
}

func get(m http.Handler) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "203.0.113.7:5000"
	m.ServeHTTP(rec, r)
	return rec
}

func TestDeniedRequestsGet429(t *testing.T) {
	m, served := newMiddleware(t, fakeLimiterd(t, limiter.Rule{Rate: 0.5, Burst: 2}).URL)
	for i, want := range []int{200, 200, 429, 429} {
		if rec := get(m); rec.Code != want {
			t.Fatalf("request %d: %d, want %d", i, rec.Code, want)
		} else if want == 429 && rec.Header().Get("Retry-After") != "2" {
			t.Fatalf("Retry-After = %q, want 2 (one token per 2 s)", rec.Header().Get("Retry-After"))
		}
	}
	if *served != 2 {
		t.Fatalf("%d requests reached the proxy, want only the 2 allowed", *served)
	}

	var out strings.Builder
	m.WriteMetrics(&out)
	for _, want := range []string{
		`lb_ratelimit_decisions_total{decision="allowed",source="limiter"} 2`,
		`lb_ratelimit_decisions_total{decision="denied",source="limiter"} 1`,
		`lb_ratelimit_decisions_total{decision="denied",source="cache"} 1`,
		`lb_ratelimit_node_up{node=`,
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("metrics missing %q:\n%s", want, out.String())
		}
	}
}

func TestLimiterDownFallsBackToLocalRule(t *testing.T) {
	dead := httptest.NewServer(nil)
	dead.Close()
	m, served := newMiddleware(t, dead.URL)
	if rec := get(m); rec.Code != 200 {
		t.Fatalf("first request with the limiter down: %d, want the fallback to allow it", rec.Code)
	}
	if rec := get(m); rec.Code != 429 {
		t.Fatalf("second request: %d, want the fallback (burst 1) to deny it, not fail open", rec.Code)
	}
	if *served != 1 {
		t.Fatalf("%d requests reached the proxy, want 1", *served)
	}
}
