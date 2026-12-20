# loadbalancer

[![CI](https://github.com/abizermurtuza/go-load-balancer/actions/workflows/ci.yml/badge.svg)](https://github.com/abizermurtuza/go-load-balancer/actions/workflows/ci.yml)

An HTTP load balancer written in Go using only the standard library.

- **Algorithms:** `round-robin`, or `least-conn` using power of two random choices: two random healthy backends are compared and the less busy one wins, so equally idle backends share traffic
- **Active health checks:** each backend's health path is probed on an interval. Dead backends get no traffic and rejoin automatically once their checks pass again.
- **Passive failure detection and retries:** a backend that fails 3 requests in a row is marked dead without waiting for its health check. A failed request is retried on a backend that hasn't failed it yet. Only GET and HEAD requests without a body are retried, so nothing is sent twice.
- **Hot config reload:** edit the config file and the balancer picks up the change within 2 s, without a restart or dropped requests. Backends that stay in the config keep their health state. An invalid edit is logged and ignored, and the last good config keeps serving. Changing `listen` still needs a restart.
- **Timeouts and graceful shutdown:** the server and the transport have timeouts. Ctrl+C (SIGINT) or SIGTERM drains in-flight requests before the process exits.
- **Forwarding headers:** `X-Forwarded-For`, `X-Forwarded-Host` and `X-Forwarded-Proto` are set on every proxied request.

## Run it

```sh
go run ./cmd/backend -port 9001
go run ./cmd/backend -port 9002
go run ./cmd/lb -config config.example.json

curl localhost:8080        # alternates between :9001 and :9002
curl localhost:8080/slow   # takes 5 s; press Ctrl+C on lb meanwhile and the request still completes
```

Stop one backend and traffic keeps flowing to the other. Start it again and it rejoins within one health interval.

## Config

| Field | Meaning |
|---|---|
| `listen` | address to listen on, e.g. `:8080` |
| `algorithm` | `round-robin` or `least-conn` |
| `retries` | extra attempts on other backends for a failed GET/HEAD request |
| `backends` | absolute `http`/`https` URLs |
| `health.path` | path to probe; 2xx or 3xx means healthy |
| `health.interval`, `health.timeout` | Go durations such as `5s` |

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
| **3 backends, one killed 5 s into a 15 s run** | 4,833 req/s | 5.9 ms | 18.9 ms | **0 of 72,496** |
| **Two config reloads during a 15 s run** (backends swapped, then one added) | 4,698 req/s | 6.2 ms | 17.7 ms | **0 of 70,465** |

- **A crash costs nothing:** when a backend process was killed mid-run, the balancer marked it dead after 3 errors in a row, and retries sent those requests to the other backends. No client request failed. `TestChaosBackendKilledUnderLoad` checks the same thing on every test run.
- **Reloading costs nothing either:** each request uses one snapshot of the config for all its attempts, so a reload never mixes old and new settings within a single request. `TestReloadUnderLoad` swaps the backend set under load and checks that no request fails and the removed backend gets no new traffic.
- **Where the overhead goes:** proxying doubles the network hops, and with everything sharing one machine, the CPU profile puts most of the time in the Go scheduler and Windows socket syscalls rather than in the balancer's own code. Connections to the backends are reused (no TIME_WAIT growth under load). Pooling the proxy's 32 KB copy buffers halved memory per request but did not improve speed, so it was left out.
- Adding backends doesn't raise throughput here, because they share the same CPU as the balancer and the load generator. Spreading the backends across machines would.

To reproduce, start the backends and the balancer as in "Run it" (add a third backend to the config for the 3-backend rows), then:

```sh
go run ./cmd/loadtest -url http://localhost:8080 -c 32 -d 10s
```
