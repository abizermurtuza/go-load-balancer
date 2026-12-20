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
