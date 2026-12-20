# loadbalancer

An HTTP load balancer written in Go using only the standard library.

- **Algorithms:** `round-robin`, or `least-conn` using power of two random choices: two random healthy backends are compared and the less busy one wins, so equally idle backends share traffic
- **Active health checks:** each backend's health path is probed on an interval. Dead backends get no traffic and rejoin automatically once their checks pass again.
- **Passive failure detection and retries:** a backend that fails 3 requests in a row is marked dead without waiting for its health check. A failed request is retried on a backend that hasn't failed it yet. Only GET and HEAD requests without a body are retried, so nothing is sent twice.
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
go test -race ./...
```
