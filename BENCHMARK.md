# caddy-json-parse benchmark

- date: 2026-12-11T07:23:42Z
- plain: caddy v2.11.9 (official image)
- plugin: caddy v2.11.9 + json_parse from local 1c75e03-dirty, built with go 1.26
- host: Intel(R) Core(TM) i5-10210U CPU @ 1.60GHz, 8 threads; caddy GOMAXPROCS=2

## Webhook router checks (`benchmarks/caddy/plugin.caddyfile` :8090): 15/15 passed

| result | case | status | upstream | upstream path | sent B | upstream got B |
|---|---|--:|---|---|--:|--:|
| ok | verify handshake, good token | 200 | - | - | 0 | - |
| ok | verify handshake, bad token | 403 | - | - | 0 | - |
| ok | plain GET | 403 | - | - | 0 | - |
| ok | POST text/plain | 415 | - | - | 420 | - |
| ok | POST without Content-Type | 415 | - | - | 3 | - |
| ok | POST broken JSON | 400 | - | - | 38 | - |
| ok | POST empty JSON body | 400 | - | - | 0 | - |
| ok | POST JSON over max_size (1.1 MB) | 413 | - | - | 1126829 | - |
| ok | wrong object type | 422 | - | - | 28 | - |
| ok | delivery receipt: ack, not forwarded | 200 | - | - | 235 | - |
| ok | text message line A -> upstream A | 200 | A | /callback | 420 | 420 |
| ok | image message line B -> upstream B | 200 | B | /hooks/+15550000002 | 420 | 420 |
| ok | unknown line | 404 | - | - | 420 | - |
| ok | other path GET -> default upstream | 200 | A | /health | 0 | 0 |
| ok | other path non-JSON POST -> default upstream | 200 | A | /upload | 15 | 15 |

## Single request per payload

`respond` cells: status and body. `proxy` cells: status and the bytes the upstream actually received.

| payload | sent B | plain respond | plain proxy | lenient respond | lenient proxy | strict respond | strict proxy |
|---|--:|---|---|---|---|---|---|
| small.json | 184 | 200 `user=static` | 200, got 184 B | 200 `user=alice` | 200, got 184 B | 200 `user=alice` | 200, got 184 B |
| medium.json | 11345 | 200 `user=static` | 200, got 11345 B | 200 `user=alice` | 200, got 11345 B | 200 `user=alice` | 200, got 11345 B |
| large.json | 767967 | 200 `user=static` | 200, got 767967 B | 200 `user=alice` | 200, got 767967 B | 200 `user=alice` | 200, got 767967 B |
| nonjson (form) | 235 | 200 `user=static` | 200, got 235 B | 200 `user={json.user.name}` | 502 | 400 | 400 |
| nonjson-large | 767967 | 200 `user=static` | 200, got 767967 B | 200 `user={json.user.name}` | 502 | 400 | 400 |
| truncated.json | 179 | 200 `user=static` | 200, got 179 B | 200 `user={json.user.name}` | 502 | 400 | 400 |
| empty | 0 | 200 `user=static` | 200, got 0 B | 200 `user={json.user.name}` | 200, got 0 B | 400 | 400 |
| nonjson (chunked) | 235 | 200 `user=static` | 200, got 235 B | 200 `user={json.user.name}` | 200, got 0 B | 400 | 400 |
| GET, no body | 0 | 200 `user=static` | 200, got 0 B | 200 `user={json.user.name}` | 200, got 0 B | 400 | 400 |

## Load: every endpoint at the same time

Each phase sends the same open-loop rate to **every** endpoint of **both** containers at once
(5 endpoints x 2 containers). The webhook router always gets a realistic mix
(messages to line A/B, delivery receipts, non-JSON, unknown number). CPU and memory come from
each container's cgroup (CPU 1.00 = one full core). Latency in ms. Caddy GOMAXPROCS=2.

Idle memory before any traffic: plain 11.8 MB, plugin 11.1 MB.

### small.json (~190 B): 400 req/s per endpoint

| container | req/s | CPU cores | CPU µs/req | mem avg MB | mem max MB |
|---|--:|--:|--:|--:|--:|
| plain | 2000 | 0.61 | 306 | 17.4 | 18.6 |
| plugin | 2000 | 0.68 | 341 | 17.0 | 17.7 |

