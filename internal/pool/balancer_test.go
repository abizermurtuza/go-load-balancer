package pool

import (
	"net/url"
	"testing"
	"time"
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

func TestFailureThreshold(t *testing.T) {
	b := backends(1)[0]
	fail := func(n int) (died bool) {
		for range n {
			died = b.RecordFailure(3) || died
		}
		return died
	}
	if fail(2) || !b.Alive() {
		t.Fatal("2 of 3 failures: want still alive")
	}
	b.RecordResponse(200, time.Millisecond)
	if fail(2) || !b.Alive() {
		t.Fatal("success should reset the count")
	}
	if !b.RecordFailure(3) || b.Alive() {
		t.Fatal("3rd failure in a row: want just died")
	}
	if b.RecordFailure(3) {
		t.Fatal("already dead: must not report dying again")
	}
	b.SetAlive(true) // health check recovered it
	if b.RecordFailure(3) || !b.Alive() {
		t.Fatal("recovery should reset the count")
	}
}

func TestNextExcludes(t *testing.T) {
	bs := backends(2)
	p := New(bs, RoundRobin())
	for i := 0; i < 4; i++ {
		if p.Next(bs[0]) != bs[1] {
			t.Fatal("returned an excluded backend")
		}
	}
	if p.Next(bs...) != nil {
		t.Fatal("everything excluded: want nil")
	}
}

func TestResponseCounters(t *testing.T) {
	b := backends(1)[0]
	b.RecordResponse(200, time.Millisecond)
	b.RecordResponse(204, time.Millisecond)
	b.RecordResponse(503, time.Millisecond)
	b.RecordResponse(999, time.Millisecond) // nonsense code: timed, not classed
	b.RecordFailure(3)
	if got := b.Responses(); got != [5]uint64{0, 2, 0, 0, 1} {
		t.Fatalf("responses = %v", got)
	}
	if b.Errors() != 1 {
		t.Fatalf("errors = %d, want 1", b.Errors())
	}
	if counts, _ := b.Latency.Cumulative(); counts[len(Buckets)] != 4 {
		t.Fatalf("latency count = %d, want 4", counts[len(Buckets)])
	}
}
