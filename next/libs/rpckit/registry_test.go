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

func TestLongCallDeadline(t *testing.T) {
	var r Registry
	for _, method := range []string{"slow", "ordinary"} {
		check(t, Register(&r, method, func(ctx context.Context, _ struct{}) (bool, error) { _, ok := ctx.Deadline(); return ok, nil }))
	}
	ctx := WithLongCall(context.Background(), "slow")
	var deadline bool
	check(t, r.Call(ctx, "slow", nil, &deadline))
	if deadline {
		t.Fatal("long call capped")
	}
	check(t, r.Call(ctx, "ordinary", nil, &deadline))
	if !deadline {
		t.Fatal("ordinary call unbounded")
	}
}

func TestLongCallPreservesCommit(t *testing.T) {
	var r Registry
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	check(t, Register(&r, "publish", func(context.Context, struct{}) (int, error) { cancel(); return 42, nil }))
	var result int
	check(t, r.Call(WithLongCall(ctx, "publish"), "publish", nil, &result))
	if result != 42 {
		t.Fatal(result)
	}
}

func TestLongCallPreservesFailureAfterCancellation(t *testing.T) {
	var r Registry
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	check(t, Register(&r, "publish", func(context.Context, struct{}) (int, error) { cancel(); return 0, errors.New("publication failed") }))
	err := r.Call(WithLongCall(ctx, "publish"), "publish", nil, nil)
	if e, ok := errors.AsType[*Error](err); !ok || e.Code != -32603 {
		t.Fatal(err)
	}
}

func TestNotifyChecksAccessAndMasksHandlerErrors(t *testing.T) {
	var r Registry
	var calls int
	check(t, Register(&r, "event", func(_ context.Context, p input) (bool, error) {
		calls++
		if p.Value < 0 {
			return false, errors.New("private detail")
		}
		return true, nil
	}))
	check(t, r.Notify(t.Context(), "event", input{1}))
	denied := WithAuthorization(t.Context(), func() bool { return false })
	if err := r.Notify(denied, "event", input{2}); err == nil || err.Error() != "access denied" || calls != 1 {
		t.Fatal(err, calls)
	}
	if err := r.Notify(t.Context(), "event", input{-1}); err == nil || err.Error() != "internal error" || calls != 2 {
		t.Fatal(err, calls)
	}
}
