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
	err := rpckit.Register(&reg, "core.thread.watch", func(ctx context.Context, c core.ThreadCursor) (bool, error) {
		peer := rpckit.PeerFromContext(ctx)
		switch watches.Add(1) {
		case 1:
			for _, b := range []core.ThreadBatch{{RunID: "run", Seq: 7}, {RunID: "run", Seq: 15, Gap: true}} {
				if err := peer.Notify(ctx, "core.thread.events", b); err != nil {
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
			if c.RunID != "run" || c.After != 7 {
				t.Errorf("advanced past lost recovery: %+v", c)
			}
		}
		return false, &rpckit.Error{Code: -32003, Message: "access denied"}
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rpckit.Register(&reg, "core.thread.get", func(ctx context.Context, _ struct{ ID string }) (map[string]string, error) {
		if watches.Load() == 3 {
			rpckit.PeerFromContext(ctx).Close()
		}
		return map[string]string{"run_id": "run"}, nil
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
	server := httptest.NewServer(&reg)
	defer server.Close()
	token := t.TempDir() + "/token"
	if err := os.WriteFile(token, []byte("token"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TARIBOY_RPC_URL", server.URL+"/rpc")
	err = threadStream(ctx, config.Config{TokenFile: token}, "id", "", nil, io.Discard, true)
	if e, ok := errors.AsType[*rpckit.Error](err); !ok || e.Code != -32003 || watches.Load() != 4 {
		t.Fatal(err, watches.Load())
	}
}

func TestThreadInputAndDisplay(t *testing.T) {
	var reg rpckit.Registry
	calls := make(chan string, 5)
	reg.SetFallback(func(ctx context.Context, method string, p json.RawMessage) (any, error) {
		var fields map[string]string
		if err := json.Unmarshal(p, &fields); err != nil {
			return nil, err
		}
		if fields["id"] != "thread_1" {
			t.Error("wrong thread", fields)
		}
		calls <- method + ":" + fields["text"] + fields["permission"] + fields["choice"]
		return true, nil
	})
	srv := httptest.NewServer(&reg)
	defer srv.Close()
	var out bytes.Buffer
	v := threadView{client: &rpckit.HTTPClient{URL: srv.URL}, id: core.ThreadID{ID: "thread_1"}, out: &out}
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
	out.Reset()
	err := v.events([]harnesskit.Event{
		{Kind: "delta", Text: "start\x1b[2J"},
		{Kind: "tool", Status: "done", Text: "file"},
		{PermissionID: "perm_1", Category: "read", Detail: "guide.md", Options: []harnesskit.PermissionOption{{ID: "allow_session", Label: "Allow for this session"}}},
		{PermissionID: "perm_2", Text: "read?", Choices: []string{"allow", "deny"}},
	})
	for _, want := range []string{"start?[2J", "[tool] done file", "Permission perm_1 read", "guide.md", "allow_session · Allow for this session", "Permission perm_2 read?", `Choices ["allow" "deny"]`} {
		if err != nil || !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q in %q: %v", want, out.String(), err)
		}
	}
}

func TestAgentChatPinsObservedTurn(t *testing.T) {
	var reg rpckit.Registry
	reg.SetFallback(func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		if method == "core.thread.get" {
			return map[string]string{"id": "thread_a", "agent": "bob", "run_id": "run_a", "request_id": "turn_a", "status": "generating"}, nil
		}
		var fields map[string]string
		if err := json.Unmarshal(params, &fields); err != nil || fields["id"] != "thread_a" || fields["run_id"] != "run_a" || fields["request_id"] != "turn_a" {
			t.Error(method, fields, err)
		}
		return struct{}{}, nil
	})
	srv := httptest.NewServer(&reg)
	defer srv.Close()
	p, err := rpckit.Dial(t.Context(), "ws"+strings.TrimPrefix(srv.URL, "http"), srv.Client(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	v := threadView{client: &rpckit.HTTPClient{URL: srv.URL}, id: core.ThreadID{ID: "thread_a"}, out: io.Discard}
	if err := v.status(t.Context(), p, false); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"steer", "/cancel"} {
		if err := v.input(t.Context(), line); err != nil {
			t.Fatal(err)
		}
	}
}
