package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestPct(t *testing.T) {
	var s []time.Duration
	for i := 1; i <= 100; i++ {
		s = append(s, time.Duration(i))
	}
	for p, want := range map[int]time.Duration{1: 1, 50: 50, 99: 99, 100: 100} {
		if got := pct(s, p); got != want {
			t.Errorf("p%d = %d, want %d", p, got, want)
		}
	}
	if pct([]time.Duration{7}, 99) != 7 || pct(nil, 50) != 0 {
		t.Error("edge cases")
	}
}

func TestRunCountsFailures(t *testing.T) {
	n := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++ // one worker, so no race
		if n%2 == 0 {
			w.WriteHeader(http.StatusBadGateway)
		}
	}))
	defer s.Close()
	r := run(s.URL, 1, 200*time.Millisecond)
	if len(r.latencies) == 0 || r.non200 == 0 || r.errors != 0 {
		t.Fatalf("ok %d, non200 %d, errors %d", len(r.latencies), r.non200, r.errors)
	}
}
