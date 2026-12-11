#!/usr/bin/env bash
# caddy-json-parse benchmark: ./bench.sh   (~1 minute once images are cached)
#
# Runs entirely in podman. Every container joins one pod; NO port is published
# to the host, so nothing collides with software already running there.
#
#   plain   official caddy image           caddy/plain.caddyfile   (70xx)
#   plugin  caddy + json_parse built from  caddy/plugin.caddyfile  (80xx, every rule in one file)
#           THIS checkout with xcaddy
#   runner  benchmarks/runner (Go, stdlib only): echo upstreams, checks, and load
#           on every endpoint of both containers at the same time
#   go test -bench on the plugin package (micro-benchmarks)
#
# Knobs (env):
#   CADDY_VERSION=2.11.9   GO_VERSION=1.26 (>= 1.26)   CADDY_PROCS=2 (GOMAXPROCS)
#   DURATION=3s  WARMUP=500ms  RATE_SCALE=1   per load phase
#   GO_BENCHTIME=100ms     SKIP_GOBENCH=1     REBUILD=1 (no build cache)
#   TOKEN=example-verify-token
set -euo pipefail

CADDY_VERSION=${CADDY_VERSION:-2.11.9}
GO_VERSION=${GO_VERSION:-1.26}
CADDY_PROCS=${CADDY_PROCS:-2}
DURATION=${DURATION:-3s}
WARMUP=${WARMUP:-500ms}
RATE_SCALE=${RATE_SCALE:-1}
GO_BENCHTIME=${GO_BENCHTIME:-100ms}
TOKEN=${TOKEN:-example-verify-token}

BENCH=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
REPO=$(dirname "$BENCH")
RUN=$BENCH/results/$(date +%Y%m%d-%H%M%S)
POD=cjp-bench-$$
PLAIN_IMAGE=docker.io/library/caddy:${CADDY_VERSION}-alpine
GO_IMAGE=docker.io/library/golang:${GO_VERSION}-alpine
PLUGIN_IMAGE=localhost/cjp-bench/caddy-json-parse:${CADDY_VERSION}-go${GO_VERSION}
RUN_OPTS=(--rm --security-opt label=disable)
GO_CACHE=(-v cjp-bench-gomod:/go/pkg/mod -v cjp-bench-gocache:/root/.cache/go-build -e GOTOOLCHAIN=local -e GOFLAGS=-buildvcs=false)

log() { printf '\033[1;34m==>\033[0m %s\n' "$*" >&2; }
die() { printf '\033[1;31merror:\033[0m %s\n' "$*" >&2; exit 1; }

command -v podman >/dev/null || die "podman is required"
IFS=. read -r gmaj gmin _ <<<"$GO_VERSION"
(( gmaj > 1 || (gmaj == 1 && ${gmin:-0} >= 26) )) || die "GO_VERSION must be >= 1.26 (got $GO_VERSION)"

SECONDS=0
mkdir -p "$RUN"
cleanup() { podman pod rm -f -t 0 "$POD" >/dev/null 2>&1 || true; }
trap cleanup EXIT INT TERM

# images: pull only what is missing; plugin build is cached unless Go sources change
for img in "$PLAIN_IMAGE" "$GO_IMAGE"; do
  podman image exists "$img" || { log "pulling $img"; podman pull -q "$img" >/dev/null; }
done
log "building plugin image from local source (cached unless *.go/go.mod changed)"
nocache=(); [[ ${REBUILD:-0} == 1 ]] && nocache=(--no-cache)
podman build -q "${nocache[@]}" --build-arg CADDY_VERSION="$CADDY_VERSION" --build-arg GO_VERSION="$GO_VERSION" \
  --ignorefile "$BENCH/caddy/plugin.containerignore" -t "$PLUGIN_IMAGE" \
  -f "$BENCH/caddy/Containerfile.plugin" "$REPO" >/dev/null || die "plugin image build failed"

# pod with both caddy containers running side by side
log "starting pod $POD (no published ports)"
podman pod create --name "$POD" >/dev/null
declare -A CG
for c in plain plugin; do
  img=$PLUGIN_IMAGE; [[ $c == plain ]] && img=$PLAIN_IMAGE
  podman run -d --security-opt label=disable --pod "$POD" --name "$POD-$c" -e GOMAXPROCS="$CADDY_PROCS" \
    -e TOKEN="$TOKEN" -v "$BENCH/caddy:/conf:ro" \
    "$img" caddy run --adapter caddyfile --config "/conf/$c.caddyfile" >/dev/null
  CG[$c]=/sys/fs/cgroup$(podman inspect --format '{{.State.CgroupPath}}' "$POD-$c")
  [[ -r ${CG[$c]}/cpu.stat ]] || die "cannot read cgroup of $c (${CG[$c]})"
done

meta_plain="caddy $(podman run "${RUN_OPTS[@]}" "$PLAIN_IMAGE" caddy version | cut -d' ' -f1) (official image)"
meta_plugin="caddy $(podman run "${RUN_OPTS[@]}" "$PLUGIN_IMAGE" caddy version | cut -d' ' -f1) + json_parse from local $(git -C "$REPO" describe --always --dirty 2>/dev/null || echo checkout), built with go $GO_VERSION"
meta_host="$(lscpu | sed -n 's/^Model name: *//p' | head -1), $(nproc) threads; caddy GOMAXPROCS=$CADDY_PROCS"

log "running checks + load (runner, go $GO_VERSION)"
status=0
podman run "${RUN_OPTS[@]}" --pod "$POD" "${GO_CACHE[@]}" \
  -v "$BENCH/runner:/src:ro" -v "$RUN:/results" -v "${CG[plain]}:/cg/plain:ro" -v "${CG[plugin]}:/cg/plugin:ro" \
  -e DURATION="$DURATION" -e WARMUP="$WARMUP" -e RATE_SCALE="$RATE_SCALE" -e CADDY_PROCS="$CADDY_PROCS" \
  -e TOKEN="$TOKEN" -e META_PLAIN="$meta_plain" -e META_PLUGIN="$meta_plugin" -e META_HOST="$meta_host" \
  -w /src "$GO_IMAGE" go run . >/dev/null || status=$?
cleanup
[[ -s $RUN/report.md ]] || die "runner produced no report (exit $status)"

if [[ ${SKIP_GOBENCH:-0} != 1 ]]; then
  log "go test -bench (benchtime $GO_BENCHTIME)"
  {
    printf '## Go micro-benchmarks (`go test -bench`, go %s)\n\n```\n' "$GO_VERSION"
    podman run "${RUN_OPTS[@]}" "${GO_CACHE[@]}" -v "$REPO:/src:ro" -w /src "$GO_IMAGE" \
      go test -run '^$' -bench BenchmarkServeHTTP -benchmem -benchtime "$GO_BENCHTIME" . 2>&1 | grep -E '^(Benchmark|goos|goarch|cpu|ok|FAIL)'
    printf '```\n'
  } >>"$RUN/report.md"
fi

cat "$RUN/report.md"
log "done in ${SECONDS}s, report: $RUN/report.md"
exit "$status"
