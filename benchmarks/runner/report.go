package main

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

type report struct{ b strings.Builder }

func (r *report) p(f string, a ...any) { fmt.Fprintf(&r.b, f+"\n", a...) }
func (r *report) String() string       { return r.b.String() }

func (r *report) header() {
	r.p("# caddy-json-parse benchmark")
	r.p("")
	r.p("- date: %s", time.Now().Format(time.RFC3339))
	r.p("- plain: %s", envStr("META_PLAIN", "?"))
	r.p("- plugin: %s", envStr("META_PLUGIN", "?"))
	r.p("- host: %s", envStr("META_HOST", "?"))
	r.p("")
}

func (r *report) example(rows []exResult) bool {
	ok := 0
	for _, x := range rows {
		if len(x.Errs) == 0 {
			ok++
		}
	}
	r.p("## Webhook router checks (`caddy/plugin.caddyfile` :8090): %d/%d passed", ok, len(rows))
	r.p("")
	r.p("| result | case | status | upstream | upstream path | sent B | upstream got B |")
	r.p("|---|---|--:|---|---|--:|--:|")
	for _, x := range rows {
		res := "ok"
		if len(x.Errs) > 0 {
			res = "**FAIL** " + strings.Join(x.Errs, "; ")
		}
		up, path, got := "-", "-", "-"
		if x.Got.Upstream != nil {
			up, _ = x.Got.Upstream["upstream"].(string)
			path, _ = x.Got.Upstream["path"].(string)
			got = fmt.Sprint(x.Got.BodyLen)
		}
		r.p("| %s | %s | %d | %s | %s | %d | %s |", res, x.Name, x.Got.Status, up, path, len(x.Q.Body), got)
	}
	r.p("")
	return ok == len(rows)
}

func (r *report) functional(rows []funcRow) {
	r.p("## Single request per payload")
	r.p("")
	r.p("`respond` cells: status and body. `proxy` cells: status and the bytes the upstream actually received.")
	r.p("")
	r.p("| payload | sent B | plain respond | plain proxy | lenient respond | lenient proxy | strict respond | strict proxy |")
	r.p("|---|--:|---|---|---|---|---|---|")
	cell := func(x resp, proxy bool) string {
		if proxy {
			if x.BodyLen >= 0 {
				return fmt.Sprintf("%d, got %d B", x.Status, x.BodyLen)
			}
			return fmt.Sprintf("%d", x.Status)
		}
		if x.Body == "" {
			return fmt.Sprintf("%d", x.Status)
		}
		return fmt.Sprintf("%d `%s`", x.Status, trunc(x.Body, 24))
	}
	for _, row := range rows {
		r.p("| %s | %d | %s | %s | %s | %s | %s | %s |", row.Payload, row.Sent,
			cell(row.Res["plain respond, lenient"], false), cell(row.Res["plain proxy, lenient"], true),
			cell(row.Res["plugin respond, lenient"], false), cell(row.Res["plugin proxy, lenient"], true),
			cell(row.Res["plugin respond, strict"], false), cell(row.Res["plugin proxy, strict"], true))
	}
	r.p("")
}

func (r *report) load(ph phase, res phaseResult) {
	r.p("### %s: %.0f req/s per endpoint", ph.Name, ph.Rate*rateScale)
	r.p("")
	r.p("| container | req/s | CPU cores | CPU µs/req | mem avg MB | mem max MB |")
	r.p("|---|--:|--:|--:|--:|--:|")
	for _, c := range containers {
		cs := res.Cont[c]
		r.p("| %s | %.0f | %.2f | %.0f | %s | %s |", c, float64(cs.Reqs)/res.Elapsed.Seconds(), cs.CPUCores, cs.USecPerReq, mb(cs.MemAvg), mb(cs.MemMax))
	}
	r.p("")
	r.p("| endpoint | container | p50 | p95 | p99 | max | status codes | body intact | dropped/err |")
	r.p("|---|---|--:|--:|--:|--:|---|--:|--:|")
	for _, rt := range routes {
		for _, c := range containers {
			s := res.EP[c+" "+rt.Name]
			intact := "-"
			if s.intactN > 0 {
				intact = fmt.Sprintf("%.1f%%", 100*float64(s.intactOK)/float64(s.intactN))
			} else if rt.Kind == "proxy" {
				intact = "0 forwarded"
			}
			r.p("| %s | %s | %s | %s | %s | %s | %s | %s | %d/%d |", rt.Name, c,
				msf(pct(s.lat, .50)), msf(pct(s.lat, .95)), msf(pct(s.lat, .99)), msf(pct(s.lat, 1)),
				codes(s.status), intact, s.dropped, s.errs)
		}
	}
	r.p("")
}

func msf(d time.Duration) string { return fmt.Sprintf("%.2f", float64(d.Microseconds())/1000) }

func codes(m map[int]int) string {
	var ks []int
	for k := range m {
		ks = append(ks, k)
	}
	slices.Sort(ks)
	var parts []string
	for _, k := range ks {
		parts = append(parts, fmt.Sprintf("%d×%d", k, m[k]))
	}
	return strings.Join(parts, " ")
}
