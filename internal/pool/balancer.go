package pool

import "sync/atomic"

// RoundRobin returns a Picker that cycles through the backends and skips dead ones.
func RoundRobin() Picker {
	var next atomic.Uint64
	return func(bs []*Backend) *Backend {
		n := uint64(len(bs))
		for i := uint64(0); i < n; i++ {
			if b := bs[(next.Add(1)-1)%n]; b.Alive() {
				return b
			}
		}
		return nil
	}
}

// LeastConn picks the alive backend with the fewest in-flight requests; ties go to the earliest.
func LeastConn(bs []*Backend) *Backend {
	var best *Backend
	for _, b := range bs {
		if b.Alive() && (best == nil || b.Active() < best.Active()) {
			best = b
		}
	}
	return best
}