| endpoint | container | p50 | p95 | p99 | max | status codes | body intact | dropped/err |
|---|---|--:|--:|--:|--:|---|--:|--:|
| respond, lenient | plain | 0.54 | 2.21 | 4.12 | 9.99 | 200×1200 | - | 0/0 |
| respond, lenient | plugin | 0.59 | 2.46 | 4.37 | 6.96 | 200×1200 | - | 0/0 |
| proxy, lenient | plain | 0.90 | 3.41 | 6.13 | 9.39 | 200×1200 | 100.0% | 0/0 |
| proxy, lenient | plugin | 0.99 | 3.65 | 6.41 | 11.15 | 200×1200 | 100.0% | 0/0 |
| respond, strict | plain | 0.53 | 2.26 | 4.13 | 9.08 | 200×1200 | - | 0/0 |
| respond, strict | plugin | 0.60 | 2.38 | 4.12 | 7.14 | 200×1200 | - | 0/0 |
| proxy, strict | plain | 0.95 | 3.53 | 6.72 | 9.52 | 200×1200 | 100.0% | 0/0 |
| proxy, strict | plugin | 1.00 | 3.73 | 7.23 | 11.98 | 200×1200 | 100.0% | 0/0 |
| webhook router | plain | 0.90 | 3.51 | 6.65 | 12.02 | 200×1200 | - | 0/0 |
| webhook router | plugin | 0.83 | 3.48 | 5.84 | 12.36 | 200×800 404×200 415×200 | - | 0/0 |

### medium.json (~11 KB): 150 req/s per endpoint

| container | req/s | CPU cores | CPU µs/req | mem avg MB | mem max MB |
|---|--:|--:|--:|--:|--:|
| plain | 751 | 0.27 | 354 | 18.0 | 18.4 |
| plugin | 751 | 0.71 | 951 | 18.0 | 19.0 |

| endpoint | container | p50 | p95 | p99 | max | status codes | body intact | dropped/err |
|---|---|--:|--:|--:|--:|---|--:|--:|
| respond, lenient | plain | 0.63 | 2.31 | 3.27 | 5.06 | 200×451 | - | 0/0 |
| respond, lenient | plugin | 1.58 | 3.58 | 5.05 | 6.92 | 200×451 | - | 0/0 |
| proxy, lenient | plain | 0.86 | 3.02 | 4.29 | 6.05 | 200×451 | 100.0% | 0/0 |
| proxy, lenient | plugin | 2.13 | 4.45 | 5.80 | 8.22 | 200×451 | 100.0% | 0/0 |
| respond, strict | plain | 0.60 | 2.35 | 3.05 | 4.72 | 200×451 | - | 0/0 |
| respond, strict | plugin | 1.58 | 3.74 | 4.78 | 6.76 | 200×451 | - | 0/0 |
| proxy, strict | plain | 0.87 | 3.15 | 4.49 | 7.59 | 200×451 | 100.0% | 0/0 |
| proxy, strict | plugin | 2.12 | 4.44 | 5.47 | 12.46 | 200×451 | 100.0% | 0/0 |
| webhook router | plain | 0.87 | 3.08 | 3.96 | 6.82 | 200×451 | - | 0/0 |
| webhook router | plugin | 1.44 | 3.66 | 4.98 | 5.90 | 200×301 404×75 415×75 | - | 0/0 |

### large.json (~770 KB): 8 req/s per endpoint

| container | req/s | CPU cores | CPU µs/req | mem avg MB | mem max MB |
|---|--:|--:|--:|--:|--:|
| plain | 41 | 0.03 | 696 | 18.6 | 20.0 |
| plugin | 41 | 1.34 | 33086 | 58.8 | 72.2 |

| endpoint | container | p50 | p95 | p99 | max | status codes | body intact | dropped/err |
|---|---|--:|--:|--:|--:|---|--:|--:|
| respond, lenient | plain | 1.71 | 2.73 | 2.75 | 3.41 | 200×24 | - | 0/0 |
| respond, lenient | plugin | 73.22 | 89.81 | 90.38 | 110.86 | 200×24 | - | 0/0 |
| proxy, lenient | plain | 2.44 | 3.85 | 4.93 | 6.33 | 200×24 | 100.0% | 0/0 |
| proxy, lenient | plugin | 74.26 | 107.00 | 118.27 | 122.92 | 200×24 | 100.0% | 0/0 |
| respond, strict | plain | 1.83 | 3.04 | 3.20 | 3.65 | 200×24 | - | 0/0 |
| respond, strict | plugin | 74.01 | 97.19 | 100.65 | 119.06 | 200×24 | - | 0/0 |
| proxy, strict | plain | 2.39 | 3.65 | 4.49 | 5.21 | 200×24 | 100.0% | 0/0 |
| proxy, strict | plugin | 77.13 | 99.94 | 107.16 | 111.35 | 200×24 | 100.0% | 0/0 |
| webhook router | plain | 1.91 | 3.63 | 3.79 | 5.04 | 200×24 | - | 0/0 |
| webhook router | plugin | 17.01 | 58.00 | 63.13 | 89.54 | 200×16 404×4 415×4 | - | 0/0 |

