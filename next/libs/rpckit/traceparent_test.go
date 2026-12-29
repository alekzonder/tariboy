package rpckit

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
)

const sampleParent = "00-11111111111111111111111111111111-2222222222222222-01"

func TestTraceparent(t *testing.T) {
	var r Registry
	check(t, Register(&r, "echo", func(ctx context.Context, _ struct{}) (string, error) {
		return Traceparent(ctx), nil
	}))
	h, p := pair(t, &r, nil)
	for _, call := range []func(context.Context, string, any, any) error{p.Call, h.Call} {
		for _, parent := range []string{sampleParent, "", "invalid", strings.ReplaceAll(sampleParent, "1", "0")} {
			var got string
			check(t, call(WithTraceparent(t.Context(), parent), "echo", nil, &got))
			if got != sampleParent && parent == sampleParent || got != "" && parent != sampleParent {
				t.Fatalf("unexpected parent %q", got)
			}
		}
	}
	// A body field must not override HTTP transport policy.
	body := `{"jsonrpc":"2.0","id":1,"method":"echo","x-tariboy-traceparent":"` + sampleParent + `"}`
	for n := 0; n < 3; n++ {
		req := httptest.NewRequest("POST", "/", strings.NewReader(body))
		for range n {
			req.Header.Add("Traceparent", sampleParent)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if strings.Contains(w.Body.String(), sampleParent) != (n == 1) {
			t.Fatal(n, w.Body)
		}
	}
}

func TestObserveCalls(t *testing.T) {
	var r Registry
	check(t, Register(&r, "fail", func(context.Context, struct{}) (int, error) { panic("private") }))
	var names []string
	var failed int
	r.SetRequestObserver(func(ctx context.Context, name string) (context.Context, func(error)) {
		names = append(names, name)
		return ctx, func(err error) {
			if err != nil {
				failed++
			}
		}
	})
	for _, name := range []string{"fail", "private-marker"} {
		if r.Call(t.Context(), name, nil, nil) == nil {
			t.Fatal(name)
		}
	}
	if failed != 2 || len(names) != 2 || names[0] != "fail" || names[1] != "" {
		t.Fatal(names, failed)
	}
}
