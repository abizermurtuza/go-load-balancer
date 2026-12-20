package proxy

import (
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"loadbalancer/internal/pool"
)

func TestServeMetrics(t *testing.T) {
	dead, live := deadBackend(t), backendFor(t, newBackend(t, "live"))
	h := New(pool.New([]*pool.Backend{dead, live}, pool.RoundRobin()), 2)
	lb := httptest.NewServer(h)
	defer lb.Close()
	for i := 0; i < 4; i++ { // round-robin sends 3 of these to dead first; 3 errors mark it dead
		get(t, lb.URL)
	}

	rec := httptest.NewRecorder()
	h.ServeMetrics(rec, httptest.NewRequest("GET", "/metrics", nil))
	out := rec.Body.String()

	d, l := `backend="`+dead.URL.String()+`"`, `backend="`+live.URL.String()+`"`
	for _, want := range []string{
		"lb_backend_up{" + d + "} 0",
		"lb_backend_up{" + l + "} 1",
		"lb_backend_in_flight{" + l + "} 0",
		"lb_backend_errors_total{" + d + "} 3",
		"lb_backend_responses_total{" + l + `,code="2xx"} 4`,
		"lb_backend_response_seconds_bucket{" + l + `,le="+Inf"} 4`,
		"lb_backend_response_seconds_count{" + l + "} 4",
		"lb_retries_total 3",
		`lb_failed_requests_total{code="502"} 0`,
		"# TYPE lb_backend_response_seconds histogram",
	} {
		if !strings.Contains(out, want+"\n") {
			t.Errorf("missing line %q", want)
		}
	}

	// every sample line must parse as Prometheus text format: name{labels} value
	sample := regexp.MustCompile(`^[a-z_]+(\{[a-z_]+="[^"]*"(,[a-z_]+="[^"]*")*\})? [0-9.e+-]+$`)
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if !strings.HasPrefix(line, "# ") && !sample.MatchString(line) {
			t.Errorf("malformed line %q", line)
		}
	}
	if t.Failed() {
		t.Log(out)
	}
}
