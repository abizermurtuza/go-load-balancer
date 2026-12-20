package pool

import (
	"sort"
	"sync/atomic"
	"time"
)

// Buckets are the upper bounds, in seconds, of the latency histogram.
var Buckets = [...]float64{.001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10}

// Histogram counts durations into Buckets. Safe for concurrent use.
type Histogram struct {
	counts [len(Buckets) + 1]atomic.Uint64 // per bucket, not cumulative; the last is +Inf
	sumNs  atomic.Uint64
}

func (h *Histogram) Observe(d time.Duration) {
	h.counts[sort.SearchFloat64s(Buckets[:], d.Seconds())].Add(1)
	h.sumNs.Add(uint64(max(d, 0)))
}

// Cumulative returns the count at or below each bucket bound plus +Inf, Prometheus style,
// and the sum of all observations in seconds.
func (h *Histogram) Cumulative() (counts [len(Buckets) + 1]uint64, sum float64) {
	var total uint64
	for i := range h.counts {
		total += h.counts[i].Load()
		counts[i] = total
	}
	return counts, time.Duration(h.sumNs.Load()).Seconds()
}
