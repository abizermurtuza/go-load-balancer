package pool

import (
	"testing"
	"time"
)

func TestHistogram(t *testing.T) {
	var h Histogram
	h.Observe(500 * time.Microsecond) // le 0.001
	h.Observe(time.Millisecond)       // le 0.001: a bound is inclusive
	h.Observe(30 * time.Millisecond)  // le 0.05
	h.Observe(time.Minute)            // +Inf only

	counts, sum := h.Cumulative()
	want := map[int]uint64{0: 2, 4: 2, 5: 3, len(Buckets) - 1: 3, len(Buckets): 4}
	for i, w := range want {
		if counts[i] != w {
			t.Errorf("bucket %d: got %d, want %d", i, counts[i], w)
		}
	}
	if sum < 60.03 || sum > 60.032 {
		t.Errorf("sum = %v, want 60.0315", sum)
	}
}
