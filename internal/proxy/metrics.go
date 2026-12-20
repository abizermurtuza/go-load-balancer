package proxy

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"loadbalancer/internal/pool"
)

var labelEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

// ServeMetrics writes the balancer's and the current backends' counters in the Prometheus
// text format. Backends removed by a reload drop out of the output.
func (h *Handler) ServeMetrics(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	backends := h.rt.Load().pool.Backends

	metric := func(name, typ, help string) {
		fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, typ)
	}
	each := func(line func(b *pool.Backend, label string)) {
		for _, b := range backends {
			line(b, `backend="`+labelEscaper.Replace(b.URL.String())+`"`)
		}
	}

	metric("lb_backend_up", "gauge", "1 if the backend receives traffic, 0 if it is marked dead.")
	each(func(b *pool.Backend, l string) { fmt.Fprintf(w, "lb_backend_up{%s} %d\n", l, boolInt(b.Alive())) })

	metric("lb_backend_in_flight", "gauge", "Requests currently being proxied to the backend.")
	each(func(b *pool.Backend, l string) { fmt.Fprintf(w, "lb_backend_in_flight{%s} %d\n", l, b.Active()) })

	metric("lb_backend_responses_total", "counter", "Responses received from the backend, by status class.")
	each(func(b *pool.Backend, l string) {
		for i, n := range b.Responses() {
			fmt.Fprintf(w, "lb_backend_responses_total{%s,code=\"%dxx\"} %d\n", l, i+1, n)
		}
	})

	metric("lb_backend_errors_total", "counter", "Requests to the backend that got no response: refused, reset or timed out.")
	each(func(b *pool.Backend, l string) { fmt.Fprintf(w, "lb_backend_errors_total{%s} %d\n", l, b.Errors()) })

	metric("lb_backend_response_seconds", "histogram", "Time until the backend's response headers arrived.")
	each(func(b *pool.Backend, l string) {
		counts, sum := b.Latency.Cumulative()
		for i, le := range pool.Buckets {
			fmt.Fprintf(w, "lb_backend_response_seconds_bucket{%s,le=\"%s\"} %d\n", l, strconv.FormatFloat(le, 'g', -1, 64), counts[i])
		}
		total := counts[len(pool.Buckets)]
		fmt.Fprintf(w, "lb_backend_response_seconds_bucket{%s,le=\"+Inf\"} %d\n", l, total)
		fmt.Fprintf(w, "lb_backend_response_seconds_sum{%s} %g\n", l, sum)
		fmt.Fprintf(w, "lb_backend_response_seconds_count{%s} %d\n", l, total)
	})

	metric("lb_retries_total", "counter", "Failed attempts that were retried on another backend.")
	fmt.Fprintf(w, "lb_retries_total %d\n", h.retries.Load())

	metric("lb_failed_requests_total", "counter", "Error responses the balancer itself sent to clients.")
	fmt.Fprintf(w, "lb_failed_requests_total{code=\"502\"} %d\n", h.badGateway.Load())
	fmt.Fprintf(w, "lb_failed_requests_total{code=\"503\"} %d\n", h.noBackend.Load())
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
