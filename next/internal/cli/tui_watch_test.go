package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	api "github.com/alekzonder/tariboy/next/sdk/go/core"
)

func TestTUIWatchLists(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	reg := new(rpckit.Registry)
	type subscription struct {
		peer *rpckit.Peer
		id   string
	}
	peerCh := make(chan subscription, 2)
	thread := func(id, title string) []core.Thread {
		var th core.Thread
		th.ID, th.Title = id, title
		return []core.Thread{th}
	}
	var changed atomic.Bool
	watch := func(ctx context.Context, in struct {
		ID, Method string
		Params     json.RawMessage
	}) (bool, error) {
		version := api.Version
		if in.Method == "core.thread.list" {
			version = "1.11.0"
			if !strings.Contains(string(in.Params), `"scope":"all"`) {
				t.Error(string(in.Params))
			}
		}
		if rpckit.APIVersion(ctx) != version {
			t.Errorf("watch %s version %q", in.Method, rpckit.APIVersion(ctx))
		}
		p := rpckit.PeerFromContext(ctx)
		if p == nil {
			t.Error("expected a websocket")
			return false, nil
		}
		var result any
		switch in.Method {
		case "core.thread.list":
			result = thread("t", "First")
		case "core.agent.activity":
			result = map[string]any{"next": "alpha", "items": []any{map[string]any{"agent": map[string]string{"name": "alpha"}}}}
			peerCh <- subscription{p, in.ID}
		default:
			t.Error(in.Method)
		}
		return true, p.Notify(ctx, "daemon.changed", map[string]any{"id": in.ID, "result": result})
	}
	if err := rpckit.Register(reg, "daemon.watch", watch); err != nil {
		t.Fatal(err)
	}
	if err := rpckit.Register(reg, "core.thread.list", func(ctx context.Context, in map[string]string) ([]core.Thread, error) {
		switch in["before"] {
		case "t":
			if changed.Load() {
				return thread("older", "Updated"), nil
			}
			return thread("older", "Older"), nil
		case "older":
			return []core.Thread{}, nil
		default:
			t.Error("invalid next thread page")
			return nil, context.Canceled
		}
	}); err != nil {
		t.Fatal(err)
	}
	if err := rpckit.Register(reg, "core.agent.activity", func(ctx context.Context, in core.AgentListParams) (any, error) {
		if rpckit.PeerFromContext(ctx) == nil || in.After != "alpha" {
			t.Error("invalid next page")
		}
		return map[string]any{"items": []any{map[string]any{"agent": map[string]string{"name": "beta"}, "latest": core.Iteration{ID: "it", Status: "running"}}}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(withCoreContract(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Error("unexpected polling", r.Method)
		}
		reg.ServeHTTP(w, r)
	})))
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
				if !ok || len(rows) != 4 || rows[0].title != "First" || rows[1].title != "Older" || rows[3].status != "Working" {
					t.Fatal(v)
				}
			}
			break
		}
		sub := <-peerCh
		changed.Store(true)
		if err := sub.peer.Notify(ctx, "daemon.changed", map[string]any{"id": sub.id, "result": core.AgentActivityPage{Revision: 2}}); err != nil {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
			t.Fatal("missing older page change")
		case v := <-received:
			rows, ok := v.([]sessionRow)
			if !ok || len(rows) != 2 || rows[1].title != "Updated" {
				t.Fatal("stale older page", v)
			}
		}
		changed.Store(false)
		sub.peer.Close()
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

