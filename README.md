# loadbalancer

[![CI](https://github.com/abizermurtuza/go-load-balancer/actions/workflows/ci.yml/badge.svg)](https://github.com/abizermurtuza/go-load-balancer/actions/workflows/ci.yml)

An HTTP load balancer written in Go using only the standard library.

- Two algorithms: `round-robin`, and `least-conn` using power of two random choices. `least-conn` compares two random healthy backends and sends the request to the less busy one, so equally idle backends share traffic.
- Active health checks probe each backend's health path on an interval. A dead backend gets no traffic and rejoins on its own once its checks pass again.
- A backend that fails 3 requests in a row is marked dead right away, without waiting for its health check. The failed request is retried on a backend that hasn't failed it yet. Only GET and HEAD requests without a body are retried, so nothing is sent twice.
- The config file reloads within 2 s of an edit, with no restart and no dropped requests. Backends that stay in the config keep their health state. An invalid edit is logged and ignored, and the last good config keeps serving. Changing `listen` still needs a restart.
- The server and the transport have timeouts. On Ctrl+C (SIGINT) or SIGTERM, in-flight requests finish before the process exits.
- `-metrics :9100` serves Prometheus metrics on a separate port: per-backend up/down, in-flight requests, responses by status class, connection errors and a latency histogram, plus retries and the errors the balancer returned itself. I wrote the format by hand, so there are no dependencies.
- Every proxied request gets `X-Forwarded-For`, `X-Forwarded-Host` and `X-Forwarded-Proto`.
- Optional rate limiting per client IP through [go-rate-limiter](https://github.com/abizermurtuza/go-rate-limiter), with one limit shared by every balancer. A client over its limit gets 429 with `Retry-After`. The balancer reads `X-Forwarded-For` only from proxies listed in `trusted_proxies`, and limits IPv6 clients per /64. If no limiter node answers, it applies a fallback rule itself. The limiter module is vendored: after changing it, run `go mod vendor` here.

## Run it

```sh
go run ./cmd/backend -port 9001
go run ./cmd/backend -port 9002
go run ./cmd/lb -config config.example.json

curl localhost:8080        # alternates between :9001 and :9002
curl localhost:8080/slow   # takes 5 s; press Ctrl+C on lb meanwhile and the request still completes
```

Stop one backend and traffic keeps flowing to the other. Start it again and it rejoins within one health interval.

## Demo: Grafana dashboard

![Grafana dashboard during the demo: backend2 goes down and comes back, backend3 is removed by a live config reload, and failed client requests stay at 0](docs/dashboard.png)

The screenshot is from a 110 s run under constant load (16 workers). I killed backend2 at 20 s, started it again at 45 s, and removed backend3 from the config file at 70 s. All 848,281 requests succeeded. Traffic shifts between backends as soon as each change happens, and the single retry spike is from backend2 dying.

Run it yourself (needs Docker):

```sh
cd deploy/demo
docker compose up -d --build                  # Grafana at http://localhost:3000, balancer at :8080
docker compose run --rm loadtest -d 110s &    # constant load
docker compose kill backend2                  # crash a backend...
docker compose start backend2                 # ...and bring it back
# edit config/lb.json to add or remove backends: reloaded within 2 s
docker compose down
```

## Config

| Field | Meaning |
|---|---|
| `listen` | address to listen on, e.g. `:8080` |
| `algorithm` | `round-robin` or `least-conn` |
| `retries` | extra attempts on other backends for a failed GET/HEAD request |
| `backends` | absolute `http`/`https` URLs |
| `health.path` | path to probe; 2xx or 3xx means healthy |
| `health.interval`, `health.timeout` | Go durations such as `5s` |
| `ratelimit` | optional; leave it out to turn rate limiting off. Changing it needs a restart |
| `ratelimit.limiters` | `limiterd` URLs, spelled the same on every balancer |
| `ratelimit.rule` | rule name from `limiterd`'s rules file |
| `ratelimit.timeout` | per check, default `50ms`; a node that misses it is skipped until its next health probe |
| `ratelimit.batch` | tokens taken per check and spent here for up to 1 s, so one check covers that many requests; `0` checks every request. Keep it well under the rule's burst divided by the number of balancers |
| `ratelimit.fallback` | `{"rate": 5, "burst": 10}`, applied by this balancer when no limiter answers |
| `ratelimit.trusted_proxies` | CIDRs such as `10.0.0.0/8` whose `X-Forwarded-For` is believed |

## Test

```sh
go test -race ./...                              # includes chaos tests: a backend crash and a config reload under load
go test -run '^$' -bench Proxy ./internal/proxy  # per-request cost of the proxy
```

## Results

Measured with `cmd/loadtest`: 32 workers sending `GET /` for 10 s. The load generator, the balancer and the backends all ran on one laptop (i7-12700H, 16 GB, Windows 11, Go 1.27.5).

| Setup | Throughput | p50 | p99 | Failed |
|---|---|---|---|---|
| Direct to one backend | 9,284 req/s | 2.6 ms | 13.5 ms | 0 |
| Through the balancer, 1 backend | 3,832 req/s | 7.7 ms | 20.5 ms | 0 |
| Through the balancer, 3 backends | 3,950 req/s | 7.6 ms | 18.9 ms | 0 |
| 3 backends, one killed 5 s into a 15 s run | 4,833 req/s | 5.9 ms | 18.9 ms | 0 of 72,496 |
| Two config reloads during a 15 s run (backends swapped, then one added) | 4,698 req/s | 6.2 ms | 17.7 ms | 0 of 70,465 |
| Docker demo (16 workers, 110 s: a crash, a restart and a reload) | 7,712 req/s | 1.9 ms | 4.8 ms | 0 of 848,281 |

When a backend process was killed mid-run, the balancer marked it dead after 3 errors in a row and retried those requests on the other backends, so no client request failed. `TestChaosBackendKilledUnderLoad` checks this on every test run.

A request uses one snapshot of the config for all its attempts, so a reload never mixes old and new settings within a request. `TestReloadUnderLoad` swaps the backend set under load and checks that no request fails and the removed backend gets no new traffic.

Proxying doubles the network hops. With everything on one machine, the CPU profile puts most of the time in the Go scheduler and Windows socket syscalls, and little in the balancer's own code. Connections to the backends are reused, with no TIME_WAIT growth under load. Pooling the proxy's 32 KB copy buffers halved memory per request but didn't make it faster, so I left it out.

The Docker demo is faster than the native Windows runs because networking on Linux, inside Docker's VM, costs less per request. Adding backends doesn't raise throughput in these runs, since they share a CPU with the balancer and the load generator. Spreading the backends across machines would.

With rate limiting on, checking every allowed request with a limiter node cost about 30% of throughput and 0.7-1.3 ms at p50 on the same laptop. With `"batch": 10`, throughput was within run-to-run noise of no rate limiting (median 9,097 against 9,220 req/s in one session). Those runs and the details are in the rate limiter's README.

To reproduce, start the backends and the balancer as in "Run it" (add a third backend to the config for the 3-backend rows), then:

```sh
go run ./cmd/loadtest -url http://localhost:8080 -c 32 -d 10s
```
