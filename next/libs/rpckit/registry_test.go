package rpckit

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type input struct {
	Value int `json:"value"`
}

func double(_ context.Context, p input) (int, error) { return p.Value * 2, nil }

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestRegistry(t *testing.T) {
	t.Parallel()
	var r Registry
	check(t, Register(&r, "double", double))
	if Register(&r, "double", double) == nil {
		t.Fatal("overwrote method")
	}
	m := r.Methods()
	if len(m) != 1 || m[0].Name != "double" || !strings.Contains(string(m[0].Params), `"value"`) || !strings.Contains(string(m[0].Result), `"integer"`) {
		t.Fatalf("missing schemas: %+v", m)
	}
	var got int
	check(t, r.Call(t.Context(), "double", input{3}, &got))
	if got != 6 {
		t.Fatal(got)
	}
	for _, bad := range []any{true, []int{1}, map[string]int{"unknown": 2}, map[string]string{"value": "no"}} {
		err := r.Call(t.Context(), "double", bad, &got)
		if e, ok := errors.AsType[*Error](err); !ok || e.Code != -32602 {
			t.Errorf("%v: %v", bad, err)
		}
	}
}

func TestLocalCancellation(t *testing.T) {
	t.Parallel()
	var r Registry
	check(t, Register(&r, "double", double))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := r.Call(ctx, "double", input{}, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
