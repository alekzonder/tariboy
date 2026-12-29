package module

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/alekzonder/tariboy/next/libs/rpckit/observe"
)

func TestPrivateTelemetry(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(map[bool]string{true: "on", false: "off"}[enabled], func(t *testing.T) {
			h := newHost(t)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var callbacks, records atomic.Int32
			h.hooks.ProcessPolicy = observe.Policy{Tracing: enabled, Logs: enabled, LogLevel: "DEBUG"}
			h.hooks.Collect = func(data []byte, channel string) error {
				if channel != "provider" || string(data) != "[{}]" {
					t.Error("unexpected private channel or records")
				}
				records.Add(1)
				return nil
			}
			h.hooks.Begin = func(ctx context.Context, name string) (context.Context, func(error)) {
				if name != "core.module.callback" {
					t.Errorf("unexpected trace: %s", name)
				}
				callbacks.Add(1)
				return ctx, func(error) {}
			}
			h.hooks.Registry = func(*Session) *rpckit.Registry {
				var reg rpckit.Registry
				check(t, rpckit.Register(&reg, "core.agent.list", func(ctx context.Context, _ struct{}) (string, error) { return observe.Parent(ctx), nil }))
				return &reg
			}
			s := &Session{Context: ctx, Manifest: moduleproto.Manifest{Name: "sample", Version: "1", Protocol: 1}}
			peers := make(chan connection)
			published := make(chan struct{})
			srv := httptest.NewServer(h.server(s, "fresh", peers, published).Handler)
			defer srv.Close()
			headers := http.Header{}
			headers.Set("X-Module-Name", "sample")
			headers.Set("X-Module-Version", "1")
			headers.Set("X-Module-Protocol", "1")
			headers.Set("Authorization", "Bearer fresh")
			client, err := rpckit.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil, headers, nil)
			check(t, err)
			defer client.Close()
			s.Peer = (<-peers).peer
			defer s.Peer.Close()
			h.mu.Lock()
			h.runs["sample"] = &run{session: s}
			h.mu.Unlock()
			close(published)
			const parent = "00-11111111111111111111111111111111-2222222222222222-01"
			var got string
			check(t, client.Call(rpckit.WithTraceparent(ctx, parent), "core.agent.list", nil, &got))
			if enabled && got != parent || !enabled && got != "" {
				t.Fatal(got)
			}
			n := callbacks.Load()
			submit := func() bool {
				var ok bool
				return client.Call(ctx, "core.telemetry", map[string]json.RawMessage{"records": json.RawMessage("[{}]")}, &ok) == nil && ok
			}
			if submit() != enabled || callbacks.Load() != n {
				t.Fatal("unexpected admission or recursive trace")
			}
			h.mu.Lock()
			delete(h.runs, "sample")
			h.mu.Unlock()
			if submit() || enabled && records.Load() != 1 || !enabled && records.Load() != 0 {
				t.Fatal("stale launch")
			}
		})
	}
}

func TestModuleTelemetryRateLimit(t *testing.T) {
	var l batchLimit
	for range 600 {
		if !l.allow() {
			t.Fatal("early refusal")
		}
	}
	if l.allow() {
		t.Fatal("unbounded telemetry")
	}
	l.until = time.Now().Add(-time.Second)
	if !l.allow() {
		t.Fatal("rate limit persisted across windows")
	}
}

func TestLaunchParent(t *testing.T) {
	h := newHost(t)
	ctx := t.Context()
	_, err := h.Install(ctx, fixture(t, "sample"), h.hooks.Catalog())
	check(t, err)
	b := observe.New("provider", observe.Policy{Tracing: true})
	var starts, launches, stops atomic.Int32
	var initial string
	h.hooks.Begin = func(ctx context.Context, name string) (context.Context, func(error)) {
		switch name {
		case "core.module.start":
			starts.Add(1)
			ctx, end := b.Begin(ctx, "provider.rpc.start")
			initial = observe.Parent(ctx)
			return ctx, end
		case "core.module.launch":
			if observe.Parent(ctx) != initial || initial == "" {
				t.Error("launch not linked to start")
			}
			return ctx, func(err error) {
				if err != nil {
					t.Error(err)
				}
				launches.Add(1)
			}
		case "core.module.stop":
			stops.Add(1)
		}
		return ctx, func(error) {}
	}
	check(t, h.Enable(ctx, "sample"))
	if launches.Load() != 1 || starts.Load() != 1 {
		t.Fatal("launch span still open after handshake")
	}
	check(t, h.Disable(ctx, "sample"))
	if stops.Load() != 1 {
		t.Fatal("missing stop span")
	}
}
