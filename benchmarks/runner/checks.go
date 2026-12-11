package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// ------------------------------------------------------------------ payloads

func doc(n int) []byte {
	items := make([]map[string]any, n)
	for i := range items {
		items[i] = map[string]any{"id": i, "label": fmt.Sprintf("item-%d", i), "price": float64(i%10000) / 100, "tags": []string{"a", "b", "c"}}
	}
	b, _ := json.Marshal(map[string]any{"user": map[string]any{"name": "alice", "id": 42}, "ref": "refs/heads/main", "items": items})
	return b
}

var (
	small    = doc(2)     // ~190 B
	medium   = doc(180)   // ~11 KB
	large    = doc(11500) // ~770 KB
	payloads = []struct {
		Name string
		Body []byte
	}{
		{"small.json", small},
		{"medium.json", medium},
		{"large.json", large},
		{"nonjson (form)", []byte("user=alice&ref=refs%2Fheads%2Fmain&" + strings.Repeat("x", 200))},
		{"nonjson-large", bytes.Repeat([]byte("A"), len(large))},
		{"truncated.json", small[:len(small)-5]},
		{"empty", []byte{}},
	}
)

// WhatsApp Business Manager webhook bodies. All values are fake.
func waMessage(phone, typ, from string) []byte {
	msg := map[string]any{"from": from, "id": "wamid.TEST", "timestamp": "1700000000", "type": typ}
	if typ == "text" {
		msg["text"] = map[string]any{"body": "merhaba"}
	} else {
		msg[typ] = map[string]any{"id": "media-1"}
	}
	b, _ := json.Marshal(map[string]any{
		"object": "whatsapp_business_account",
		"entry": []any{map[string]any{"id": "000000000000000", "changes": []any{map[string]any{
			"field": "messages",
			"value": map[string]any{
				"messaging_product": "whatsapp",
				"metadata":          map[string]any{"display_phone_number": phone, "phone_number_id": "100000000000001"},
				"contacts":          []any{map[string]any{"profile": map[string]any{"name": "Test User"}, "wa_id": from}},
				"messages":          []any{msg},
			},
		}}}},
	})
	return b
}

func waReceipt(phone, status string) []byte {
	b, _ := json.Marshal(map[string]any{
		"object": "whatsapp_business_account",
		"entry": []any{map[string]any{"id": "0", "changes": []any{map[string]any{"field": "messages", "value": map[string]any{
			"metadata": map[string]any{"display_phone_number": phone},
			"statuses": []any{map[string]any{"id": "wamid.TEST", "status": status, "recipient_id": "15559990001"}},
		}}}}},
	})
	return b
}

const ctJSON = "application/json"

// ----------------------------------------------------------- functional

type funcRow struct {
	Payload string
	Sent    int
	Res     map[string]resp // key: "<container> <route>"
}

func runFunctional() []funcRow {
	var rows []funcRow
	cases := append([]struct {
		Name string
		Body []byte
	}{}, payloads...)
	for _, p := range cases {
		rows = append(rows, functionalRow(p.Name, req{CType: ctJSON, Body: p.Body}, len(p.Body)))
	}
	nj := payloads[3].Body
	rows = append(rows, functionalRow("nonjson (chunked)", req{CType: ctJSON, Body: nj, Chunked: true}, len(nj)))
	rows = append(rows, functionalRow("GET, no body", req{Method: "GET"}, 0))
	return rows
}

func functionalRow(name string, q req, sent int) funcRow {
	row := funcRow{Payload: name, Sent: sent, Res: map[string]resp{}}
	for _, c := range containers {
		for _, r := range routes[:4] {
			res, err := do(r.port(c), q)
			if err != nil {
				res = resp{Status: 0, Body: err.Error(), BodyLen: -1}
			}
			row.Res[c+" "+r.Name] = res
		}
	}
	return row
}

// -------------------------------------------------------------- example

type exCase struct {
	Name                 string
	Q                    req
	Status               int
	Body, Upstream, Path string
	Type, From           string
	Intact               bool
}

type exResult struct {
	exCase
	Got  resp
	Errs []string
}

