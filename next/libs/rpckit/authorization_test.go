package rpckit_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestRevocation(t *testing.T) {
	var r rpckit.Registry
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	revoked, revoke := context.WithCancel(ctx)
	defer revoke()
	if err := rpckit.Register(&r, "read", func(context.Context, struct{}) (string, error) { revoke(); return "secret", nil }); err != nil {
		t.Fatal(err)
	}
	gate := rpckit.WithAuthorization(ctx, func() bool { return revoked.Err() == nil })
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { r.ServeHTTP(w, q.WithContext(gate)) }))
	defer h.Close()
	p, err := rpckit.Dial(ctx, "ws"+strings.TrimPrefix(h.URL, "http"), nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if p.Call(ctx, "read", nil, nil) == nil || revoked.Err() == nil {
		t.Fatal("delivered after revocation or skipped handler")
	}
	select {
	case <-p.Done():
	case <-ctx.Done():
		t.Fatal("connection not closed")
	}
	var called bool
	r.SetFallback(func(context.Context, string, json.RawMessage) (any, error) { called = true; return nil, nil })
	if r.Call(gate, "write", nil, nil) == nil || called {
		t.Fatal("unauthorized invocation")
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(gate, "POST", "/", strings.NewReader(`{"jsonrpc":"2.0","method":"write","id":1}`)))
	if w.Code != 403 || called {
		t.Fatal(w.Code, called)
	}
}
