package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestTUIWatchLists(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	reg := new(rpckit.Registry)
	peerCh := make(chan *rpckit.Peer, 2)
	watch := func(ctx context.Context, in struct {
		ID, Method string
		Params     json.RawMessage
	}) (bool, error) {
		p := rpckit.PeerFromContext(ctx)
		if p == nil {
			t.Error("expected a websocket")
			return false, nil
		}
		var result any
		switch in.Method {
		case "core.thread.list":
			result = []map[string]string{{"id": "t", "title": "First"}}
		case "core.agent.activity":
			result = map[string]any{"next": "alpha", "items": []any{map[string]any{"agent": map[string]string{"name": "alpha"}}}}
			peerCh <- p
		default:
			t.Error(in.Method)
		}
		return true, p.Notify(ctx, "daemon.changed", map[string]any{"id": in.ID, "result": result})
	}
	if err := rpckit.Register(reg, "daemon.watch", watch); err != nil {
		t.Fatal(err)
	}
	if err := rpckit.Register(reg, "core.agent.activity", func(ctx context.Context, in core.AgentListParams) (any, error) {
		if rpckit.PeerFromContext(ctx) == nil || in.After != "alpha" {
			t.Error("invalid next page")
		}
		return map[string]any{"items": []any{map[string]any{"agent": map[string]string{"name": "beta"}, "latest": map[string]string{"id": "it", "status": "running"}}}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Error("unexpected polling", r.Method)
		}
		reg.ServeHTTP(w, r)
	}))
	defer srv.Close()
	t.Setenv("TARIBOY_RPC_URL", srv.URL+"/rpc")
	c := config.Config{Mode: "local", Listen: strings.TrimPrefix(srv.URL, "http://")}
	received := make(chan any, 8)
	go func() { watchLists(ctx, c, func(v any) { received <- v }) }()
	for range 2 {
		for {
			select {
			case <-ctx.Done():
				t.Fatal("missing initial or reconnect snapshot")
			case v := <-received:
				if _, ok := v.(error); ok {
					continue
				}
				rows, ok := v.([]sessionRow)
				if !ok || len(rows) != 3 || rows[0].title != "First" || rows[2].status != "Working" {
					t.Fatal(v)
				}
			}
			break
		}
		(<-peerCh).Close()
	}
}

func TestTUILiveAgent(t *testing.T) {
	m := navModel(t)
	m.open(target{"agent", "alice"})
	m.iteration = core.Iteration{ID: "i", Status: "running"}
	old := m.epoch
	for range 2 {
		m.receive(streamUpdate{epoch: old, data: agentView{it: m.iteration, text: "live command"}})
	}
	if strings.Count(m.feed.GetContent(), "live command") != 1 {
		t.Fatal("missing or duplicate output")
	}
	m.open(target{"thread", "t"})
	m.receive(streamUpdate{epoch: old, data: agentView{text: "stale"}})
	if strings.Contains(m.feed.GetContent(), "stale") {
		t.Fatal("stale iteration")
	}
}

func TestTUIAgentReconnect(t *testing.T) {
	m := navModel(t)
	row := sessionRow{target: target{"agent", "a"}, settings: core.Agent{}, status: "Working", latest: core.Iteration{ID: "first", Status: "running", ExecutionMode: "session"}}
	m.replaceRows([]sessionRow{row})
	m.open(row.target)
	old := m.epoch
	m.receiveLists(listUpdate{epoch: m.listEpoch, data: context.Canceled})
	m.receive(streamUpdate{epoch: old, data: agentView{it: row.latest, text: "stale"}})
	if key, _ := m.destination(); key != "" || m.journal == "stale" {
		t.Fatal("stale agent still accepts messages")
	}
	m.receiveLists(listUpdate{epoch: m.listEpoch, data: []sessionRow{row}})
	if key, _ := m.destination(); key != "iteration send" {
		t.Fatal("agent not restored")
	}
	m.receive(streamUpdate{epoch: m.epoch, data: context.Canceled})
	m.receive(streamUpdate{epoch: m.epoch, data: agentView{it: row.latest, text: "live"}})
	if m.historyInfo != "" || m.journal != "live" {
		t.Fatal("stale stream error")
	}
	row.latest.ID = "second"
	m.receiveLists(listUpdate{epoch: m.listEpoch, data: []sessionRow{row}})
	if m.journal == "live" {
		t.Fatal("old run still visible")
	}
}
