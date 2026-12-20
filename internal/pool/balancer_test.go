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

	// idle ties must spread across backends, not all land on the first one
	counts := map[*Backend]int{}
	for i := 0; i < 3000; i++ {
		counts[LeastConn(bs)]++
	}
	for _, b := range bs {
		if counts[b] < 500 {
			t.Fatalf("idle backends: %s picked %d/3000 times, want a fair share", b.URL.Host, counts[b])
		}
	}

	// the busiest backend loses every comparison, so it is never picked
	bs[0].Acquire()
	bs[0].Acquire()
	bs[1].Acquire()
	for i := 0; i < 100; i++ {
		if LeastConn(bs) == bs[0] {
			t.Fatal("picked the busiest backend")
		}
	}

	// with two alive it is exactly least-connections
	bs[2].SetAlive(false)
	for i := 0; i < 100; i++ {
		if b := LeastConn(bs); b != bs[1] {
			t.Fatalf("got %s, want b (fewest among alive)", b.URL.Host)
		}
	}

	bs[1].SetAlive(false)
	if b := LeastConn(bs); b != bs[0] {
		t.Fatal("one alive: want it")
	}
	bs[0].SetAlive(false)
	if b := LeastConn(bs); b != nil {
		t.Fatal("all dead: want nil")
	}
}
