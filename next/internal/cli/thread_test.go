package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/cli/remote"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/alekzonder/tariboy/next/libs/rpckit/sdk"
	api "github.com/alekzonder/tariboy/next/sdk/go/core"
)

func TestThreadAttach(t *testing.T) {
	var b bytes.Buffer
	if err := Run(t.Context(), []string{"thread", "attach", "--help"}, nil, &b, &b); err != nil || !strings.Contains(b.String(), "/respond") {
		t.Fatal(b.String(), err)
	}
	if _, err := Builtins(nil)["thread send"].Definition.Parse([]string{"ID", "text", "--steer"}); err == nil {
		t.Fatal("steer accepted")
	}
}

func TestThreadLostReceipt(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; w.WriteHeader(503) }))
	defer server.Close()
	_, err := remote.SendThread(t.Context(), &rpckit.HTTPClient{URL: server.URL}, map[string]string{"id": "id", "text": "private"})
	if err == nil || !strings.Contains(err.Error(), "uncertain") || calls != 1 {
		t.Fatal(err, calls)
	}
}

func TestThreadNoDaemon(t *testing.T) {
	t.Setenv("TARIBOY_BASE_DIR", t.TempDir())
	dir, err := os.MkdirTemp("/tmp", "tc-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	t.Setenv("TARIBOY_RUNTIME_DIR", dir)
	t.Setenv("TARIBOY_RPC_URL", "")
	err = Run(t.Context(), []string{"thread", "send", "ID", "private text"}, nil, io.Discard, io.Discard)
	if ExitCode(err) != 3 || strings.Contains(err.Error(), "private text") {
		t.Fatal(err)
	}
}

func TestThreadRecoveryDisconnect(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var reg rpckit.Registry
	var watches atomic.Int32
	err := rpckit.Register(&reg, "daemon.stream", func(ctx context.Context, c struct {
		ID, Method string
		Params     core.ThreadID
		rpckit.Cursor
	}) (bool, error) {
		if c.Method != "core.thread.watch" || c.Params.ID != "id" || rpckit.APIVersion(ctx) != api.Version {
			t.Errorf("wrong stream: %+v, version %q", c, rpckit.APIVersion(ctx))
		}
		peer := rpckit.PeerFromContext(ctx)
		switch watches.Add(1) {
		case 1:
			for _, b := range []rpckit.Page[harnesskit.Event]{{Generation: "run", Seq: 1, Events: []harnesskit.Event{{Kind: "message", Text: "early"}}}, {Generation: "run", Seq: 15, Gap: true}} {
				if err := peer.Notify(ctx, "daemon.streamed", rpckit.Batch[harnesskit.Event]{SubscriptionID: c.ID, Page: b}); err != nil {
					return false, err
				}
			}
			return true, nil
		case 2:
			peer.Close() // Drop the acknowledgment.
			return true, nil
		case 3:
			return true, nil
		case 4:
			// A lost shim ends only this stream on the shared socket.
			return true, peer.Notify(ctx, "daemon.streamed", map[string]any{"subscription_id": c.ID, "error": &rpckit.Error{Code: -32000, Message: "stream failed"}})
		case 5:
			if c.Generation != "run" || c.After != 1 {
				t.Errorf("advanced past lost recovery: %+v", c)
			}
		}
		return false, &rpckit.Error{Code: -32003, Message: "access denied"}
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rpckit.Register(&reg, "core.thread.get", func(ctx context.Context, _ struct{ ID string }) (core.Thread, error) {
		if watches.Load() == 3 {
			rpckit.PeerFromContext(ctx).Close()
		}
		var th core.Thread
		th.ID = "id"
		if watches.Load() != 4 {
			th.RunID = "run"
		}
		return th, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := rpckit.Register(&reg, "core.thread.history", func(ctx context.Context, _ map[string]string) ([]string, error) {
		if p := rpckit.PeerFromContext(ctx); p != nil {
			p.Close()
		}
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(withCoreContract(&reg))
	defer server.Close()
	token := t.TempDir() + "/token"
	if err := os.WriteFile(token, []byte("token"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TARIBOY_RPC_URL", server.URL+"/rpc")
	var out bytes.Buffer
	err = threadStream(ctx, config.Config{TokenFile: token}, "id", "", nil, &out, true)
	if e, ok := errors.AsType[*rpckit.Error](err); !ok || e.Code != -32003 || watches.Load() != 5 || strings.Count(out.String(), `"Text":"early"`) != 1 {
		t.Fatal(err, watches.Load(), out.String())
	}
}

func liveCore(t *testing.T, handler http.Handler) api.CoreClient {
	t.Helper()
	srv := httptest.NewServer(withCoreContract(handler))
	t.Cleanup(srv.Close)
	conn, err := sdk.New(srv.URL, sdk.Options{Anonymous: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return api.NewClient(conn).Core
}

func TestThreadInputAndDisplay(t *testing.T) {
	var reg rpckit.Registry
	calls := make(chan string, 5)
	sent := make(chan string, 1)
	reg.SetFallback(func(ctx context.Context, method string, p json.RawMessage) (any, error) {
		var fields map[string]string
		if err := json.Unmarshal(p, &fields); err != nil {
			return nil, err
		}
		if fields["id"] != "thread_1" {
			t.Error("wrong thread", fields)
		}
		if rpckit.APIVersion(ctx) != api.Version {
			t.Error("missing SDK version", method)
		}
		if method == "core.thread.send" {
			sent <- fields["client_request_id"]
		}
		calls <- method + ":" + fields["text"] + fields["permission"] + fields["choice"]
		return struct{}{}, nil
	})
	var out bytes.Buffer
	v := threadView{client: liveCore(t, &reg).Thread, id: "thread_1", out: &out}
	for _, line := range []string{"  ", "/respond invalid", "  verbatim  ", "/respond perm_2 allow", " /cancel "} {
		if err := v.input(t.Context(), line); err != nil {
			t.Fatal(err)
		}
	}
	if len(calls) != 3 || <-calls != "core.thread.send:  verbatim  " || <-calls != "core.thread.respond:perm_2allow" || <-calls != "core.thread.cancel:" {
		t.Fatal("unexpected thread requests")
	}
	if !strings.Contains(out.String(), "Usage /respond") {
		t.Fatal(out.String())
	}
	id := <-sent
	if id == "" {
		t.Fatal("attached input will be missing from other live clients")
	}
	out.Reset()
	err := v.events([]harnesskit.Event{
		{Kind: "user", ClientRequestID: id, Text: "local echo"},
		{Kind: "user", ClientRequestID: "other", Text: "other client"},
		{Kind: "delta", Text: "start\x1b[2J"},
		{Kind: "tool", Status: "done", Text: "file"},
		{PermissionID: "perm_1", Category: "read", Detail: "guide.md", Options: []harnesskit.PermissionOption{{ID: "allow_session", Label: "Allow for this session"}}},
		{PermissionID: "perm_2", Text: "read?", Choices: []string{"allow", "deny"}},
	})
	if strings.Contains(out.String(), "local echo") {
		t.Fatal("terminal input printed twice")
	}
	for _, want := range []string{"other client", "start?[2J", "[tool] done file", "Permission perm_1 read", "guide.md", "allow_session · Allow for this session", "Permission perm_2 read?", `Choices ["allow" "deny"]`} {
		if err != nil || !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q in %q: %v", want, out.String(), err)
		}
	}
}

func TestAgentChatPinsObservedTurn(t *testing.T) {
	var reg rpckit.Registry
	reg.SetFallback(func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		if method == "core.thread.get" {
			var th core.Thread
			th.ID, th.Agent, th.RunID, th.RequestID, th.Status = "thread_a", "bob", "run_a", "turn_a", "generating"
			return th, nil
		}
		var fields map[string]string
		if err := json.Unmarshal(params, &fields); err != nil || fields["id"] != "thread_a" || fields["run_id"] != "run_a" || fields["request_id"] != "turn_a" {
			t.Error(method, fields, err)
		}
		return struct{}{}, nil
	})
	v := threadView{client: liveCore(t, &reg).Thread, id: "thread_a", out: io.Discard}
	if err := v.status(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"steer", "/cancel"} {
		if err := v.input(t.Context(), line); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTUIQuietThreadHistoryThenGap(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var reg rpckit.Registry
	var reads atomic.Int32
	subscribed := make(chan func(rpckit.Page[harnesskit.Event]) error, 1)
	reg.SetFallback(func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		switch method {
		case "daemon.stream":
			var sub struct{ ID string }
			if err := json.Unmarshal(params, &sub); err != nil {
				return nil, err
			}
			p := rpckit.PeerFromContext(ctx)
			subscribed <- func(page rpckit.Page[harnesskit.Event]) error {
				return p.Notify(t.Context(), "daemon.streamed", rpckit.Batch[harnesskit.Event]{SubscriptionID: sub.ID, Page: page})
			}
			return true, nil
		case "core.thread.get":
			var th core.Thread
			th.ID, th.SessionID, th.RunID, th.History = "t", "s", "a", harnesskit.Supported
			if reads.Load() == 2 {
				th.RunID = "b"
			}
			return th, nil
		case "core.thread.history-page":
			var p api.CoreThreadHistoryPageParams
			want := "a"
			if reads.Add(1) == 3 {
				want = "b"
			}
			if json.Unmarshal(params, &p) != nil || p.Id != "t" || p.RunId == nil || *p.RunId != want || rpckit.APIVersion(ctx) != "1.14.0" {
				t.Errorf("wrong history request %s", params)
			}
			return api.CoreThreadHistoryPageResult{}, nil
		}
		t.Error(method)
		return nil, context.Canceled
	})
	var push func(rpckit.Page[harnesskit.Event]) error
	var snapshots int
	v := threadView{id: "t", client: liveCore(t, &reg).Thread, notify: func(data any) {
		snap, ok := data.(threadSnapshot)
		snapshots++
		if !ok || int(reads.Load()) != snapshots || snap.info != "" {
			t.Errorf("snapshot %d after %d reads: %+v", snapshots, reads.Load(), data)
		}
		var page rpckit.Page[harnesskit.Event]
		switch snapshots {
		case 1:
			select {
			case push = <-subscribed:
			default:
				t.Fatal("history before subscription")
			}
			page = rpckit.Page[harnesskit.Event]{Generation: "a", Seq: 7, Gap: true}
		case 2:
			page = rpckit.Page[harnesskit.Event]{Generation: "b", Seq: 1, Complete: true, Events: []harnesskit.Event{{Kind: "user", ClientRequestID: "steer"}}}
		case 3:
			if snap.thread.RunID != "b" || !snap.batch.Gap || len(snap.batch.Events) != 1 || snap.batch.Events[0].ClientRequestID != "steer" {
				t.Errorf("lost run change or steer: %+v", snap)
			}
			return
		}
		if err := push(page); err != nil {
			t.Fatal(err)
		}
	}}
	cursor := core.ThreadCursor{ID: "t"}
	if err := v.follow(ctx, &cursor, nil, nil, false); err != nil || cursor.RunID != "b" || cursor.After != 1 || snapshots != 3 {
		t.Fatal(cursor, snapshots, err)
	}
}

func TestTUIWatchDuringInitialHistory(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var reg rpckit.Registry
	live := make(chan struct{})
	subscribed := make(chan string, 1)
	reg.SetFallback(func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		switch method {
		case "daemon.stream":
			var sub struct{ ID string }
			if err := json.Unmarshal(params, &sub); err != nil {
				return nil, err
			}
			subscribed <- sub.ID
			return true, nil
		case "daemon.unwatch":
			return true, nil
		case "core.thread.get":
			var th core.Thread
			th.ID, th.RunID, th.SessionID, th.History = "a", "r", "s", harnesskit.Supported
			return th, nil
		case "core.thread.history-page":
			batch := rpckit.Batch[harnesskit.Event]{SubscriptionID: <-subscribed, Page: rpckit.Page[harnesskit.Event]{Generation: "r", Seq: 2, Events: timeline{{Kind: "message", ItemID: "1", Text: "before"}, {Kind: "delta", ItemID: "2", Text: "now"}}}}
			if err := rpckit.PeerFromContext(ctx).Notify(ctx, "daemon.streamed", batch); err != nil {
				return nil, err
			}
			select {
			case <-live:
			case <-time.After(time.Second):
				t.Error("live output waited for history")
			}
			return map[string]any{"events": timeline{{Kind: "message", ItemID: "1", Text: "before"}}}, nil
		}
		return nil, errors.New(method)
	})
	m := navModel(t)
	m.open(target{"thread", "a"})
	v := threadView{id: "a", client: liveCore(t, &reg).Thread, notify: func(data any) {
		m.receive(streamUpdate{epoch: m.epoch, data: data})
		switch data.(type) {
		case core.ThreadBatch:
			if strings.Contains(m.feed.GetContent(), "now") {
				close(live)
			}
		case threadSnapshot:
			cancel()
		}
	}}
	cursor := core.ThreadCursor{ID: "a"}
	if err := v.follow(ctx, &cursor, nil, nil, false); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if feed := m.feed.GetContent(); strings.Count(feed, "before") != 1 || strings.Count(feed, "now") != 1 || m.cursorRPC.After != 2 {
		t.Fatal(feed, m.cursorRPC)
	}
}
