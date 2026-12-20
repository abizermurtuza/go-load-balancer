package pool

import (
	"math/rand/v2"
	"sync/atomic"
)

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

// LeastConn samples two distinct alive backends at random and returns the one with fewer
// in-flight requests ("power of two random choices"). Unlike a full scan it never sends
// every request to the first of several equally idle backends.
func LeastConn(bs []*Backend) *Backend {
	alive := make([]*Backend, 0, len(bs))
	for _, b := range bs {
		if b.Alive() {
			alive = append(alive, b)
		}
	}
	switch len(alive) {
	case 0:
		return nil
	case 1:
		return alive[0]
	}
	i := rand.IntN(len(alive))
	j := rand.IntN(len(alive) - 1)
	if j >= i {
		j++ // distinct from i
	}
	if alive[j].Active() < alive[i].Active() {
		return alive[j]
	}
	return alive[i]
}