func TestTUIIterationOutput(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var reg rpckit.Registry
	var stopped atomic.Int32
	reg.SetFallback(func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		switch method {
		case "daemon.watch":
			var in struct {
				ID, Method string
				Params     core.ThreadID
			}
			ids := map[string]string{"core.iteration.output": "iter_1", "core.thread.output": "thread_1"}
			if err := json.Unmarshal(params, &in); err != nil || in.ID == "" || rpckit.APIVersion(ctx) != api.Version || in.Params.ID == "" || ids[in.Method] != in.Params.ID {
				t.Errorf("unexpected subscription: %s", params)
				return false, nil
			}
			for i, status := range []string{"running", "running", "completed"} {
				out := core.IterationOutput{ID: in.Params.ID, Status: status, Gap: true, Text: "pane\n\n"}
				if i == 0 {
					out.Permissions = []harnesskit.Event{{PermissionID: "perm"}}
				}
				if err := rpckit.PeerFromContext(ctx).Notify(ctx, "daemon.changed", map[string]any{"id": in.ID, "result": out}); err != nil {
					return false, err
				}
			}
			return true, nil
		case "daemon.unwatch":
			stopped.Add(1)
			return true, nil
		case "core.iteration.history":
			return core.IterationHistory{}, nil
		case "core.iteration.logs":
			return "saved output", nil
		case "core.thread.get":
			var th core.Thread
			th.ID, th.Status = "thread_1", "new"
			return th, nil
		}
		t.Error("unexpected call", method)
		return nil, context.Canceled
	})
	cl := liveCore(t, &reg)
	var updates []agentView
	it := core.Iteration{ID: "iter_1", ExecutionMode: "tmux", Status: "running"}
	err := watchOutput(ctx, cl.Iteration, it, func(v any) { updates = append(updates, v.(agentView)) })
	if err != nil || len(updates) != 2 || len(updates[0].permissions) != 1 || len(updates[1].permissions) != 0 || !strings.HasSuffix(updates[0].text, "Earlier output omitted\npane") {
		t.Fatal(updates, err)
	}
	var pane string
	err = watchSnapshots(ctx, "thread_1", cl.Thread.WatchOutput, api.CoreThreadOutputParams{Id: "thread_1"}, func(out core.IterationOutput) bool {
		pane = out.Text
		return out.Status == "running"
	})
	if err != nil || stopped.Load() != 2 || pane != "pane\n\n" {
		t.Fatal(pane, stopped.Load(), err)
	}
	it.Status, it.ExecutionMode = "completed", "session"
	if a := readAgent(ctx, cl.Iteration, it); !strings.Contains(a.text, "showing journal") || !strings.HasSuffix(a.text, "saved output") {
		t.Fatal(a.text)
	}
	v := threadView{id: "thread_1", client: cl.Thread}
	if snap, err := v.snapshot(ctx, core.ThreadBatch{Seq: 42}); err != nil || snap.batch.Seq != 42 || snap.thread.ID != "thread_1" || snap.info != "" {
		t.Fatal(snap, err)
	}
}

func TestTUIMailPaginationAndModuleDiscovery(t *testing.T) {
	var reg rpckit.Registry
	reg.SetFallback(func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		switch method {
		case "core.mail.list":
			var q struct {
				Sent  bool
				After int64
			}
			if err := json.Unmarshal(params, &q); err != nil || !q.Sent {
				t.Errorf("lost sent filter: %s", params)
			}
			switch q.After {
			case 0:
				return json.RawMessage(`[{"id":7,"subject":"first"}]`), nil
			case 7:
				return json.RawMessage(`[{"id":8,"subject":"last"}]`), nil
			case 8:
				return json.RawMessage("[]"), nil
			}
		case "daemon.discover":
			return json.RawMessage(`{"methods":[{"name":"sample.messages.ping"}],"commands":[{"path":["sample","ping"],"method":"sample.messages.ping"}]}`), nil
		}
		t.Error("unexpected request", method, string(params))
		return nil, context.Canceled
	})
	srv := httptest.NewServer(withCoreContract(&reg))
	defer srv.Close()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TARIBOY_CONFIG", "")
	t.Setenv("TARIBOY_BASE_DIR", t.TempDir())
	dir, err := os.MkdirTemp("/tmp", "pages-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	t.Setenv("TARIBOY_RUNTIME_DIR", dir)
	t.Setenv("TARIBOY_RPC_URL", srv.URL+"/rpc")
	m := navModel(t)
	m.config = config.Config{Mode: "local", Listen: srv.Listener.Addr().String()}
	m.opts = options{config: []string{"--access-mode=local", "--listen=" + m.config.Listen}}
	params := map[string]string{"sent": "true"}
	m.records("Sent", "mail list", params)().(apply)()
	first := m.top()
	if len(first.items) != 2 || !strings.Contains(first.items[0].label, "first") || first.items[1].label != "Next page" {
		t.Fatal(m.View().Content)
	}
	first.items[1].run()().(apply)()
	if items := m.top().items; len(items) != 1 || !strings.Contains(items[0].label, "last") || params["after"] != "" {
		t.Fatal(items, params)
	}
	m.back()
	if m.top() != first {
		t.Fatal("lost the original page")
	}
	m.discover("sample")().(apply)()
	if len(m.top().items) != 1 || m.commands["sample ping"].Method != "sample.messages.ping" {
		t.Fatal(m.View().Content)
	}
}

