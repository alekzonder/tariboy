package transport

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

type testProvider struct {
	*core.Services
	done chan struct{}
}

func (p testProvider) WatchContext(ctx context.Context, method string) (context.Context, []string, <-chan struct{}) {
	if method != "sample.items.list" {
		return ctx, nil, nil
	}
	return context.WithValue(ctx, p, true), []string{"sample.updated"}, p.done
}

func TestProviderWatchLifecycle(t *testing.T) {
	f := feed{subscriptions: make(chan chan core.Event, 2)}
	r := new(rpckit.Registry)
	check(t, rpckit.Register(r, "read", func(context.Context, struct{}) (int, error) { return 9, nil }))
	provider := testProvider{done: make(chan struct{})}
	reads := 0
	r.SetFallback(func(ctx context.Context, m string, in json.RawMessage) (any, error) {
		if ctx.Value(provider) != true || rpckit.APIVersion(ctx) != "2.1.0" || string(in) != `{"queue":"DEV"}` {
			t.Error("lost provider, version or parameters")
		}
		reads++
		if reads == 1 {
			(<-f.subscriptions) <- core.Event{Name: "sample.updated"}
		}
		return reads, nil
	})
	s, url, _ := serve(t, r, f)
	s.services = provider
	p, err := rpckit.Dial(t.Context(), url+"/rpc", nil, auth, nil)
	check(t, err)
	defer p.Close()
	updates, _, err := p.Subscribe("daemon.changed")
	check(t, err)
	check(t, p.Call(t.Context(), "daemon.watch", watchRequest{ID: "core", Method: "read"}, nil))
	await(t, f.subscriptions)
	want := func(expected string) {
		t.Helper()
		if got := string(await(t, updates)); got != expected {
			t.Fatalf("got %s, expected %s", got, expected)
		}
	}
	want(`{"id":"core","result":9}`)
	ctx := rpckit.WithAPIVersion(t.Context(), "2.1.0")
	check(t, p.Call(ctx, "daemon.watch", watchRequest{ID: "provider", Method: "sample.items.list", Params: json.RawMessage(`{"queue":"DEV"}`)}, nil))
	want(`{"id":"provider","result":1}`)
	want(`{"id":"provider","result":2}`)
	close(provider.done)
	var failed struct {
		ID    string
		Error *rpckit.Error
	}
	check(t, json.Unmarshal(await(t, updates), &failed))
	if failed.ID != "provider" || failed.Error == nil {
		t.Fatal(failed)
	}
	for id, active := range map[string]bool{"provider": false, "core": true} {
		var ok bool
		check(t, p.Call(t.Context(), "daemon.unwatch", map[string]string{"id": id}, &ok))
		if ok != active {
			t.Fatal("watch isolation", id, ok)
		}
	}
}