### nonjson (form, ~235 B): 400 req/s per endpoint

| container | req/s | CPU cores | CPU µs/req | mem avg MB | mem max MB |
|---|--:|--:|--:|--:|--:|
| plain | 1999 | 0.71 | 354 | 18.4 | 19.2 |
| plugin | 1999 | 0.80 | 399 | 20.8 | 44.8 |

| endpoint | container | p50 | p95 | p99 | max | status codes | body intact | dropped/err |
|---|---|--:|--:|--:|--:|---|--:|--:|
| respond, lenient | plain | 0.74 | 3.19 | 5.49 | 13.02 | 200×1200 | - | 0/0 |
| respond, lenient | plugin | 0.76 | 3.46 | 8.09 | 22.68 | 200×1200 | - | 0/0 |
| proxy, lenient | plain | 1.27 | 4.94 | 8.54 | 15.78 | 200×1200 | 100.0% | 0/0 |
| proxy, lenient | plugin | 1.32 | 6.22 | 15.83 | 28.03 | 502×1200 | 0 forwarded | 0/0 |
| respond, strict | plain | 0.73 | 3.04 | 4.92 | 11.81 | 200×1200 | - | 0/0 |
| respond, strict | plugin | 0.80 | 3.39 | 8.10 | 18.77 | 400×1200 | - | 0/0 |
| proxy, strict | plain | 1.29 | 4.96 | 7.74 | 19.33 | 200×1200 | 100.0% | 0/0 |
| proxy, strict | plugin | 0.80 | 3.61 | 8.57 | 19.01 | 400×1200 | 0 forwarded | 0/0 |
| webhook router | plain | 1.27 | 5.02 | 8.52 | 15.35 | 200×1200 | - | 0/0 |
| webhook router | plugin | 1.08 | 4.88 | 10.40 | 27.91 | 200×800 404×200 415×200 | - | 0/0 |

### empty body: 400 req/s per endpoint

| container | req/s | CPU cores | CPU µs/req | mem avg MB | mem max MB |
|---|--:|--:|--:|--:|--:|
| plain | 1997 | 0.64 | 320 | 18.9 | 20.2 |
| plugin | 1997 | 0.62 | 312 | 19.7 | 20.8 |

| endpoint | container | p50 | p95 | p99 | max | status codes | body intact | dropped/err |
|---|---|--:|--:|--:|--:|---|--:|--:|
| respond, lenient | plain | 0.61 | 2.93 | 5.11 | 11.82 | 200×1200 | - | 0/0 |
| respond, lenient | plugin | 0.63 | 3.06 | 5.88 | 9.01 | 200×1200 | - | 0/0 |
| proxy, lenient | plain | 1.10 | 4.24 | 6.78 | 16.00 | 200×1200 | 100.0% | 0/0 |
| proxy, lenient | plugin | 1.13 | 4.58 | 7.52 | 13.40 | 200×1200 | 100.0% | 0/0 |
| respond, strict | plain | 0.63 | 3.00 | 4.37 | 11.50 | 200×1200 | - | 0/0 |
| respond, strict | plugin | 0.63 | 2.86 | 4.79 | 10.38 | 400×1200 | - | 0/0 |
| proxy, strict | plain | 1.10 | 4.46 | 7.45 | 15.94 | 200×1200 | 100.0% | 0/0 |
| proxy, strict | plugin | 0.60 | 3.05 | 5.32 | 9.66 | 400×1200 | 0 forwarded | 0/0 |
| webhook router | plain | 1.08 | 4.44 | 6.71 | 16.00 | 200×1200 | - | 0/0 |
| webhook router | plugin | 0.91 | 4.03 | 7.08 | 12.95 | 200×800 404×200 415×200 | - | 0/0 |

_runner wall time: 17.6s_