func TestTUIOpenActiveOpenCode(t *testing.T) {
	for _, status := range []string{"generating", "starting", "ready"} {
		t.Run(status, func(t *testing.T) { openActiveSession(t, status) })
	}
}

func openActiveSession(t *testing.T, status string) {
	var th core.Thread
	th.ID, th.Harness, th.Status, th.SessionID, th.RunID, th.RequestID = "one", "opencode", status, "s", "r", "t"
	if status != "generating" {
		th.RequestID = ""
	}
	th.History = harnesskit.Supported
	var reads atomic.Int32
	var reg rpckit.Registry
	var done atomic.Bool
	reg.SetFallback(func(ctx context.Context, method string, _ json.RawMessage) (any, error) {
		switch method {
		case "core.thread.get":
			snapshot := th
			if done.Load() && status != "generating" {
				snapshot.RequestID = ""
				snapshot.Status = "ready"
			}
			return snapshot, nil
		case "core.thread.history-page":
			if status == "ready" && !done.Load() {
				return nil, &rpckit.Error{Code: -32000, Data: json.RawMessage(`{"error":{"code":"thread.busy","message":"Session busy"}}`)}
			}
			reads.Add(1)
			return map[string]any{"events": []harnesskit.Event{{Kind: "message", Text: "before"}}}, nil
		}
		t.Error(method)
		return nil, context.Canceled
	})
	m := navModel(t)
	m.open(target{"thread", "one"})
	v := threadView{id: "one", client: liveCore(t, &reg).Thread, notify: func(data any) { m.receive(streamUpdate{epoch: m.epoch, data: data}) }}
	initial, err := v.snapshot(t.Context(), core.ThreadBatch{RunID: "r"})
	if err != nil || reads.Load() != 0 || !strings.Contains(initial.info, "turn") {
		t.Fatal(initial, reads.Load(), err)
	}
	err = v.applyBatch(t.Context(), core.ThreadBatch{RunID: "r", Seq: 1, Events: timeline{{Kind: "delta", Text: "now", ItemID: "reply", RequestID: "t"}}}, &initial)
	if err != nil || !strings.Contains(m.feed.GetContent(), "now") {
		t.Fatal(m.feed.GetContent(), err)
	}
	done.Store(true)
	err = v.applyBatch(t.Context(), core.ThreadBatch{RunID: "r", Seq: 2, Events: timeline{{Kind: "done", RequestID: "t"}}}, nil)
	if err != nil || reads.Load() != 1 || !strings.Contains(m.feed.GetContent(), "before") || !strings.Contains(m.feed.GetContent(), "now") {
		t.Fatal(m.feed.GetContent(), err)
	}
}

func TestTUIFailedLaunchWithoutHistory(t *testing.T) {
	var reg rpckit.Registry
	reg.SetFallback(func(ctx context.Context, method string, _ json.RawMessage) (any, error) {
		if method != "core.thread.get" {
			t.Error(method)
		}
		var th core.Thread
		th.Status, th.Harness = "failed", "opencode"
		return th, nil
	})
	v := threadView{id: "one", client: liveCore(t, &reg).Thread}
	if snap, err := v.snapshot(t.Context(), core.ThreadBatch{}); err != nil || snap.info != "" {
		t.Fatal(snap.info, err)
	}
}

func TestTUIAgentThreadHandshake(t *testing.T) {
	for _, harness := range []string{"codex", "opencode"} {
		var th core.Thread
		th.Agent, th.Harness, th.SessionID, th.RunID = "bot", harness, "native", "new"
		th.Status, th.History = "starting", harnesskit.Unknown
		var reg rpckit.Registry
		reg.SetFallback(func(ctx context.Context, method string, _ json.RawMessage) (any, error) {
			if method != "core.thread.get" {
				t.Error("attempted history during agent launch", method)
				return nil, context.Canceled
			}
			return th, nil
		})
		v := threadView{id: "one", client: liveCore(t, &reg).Thread}
		if snap, err := v.snapshot(t.Context(), core.ThreadBatch{}); err != nil || !strings.Contains(snap.info, "turn") {
			t.Error(harness, snap.info, err)
		}
	}
}
