package pool

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"
)

func TestCheckAll(t *testing.T) {
	var status atomic.Int32
	status.Store(http.StatusInternalServerError)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(int(status.Load()))
	}))
	u, _ := url.Parse(s.URL)
	b := NewBackend(u)
	p := New([]*Backend{b}, RoundRobin())
	client := &http.Client{Timeout: time.Second}
	ctx := context.Background()

	p.checkAll(ctx, client, "/health")
	if b.Alive() {
		t.Fatal("500 from health endpoint: want dead")
	}

	status.Store(http.StatusOK)
	p.checkAll(ctx, client, "/health")
	if !b.Alive() {
		t.Fatal("200 from health endpoint: want alive")
	}

	s.Close()
	p.checkAll(ctx, client, "/health")
	if b.Alive() {
		t.Fatal("server down: want dead")
	}
}

func TestCheckAllIgnoresCancelledContext(t *testing.T) {
	b := NewBackend(&url.URL{Scheme: "http", Host: "127.0.0.1:1"})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	New([]*Backend{b}, RoundRobin()).checkAll(ctx, http.DefaultClient, "/health")
	if !b.Alive() {
		t.Fatal("cancelled probe must not mark backend dead")
	}
}
