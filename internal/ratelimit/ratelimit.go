// Package ratelimit is middleware that asks the distributed rate limiter about each
// request's client before the request reaches the proxy.
package ratelimit

import (
	"fmt"
	"io"
	"math"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/abizermurtuza/go-rate-limiter/client"
)

type Middleware struct {
	next    http.Handler
	c       *client.Client
	trusted []netip.Prefix // proxies whose X-Forwarded-For is believed

	decisions [2][client.Leased + 1]atomic.Uint64 // [allowed, denied][client.Source], for metrics
}

func New(next http.Handler, c *client.Client, trusted []netip.Prefix) *Middleware {
	return &Middleware{next: next, c: c, trusted: trusted}
}

func (m *Middleware) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	res, src := m.c.Allow(r.Context(), clientKey(r, m.trusted))
	w.Header().Set("RateLimit-Remaining", strconv.Itoa(res.Remaining))
	if !res.Allowed {
		m.decisions[1][src].Add(1)
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(res.RetryAfter.Seconds())))))
		http.Error(w, "too many requests", http.StatusTooManyRequests)
		return
	}
	m.decisions[0][src].Add(1)
	m.next.ServeHTTP(w, r)
}

// clientKey identifies the client a request is limited as. X-Forwarded-For counts only when the
// direct peer is a trusted proxy, since any client can send the header. An IPv6 client is keyed
// by its /64, because one host can rotate through a whole /64 of addresses.
func clientKey(r *http.Request, trusted []netip.Prefix) string {
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return "addr:" + r.RemoteAddr
	}
	ip := ap.Addr().Unmap()
	if isTrusted(ip, trusted) {
		// the rightmost hop that no trusted proxy added is the client; everything left of it is the client's own claim
		hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
		for i := len(hops) - 1; i >= 0; i-- {
			a, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
			if err != nil {
				break // garbage: keep the last hop we could read
			}
			if ip = a.Unmap(); !isTrusted(ip, trusted) {
				break
			}
		}
	}
	if ip.Is6() {
		p, _ := ip.WithZone("").Prefix(64)
		return "ip:" + p.String()
	}
	return "ip:" + ip.String()
}

func isTrusted(ip netip.Addr, trusted []netip.Prefix) bool {
	for _, p := range trusted {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// WriteMetrics appends the middleware's counters in the Prometheus text format.
func (m *Middleware) WriteMetrics(w io.Writer) {
	fmt.Fprint(w, "# HELP lb_ratelimit_decisions_total Rate limit decisions, by result and by who decided.\n# TYPE lb_ratelimit_decisions_total counter\n")
	for d, decision := range []string{"allowed", "denied"} {
		for src := client.Remote; src <= client.Leased; src++ {
			fmt.Fprintf(w, "lb_ratelimit_decisions_total{decision=%q,source=%q} %d\n", decision, src, m.decisions[d][src].Load())
		}
	}
	fmt.Fprint(w, "# HELP lb_ratelimit_node_up 1 if checks are sent to the limiter node, 0 if it is marked dead.\n# TYPE lb_ratelimit_node_up gauge\n")
	for _, n := range m.c.Nodes() {
		up := 0
		if n.Alive {
			up = 1
		}
		fmt.Fprintf(w, "lb_ratelimit_node_up{node=%q} %d\n", n.URL, up)
	}
}
