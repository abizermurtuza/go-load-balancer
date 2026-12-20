package proxy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"loadbalancer/internal/pool"
)

// BenchmarkProxy measures one proxied GET end to end over loopback, from parallel clients.
func BenchmarkProxy(b *testing.B) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") }))
	defer s.Close()
	be := backendFor(&testing.T{}, s)
	lb := httptest.NewServer(New(pool.New([]*pool.Backend{be}, pool.RoundRobin()), 2))
	defer lb.Close()
	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 256}}

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			resp, err := client.Get(lb.URL)
			if err != nil {
				b.Error(err)
				return
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
	})
}
