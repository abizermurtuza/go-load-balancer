package pool

import (
	"net/url"
	"testing"
)

func backends(n int) []*Backend {
	bs := make([]*Backend, n)
	for i := range bs {
		bs[i] = NewBackend(&url.URL{Scheme: "http", Host: string(rune('a' + i))})
	}
	return bs
}

func TestRoundRobin(t *testing.T) {
	bs := backends(3)
	pick := RoundRobin()

	counts := map[*Backend]int{}
	for i := 0; i < 6; i++ {
		counts[pick(bs)]++
	}
	for _, b := range bs {
		if counts[b] != 2 {
			t.Fatalf("backend %s picked %d times, want 2", b.URL.Host, counts[b])
		}
	}

	bs[1].SetAlive(false)
	for i := 0; i < 6; i++ {
		if b := pick(bs); b == bs[1] {
			t.Fatal("picked a dead backend")
		}
	}

	bs[0].SetAlive(false)
	bs[2].SetAlive(false)
	if b := pick(bs); b != nil {
		t.Fatalf("all dead: got %s, want nil", b.URL.Host)
	}
	if b := pick(nil); b != nil {
		t.Fatal("empty pool: want nil")
	}
}

func TestLeastConn(t *testing.T) {
	bs := backends(3)
	bs[0].Acquire()
	bs[0].Acquire()
	bs[1].Acquire()
	if b := LeastConn(bs); b != bs[2] {
		t.Fatalf("got %s, want c (0 active)", b.URL.Host)
	}

	bs[2].SetAlive(false)
	if b := LeastConn(bs); b != bs[1] {
		t.Fatalf("got %s, want b (fewest among alive)", b.URL.Host)
	}

	bs[0].SetAlive(false)
	bs[1].SetAlive(false)
	if b := LeastConn(bs); b != nil {
		t.Fatal("all dead: want nil")
	}
}
