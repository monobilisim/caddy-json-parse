# Benchmarks

```sh
./benchmarks/bench.sh
```

Takes about 30 seconds once images are cached. The first run builds Caddy with xcaddy, which takes about 2 minutes.
Requirements: `podman` and `bash`. Everything else runs in containers.

## What it does

| piece | what |
|---|---|
| `plain` container | official `caddy:<CADDY_VERSION>-alpine` image, [`caddy/plain.caddyfile`](caddy/plain.caddyfile) |
| `plugin` container | same Caddy version built with xcaddy from **this checkout** (uncommitted changes included), [`caddy/plugin.caddyfile`](caddy/plugin.caddyfile): **every rule in one file** |
| [`runner/`](runner) | Go program (stdlib only, `GO_VERSION` >= 1.26) that runs the echo upstreams and the checks, then the load test |
| `go test -bench` | [`../jsonparse_bench_test.go`](../jsonparse_bench_test.go): handler cost without HTTP/network noise |

All containers share one podman pod. **No port is published to the host**, so the benchmark
cannot collide with anything already listening on your machine.

Endpoints. `plain` serves the same set without `json_parse`, so both containers get identical traffic.

| plugin port | plain port | rule |
|---|---|---|
| 8080 | 7080 | `json_parse` + `respond "user={json.user.name}"` |
| 8081 | 7081 | `json_parse` + `reverse_proxy` (+ `header_up X-Json-User {json.user.name}`) |
| 8082 | 7082 | `json_parse strict` + `respond` |
| 8083 | 7083 | `json_parse strict` + `reverse_proxy` |
| 8090 | 7090 | webhook router relaying WhatsApp Business Manager webhooks (example in the main README) |

The run has three parts:

1. **Webhook router checks**: 15 requests that cover every branch of the :8090 config (handshake, 403, 415, 400, 413, 422, ack, line A/B routing, 404, default upstream). The script fails if any of them fails.
2. **Single request per payload**: status code and the bytes the upstream actually received, for every payload on every endpoint.
3. **Load**: five phases (small/medium/large JSON, non-JSON, empty body). In each phase **all 10 endpoints get traffic at the same time** at a fixed open-loop rate. CPU and memory are read from each container's cgroup (`cpu.stat`, `memory.current`).

Knobs: `CADDY_VERSION=2.11.9 GO_VERSION=1.26 CADDY_PROCS=2 DURATION=3s WARMUP=500ms RATE_SCALE=1 GO_BENCHTIME=100ms SKIP_GOBENCH=1 REBUILD=1`.
Each run writes its report to `benchmarks/results/<timestamp>/report.md` (git-ignored).

## Results

Caddy v2.11.9, plugin at local `1c75e03`, go 1.26, Intel i5-10210U laptop (4C/8T), Caddy `GOMAXPROCS=2`.
This is one run on a laptop with other work going on, so differences under about 10% are noise.

### 1. Resource use with and without the plugin

Container totals while all 5 endpoints are under load at the same time:

| body | rate per container | CPU µs/req plain → plugin | CPU cores plain → plugin | memory max plain → plugin |
|---|--:|--:|--:|--:|
| small JSON, ~190 B | 2000 req/s | 320 → 351 (**+10%**) | 0.64 → 0.70 | 17.3 → 17.3 MB |
| medium JSON, ~11 KB | 750 req/s | 353 → 993 (**2.8×**) | 0.26 → 0.74 | 17.6 → 18.1 MB |
| large JSON, ~770 KB | 41 req/s | 925 → 41 106 (**44×**) | 0.04 → **1.67 of 2** | 18.8 → **176.8 MB** |
| non-JSON, ~235 B | 2000 req/s | 367 → 414 (+13%) | 0.73 → 0.83 | 18.1 → 27.5 MB |
| empty body | 2000 req/s | 314 → 310 (same) | 0.63 → 0.62 | 19.3 → 21.6 MB |

Idle memory is the same: 10.8 MB plain, 11.0 MB plugin.

The cost grows with body size. `json_parse` decodes the **whole body** into `map[string]any`,
even if you only read one field. The Go benchmark puts the decode at **~26 MB/s per core**.
A 770 KB body costs ~30 ms of CPU and **~12 MB of allocations (15× the body)** across 218k allocations.
For small webhook-style payloads (a few hundred bytes) the overhead is small.

### 2. Non-JSON bodies under load

Behavior depends on the mode. It is the same under load as for a single request, and it is not intermittent:

| | `respond` after `json_parse` | `reverse_proxy` after `json_parse` |
|---|---|---|
| lenient (default) | 200; `{json.*}` stays **literal text** (`user={json.user.name}`) | **502 on every request** (`ContentLength=235 with Body length 0`). With chunked bodies it returns 200, but the **upstream receives 0 bytes** |
| strict | 400 | 400; nothing reaches the upstream |

Under 400 req/s of non-JSON per endpoint: 1200/1200 requests on the lenient proxy endpoint got 502.
Strict mode rejected with 400 at p50 0.76 ms, faster than the plain proxy, which still forwards the body.
Detecting bad JSON is cheap: the decoder fails on the first bytes (+2–4 µs in the Go benchmark, even for a 770 KB non-JSON body).

The cause is in `newReplacerFunc` (`parser.go`): when decoding fails it returns before it restores
`r.Body`. The bytes already read are lost.

Other things this showed:

- **Empty body and `GET`**: strict answers **400**. If `json_parse strict` runs on a route that also gets GETs (for example a webhook verification handshake), match those requests before `json_parse`, as the example router does.
- **Oversized bodies**: with `request_body { max_size 1MB }`, Caddy answers 413 before `json_parse` reads anything.

### 3. Request latency (ms, p50 / p99)

| body | endpoint | plain | plugin |
|---|---|--:|--:|
| small JSON | respond | 0.54 / 2.32 | 0.60 / 2.46 |
| small JSON | proxy | 0.91 / 3.60 | 0.98 / 3.68 |
| medium JSON | respond | 0.62 / 2.75 | 1.69 / 4.69 |
| medium JSON | proxy | 0.93 / 3.55 | 2.36 / 5.90 |
| large JSON | respond | 2.91 / 5.57 | **101.65 / 260.13** |
| large JSON | proxy | 4.76 / 10.37 | **152.30 / 455.92** |
| large JSON | webhook router (small bodies!) | 2.95 / 8.63 | **34.69 / 146.63** |
| non-JSON | proxy, lenient | 1.23 / 5.97 (200) | 1.39 / 6.29 (**502**) |

Small payloads add about +0.06 ms at p50. The bigger risk is **CPU contention**. In the large-JSON
phase the webhook router only received small bodies, yet its p50 went from 3 ms to 35 ms, because the
same Caddy process was busy parsing big bodies on other routes. One route that parses large JSON
slows down **every** site on that Caddy instance.

## Recommendations

1. Use `json_parse strict`, or put a `Content-Type` matcher in front of `json_parse`, whenever a `reverse_proxy` comes after it.
2. Cap the body before parsing: `request_body { max_size … }`.
3. Run `json_parse` only on the routes that need it (inside `handle`/`route` with matchers), never site-wide.
