package jsonparse

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
	"go.uber.org/zap"
)

// benchPayloads mirrors benchmarks/tools/payloads.ts.
func benchPayloads() []struct {
	name string
	body []byte
} {
	doc := func(n int) []byte {
		items := make([]map[string]any, n)
		for i := range items {
			items[i] = map[string]any{"id": i, "label": fmt.Sprintf("item-%d", i), "price": float64(i%10000) / 100, "tags": []string{"a", "b", "c"}}
		}
		b, _ := json.Marshal(map[string]any{"user": map[string]any{"name": "alice", "id": 42}, "ref": "refs/heads/main", "items": items})
		return b
	}
	large := doc(11500)
	return []struct {
		name string
		body []byte
	}{
		{"small", doc(2)},
		{"medium", doc(180)},
		{"large", large},
		{"nonjson", []byte("user=alice&ref=refs%2Fheads%2Fmain&" + strings.Repeat("x", 200))},
		{"nonjson-large", bytes.Repeat([]byte("A"), len(large))},
		{"empty", nil},
	}
}

// BenchmarkServeHTTP compares a route without the plugin ("none") against
// json_parse in lenient and strict mode. The next handler reads the body and
// resolves {json.user.name}, like a reverse_proxy with header_up would.
func BenchmarkServeHTTP(b *testing.B) {
	next := caddyhttp.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
		repl := r.Context().Value(caddy.ReplacerCtxKey).(*caddy.Replacer)
		_ = repl.ReplaceAll("{json.user.name}", "")
		_, err := io.Copy(io.Discard, r.Body)
		return err
	})
	modes := []struct {
		name string
		h    caddyhttp.MiddlewareHandler
	}{
		{"none", nil},
		{"lenient", JSONParse{log: zap.NewNop()}},
		{"strict", JSONParse{Strict: true, log: zap.NewNop()}},
	}
	for _, p := range benchPayloads() {
		for _, m := range modes {
			b.Run(p.name+"/"+m.name, func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(len(p.body)))
				for b.Loop() {
					r := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(p.body))
					r = r.WithContext(context.WithValue(r.Context(), caddy.ReplacerCtxKey, caddy.NewReplacer()))
					w := httptest.NewRecorder()
					if m.h == nil {
						_ = next.ServeHTTP(w, r)
					} else {
						_ = m.h.ServeHTTP(w, r, next)
					}
				}
			})
		}
	}
}
