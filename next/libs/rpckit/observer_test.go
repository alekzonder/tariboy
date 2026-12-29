package rpckit

import (
	"context"
	"errors"
	"testing"
)

func TestConnectionObserver(t *testing.T) {
	type key struct{}
	var r Registry
	r.SetRequestContext(func(ctx context.Context) context.Context {
		return context.WithValue(ctx, key{}, true)
	})
	if err := Register(&r, "app.run", func(ctx context.Context, _ struct{}) (bool, error) {
		return ctx.Value(key{}) == true, nil
	}); err != nil {
		t.Fatal(err)
	}
	var finished int
	ctx := WithRequestObserver(t.Context(), func(ctx context.Context, method string) (context.Context, func(error)) {
		if method != "app.run" {
			t.Fatal(method)
		}
		return ctx, func(err error) {
			if err != nil {
				t.Fatal(err)
			}
			finished++
		}
	})
	for _, c := range []context.Context{t.Context(), ctx} {
		var ok bool
		if err := r.Call(c, "app.run", nil, &ok); err != nil || !ok {
			t.Fatal(err, ok)
		}
	}
	if finished != 1 {
		t.Fatalf("unexpected observer calls %d", finished)
	}
}

func TestTryNotifyPressure(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p := &Peer{ctx: ctx, cancel: cancel, send: make(chan []byte, 1)}
	if err := p.TryNotify(ctx, "signal", struct{}{}); err != nil {
		t.Fatal(err)
	}
	if err := p.TryNotify(ctx, "signal", struct{}{}); !errors.Is(err, ErrBusy) || ctx.Err() != nil {
		t.Fatal(err, ctx.Err())
	}
}
