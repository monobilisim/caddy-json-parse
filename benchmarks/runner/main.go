// Command runner drives the caddy-json-parse benchmark inside the podman pod.
//
// It starts the echo upstreams, runs the functional and example checks, then
// loads every endpoint of both Caddy containers (plain and plugin) at the same
// time and at the same rate, phase by phase, reading each container's CPU and
// memory from its cgroup (mounted read-only at /cg/<container>).
// Standard library only.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

var (
	phaseDur  = envDuration("DURATION", 3*time.Second)
	warmupDur = envDuration("WARMUP", 500*time.Millisecond)
	rateScale = envFloat("RATE_SCALE", 1)
	token     = envStr("TOKEN", "example-verify-token")
	results   = envStr("RESULTS", "/results")
	client    = &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			MaxIdleConns: 4096, MaxIdleConnsPerHost: 1024, DisableCompression: true,
			DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		},
	}
)

// route is one endpoint, served by both containers on different ports.
type route struct {
	Name  string
	Kind  string // respond | proxy | webhook
	Plain int
	Plug  int
}

var routes = []route{
	{"respond, lenient", "respond", 7080, 8080},
	{"proxy, lenient", "proxy", 7081, 8081},
	{"respond, strict", "respond", 7082, 8082},
	{"proxy, strict", "proxy", 7083, 8083},
	{"webhook router", "webhook", 7090, 8090},
}

var containers = []string{"plain", "plugin"}

func (r route) port(c string) int {
	if c == "plain" {
		return r.Plain
	}
	return r.Plug
}

func main() {
	start := time.Now()
	startEcho()
	for _, r := range routes {
		for _, c := range containers {
			waitReady(r.port(c))
		}
	}
	idle := map[string]int64{}
	for _, c := range containers {
		idle[c] = readInt(c, "memory.current")
	}

	rep := &report{}
	rep.header()
	exampleOK := rep.example(runExample())
	rep.functional(runFunctional())

	fmt.Fprintf(os.Stderr, "==> load: %d phases x (%s + %s warmup), %d endpoints x %d containers at once\n",
		len(phases), phaseDur, warmupDur, len(routes), len(containers))
	rep.p("## Load: every endpoint at the same time")
	rep.p("")
	rep.p("Each phase sends the same open-loop rate to **every** endpoint of **both** containers at once")
	rep.p("(%d endpoints x 2 containers). The webhook router always gets a realistic mix", len(routes))
	rep.p("(messages to line A/B, delivery receipts, non-JSON, unknown number). CPU and memory come from")
	rep.p("each container's cgroup (CPU 1.00 = one full core). Latency in ms. Caddy GOMAXPROCS=%s.", envStr("CADDY_PROCS", "?"))
	rep.p("")
	rep.p("Idle memory before any traffic: plain %s MB, plugin %s MB.", mb(idle["plain"]), mb(idle["plugin"]))
	rep.p("")
	for _, ph := range phases {
		fmt.Fprintf(os.Stderr, "==>   phase %s\n", ph.Name)
		rep.load(ph, runPhase(ph))
	}
	rep.p("_runner wall time: %s_", time.Since(start).Round(100*time.Millisecond))
	rep.p("")

	md := rep.String()
	_ = os.WriteFile(results+"/report.md", []byte(md), 0o644)
	fmt.Print(md)
	if !exampleOK {
		fmt.Fprintln(os.Stderr, "example checks failed")
		os.Exit(1)
	}
}

// ---------------------------------------------------------------- upstreams

func startEcho() {
	for name, addr := range map[string]string{"A": "127.0.0.1:9000", "B": "127.0.0.1:9001"} {
		h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n, _ := io.Copy(io.Discard, r.Body)
			w.Header().Set("X-Body-Len", strconv.FormatInt(n, 10))
			w.Header().Set("X-Upstream", name)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"upstream": name, "path": r.URL.Path, "len": n,
				"phone": r.Header.Get("X-Phone"), "type": r.Header.Get("X-Msg-Type"),
				"from": r.Header.Get("X-From"), "user": r.Header.Get("X-Json-User"),
			})
		})
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			fatal("echo %s: %v", addr, err)
		}
		go http.Serve(ln, h)
	}
}

func waitReady(port int) {
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 200*time.Millisecond); err == nil {
			c.Close()
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	fatal("caddy port %d not ready", port)
}

// ------------------------------------------------------------------ requests

type req struct {
	Method, Path, CType string
	Body                []byte
	Chunked             bool
}

type resp struct {
	Status   int
	Body     string
	Upstream map[string]any // decoded echo response, nil if not proxied
	BodyLen  int            // X-Body-Len seen by the upstream, -1 if none
}

func do(port int, q req) (resp, error) {
	method := q.Method
	if method == "" {
		method = http.MethodPost
	}
	path := q.Path
	if path == "" {
		path = "/"
	}
	var body io.Reader = http.NoBody
	if q.Body != nil {
		body = bytes.NewReader(q.Body)
		if q.Chunked {
			body = io.MultiReader(bytes.NewReader(q.Body)) // hides the length -> chunked
		}
	}
	r, err := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), body)
	if err != nil {
		return resp{}, err
	}
	if q.CType != "" {
		r.Header.Set("Content-Type", q.CType)
	}
	res, err := client.Do(r)
	if err != nil {
		return resp{}, err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	out := resp{Status: res.StatusCode, Body: string(b), BodyLen: -1}
	if v := res.Header.Get("X-Body-Len"); v != "" {
		out.BodyLen, _ = strconv.Atoi(v)
		_ = json.Unmarshal(b, &out.Upstream)
	}
	return out, nil
}

// ------------------------------------------------------------------- helpers

func readInt(container, file string) int64 {
	b, err := os.ReadFile("/cg/" + container + "/" + file)
	if err != nil {
		fatal("read cgroup: %v", err)
	}
	v, _ := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	return v
}

func cpuUsec(container string) int64 {
	b, err := os.ReadFile("/cg/" + container + "/cpu.stat")
	if err != nil {
		fatal("read cgroup: %v", err)
	}
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "usage_usec "); ok {
			n, _ := strconv.ParseInt(v, 10, 64)
			return n
		}
	}
	return 0
}

func envStr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func envDuration(k string, d time.Duration) time.Duration {
	if v, err := time.ParseDuration(os.Getenv(k)); err == nil {
		return v
	}
	return d
}

func envFloat(k string, d float64) float64 {
	if v, err := strconv.ParseFloat(os.Getenv(k), 64); err == nil {
		return v
	}
	return d
}

func mb(b int64) string { return fmt.Sprintf("%.1f", float64(b)/1048576) }

func fatal(f string, a ...any) {
	fmt.Fprintf(os.Stderr, "runner: "+f+"\n", a...)
	os.Exit(2)
}