func runExample() []exResult {
	big := waMessage("15550000001", "text", "15559990001")
	big = append(big[:len(big)-1], []byte(`,"pad":"`+strings.Repeat("x", 1100*1024)+`"}`)...)
	wa := "/webhook"
	cases := []exCase{
		{Name: "verify handshake, good token", Q: req{Method: "GET", Path: wa + "?hub.mode=subscribe&hub.verify_token=" + token + "&hub.challenge=1158201444"}, Status: 200, Body: "1158201444"},
		{Name: "verify handshake, bad token", Q: req{Method: "GET", Path: wa + "?hub.mode=subscribe&hub.verify_token=wrong&hub.challenge=1"}, Status: 403},
		{Name: "plain GET", Q: req{Method: "GET", Path: wa}, Status: 403},
		{Name: "POST text/plain", Q: req{Path: wa, CType: "text/plain", Body: waMessage("15550000001", "text", "15559990001")}, Status: 415},
		{Name: "POST without Content-Type", Q: req{Path: wa, Body: []byte("a=1")}, Status: 415},
		{Name: "POST broken JSON", Q: req{Path: wa, CType: ctJSON, Body: []byte(`{"object":"whatsapp_business_account",`)}, Status: 400},
		{Name: "POST empty JSON body", Q: req{Path: wa, CType: ctJSON, Body: []byte{}}, Status: 400},
		{Name: "POST JSON over max_size (1.1 MB)", Q: req{Path: wa, CType: ctJSON, Body: big}, Status: 413},
		{Name: "wrong object type", Q: req{Path: wa, CType: ctJSON, Body: []byte(`{"object":"page","entry":[]}`)}, Status: 422},
		{Name: "delivery receipt: ack, not forwarded", Q: req{Path: wa, CType: ctJSON, Body: waReceipt("15550000001", "delivered")}, Status: 200, Body: "ack"},
		{Name: "text message line A -> upstream A", Q: req{Path: wa, CType: "application/json; charset=utf-8", Body: waMessage("15550000001", "text", "15559990001")}, Status: 200, Upstream: "A", Path: "/callback", Type: "text", From: "15559990001", Intact: true},
		{Name: "image message line B -> upstream B", Q: req{Path: wa, CType: ctJSON, Body: waMessage("15550000002", "image", "15559990002")}, Status: 200, Upstream: "B", Path: "/hooks/+15550000002", Type: "image", Intact: true},
		{Name: "unknown line", Q: req{Path: wa, CType: ctJSON, Body: waMessage("15550000009", "text", "15559990001")}, Status: 404},
		{Name: "other path GET -> default upstream", Q: req{Method: "GET", Path: "/health"}, Status: 200, Upstream: "A", Path: "/health"},
		{Name: "other path non-JSON POST -> default upstream", Q: req{Path: "/upload", CType: "text/plain", Body: []byte("not json at all")}, Status: 200, Upstream: "A", Path: "/upload", Intact: true},
	}
	var out []exResult
	for _, c := range cases {
		got, err := do(8090, c.Q)
		r := exResult{exCase: c, Got: got}
		if err != nil {
			r.Errs = append(r.Errs, err.Error())
		}
		str := func(k string) string { s, _ := got.Upstream[k].(string); return s }
		if got.Status != c.Status {
			r.Errs = append(r.Errs, fmt.Sprintf("status %d != %d", got.Status, c.Status))
		}
		if c.Body != "" && got.Body != c.Body {
			r.Errs = append(r.Errs, fmt.Sprintf("body %q != %q", trunc(got.Body, 40), c.Body))
		}
		if c.Upstream != "" && str("upstream") != c.Upstream {
			r.Errs = append(r.Errs, fmt.Sprintf("upstream %q != %q", str("upstream"), c.Upstream))
		}
		if c.Path != "" && str("path") != c.Path {
			r.Errs = append(r.Errs, fmt.Sprintf("path %q != %q", str("path"), c.Path))
		}
		if c.Type != "" && str("type") != c.Type {
			r.Errs = append(r.Errs, fmt.Sprintf("X-Msg-Type %q != %q", str("type"), c.Type))
		}
		if c.From != "" && str("from") != c.From {
			r.Errs = append(r.Errs, fmt.Sprintf("X-From %q != %q", str("from"), c.From))
		}
		if c.Intact && got.BodyLen != len(c.Q.Body) {
			r.Errs = append(r.Errs, fmt.Sprintf("upstream got %d B, sent %d B", got.BodyLen, len(c.Q.Body)))
		}
		out = append(out, r)
	}
	return out
}

func trunc(s string, n int) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), "\n", " ")
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}
