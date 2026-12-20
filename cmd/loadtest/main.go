// Command loadtest sends GET requests from concurrent workers for a fixed time and
// reports throughput, latency percentiles and failures.
package main

import (
	"flag"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sync"
	"time"
)

type result struct {
	latencies []time.Duration // successful (200) requests only
	non200    int
	errors    int
	firstErr  error
}

func main() {
	url := flag.String("url", "http://localhost:8080", "URL to request")
	workers := flag.Int("c", 32, "concurrent workers")
	dur := flag.Duration("d", 10*time.Second, "test duration")
	flag.Parse()

	r := run(*url, *workers, *dur)
	ok := len(r.latencies)
	total := ok + r.non200 + r.errors
	fmt.Printf("requests   %d in %v with %d workers\n", total, *dur, *workers)
	fmt.Printf("throughput %.0f ok req/s\n", float64(ok)/dur.Seconds())
	fmt.Printf("latency    p50 %v  p90 %v  p99 %v  max %v\n",
		pct(r.latencies, 50), pct(r.latencies, 90), pct(r.latencies, 99), pct(r.latencies, 100))
	fmt.Printf("failures   %d non-200, %d errors (%.3f%%)\n", r.non200, r.errors, 100*float64(r.non200+r.errors)/float64(max(total, 1)))
	if r.firstErr != nil {
		fmt.Printf("first error: %v\n", r.firstErr)
	}
}

func run(url string, workers int, dur time.Duration) result {
	// enough idle connections that every worker keeps its own, so we measure the target, not dialing
	client := &http.Client{
		Timeout:   10 * time.Second,
		Transport: &http.Transport{MaxIdleConns: workers, MaxIdleConnsPerHost: workers},
	}
	deadline := time.Now().Add(dur)
	var (
		mu  sync.Mutex
		all result
		wg  sync.WaitGroup
	)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var r result
			for time.Now().Before(deadline) {
				start := time.Now()
				resp, err := client.Get(url)
				if err != nil {
					r.errors++
					if r.firstErr == nil {
						r.firstErr = err
					}
					continue
				}
				_, err = io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				if err != nil { // a response cut off mid-body is a failure, not a success
					r.errors++
					if r.firstErr == nil {
						r.firstErr = err
					}
					continue
				}
				if resp.StatusCode != http.StatusOK {
					r.non200++
					continue
				}
				r.latencies = append(r.latencies, time.Since(start))
			}
			mu.Lock()
			all.latencies = append(all.latencies, r.latencies...)
			all.non200 += r.non200
			all.errors += r.errors
			if all.firstErr == nil {
				all.firstErr = r.firstErr
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	slices.Sort(all.latencies)
	return all
}

// pct returns the p-th percentile (nearest rank) of sorted latencies.
func pct(sorted []time.Duration, p int) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	return sorted[(len(sorted)*p+99)/100-1]
}
