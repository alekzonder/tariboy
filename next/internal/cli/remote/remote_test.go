package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/internal/config"
	op "github.com/alekzonder/tariboy/next/libs/operationkit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestHelp(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"agent create", "rpc describe", "module install", "daemon usage", "transcript", "daemon reindex"} {
		w := Builtins(nil)[s].Definition.HelpFor("tariboy")
		if !strings.Contains(w, s) {
			t.Fatal(w)
		}
		if s == "agent create" && !strings.Contains(w, "--timeout-seconds") {
			t.Fatal(w)
		}
	}
}

// Tests setting the client environment run sequentially.
func isolated(t *testing.T) config.Config {
	d := t.TempDir()
	for _, key := range []string{"HOME", "TARIBOY_BASE_DIR", "TARIBOY_RUNTIME_DIR"} {
		t.Setenv(key, d)
	}
	t.Setenv("TARIBOY_RPC_URL", "")
	return config.Config{RuntimeDir: d, TokenFile: filepath.Join(d, "token")}
}

func server(t *testing.T, h http.Handler) config.Config {
	c := isolated(t)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/telemetry" && r.Method == http.MethodGet && r.Header.Get("Authorization") == "Bearer test" {
			fmt.Fprint(w, `{"instance":"off","tracing":false,"logs":false}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer test" || r.URL.Path != "/rpc" {
			t.Error("wrong credentials or path")
			w.WriteHeader(403)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(s.Close)
	t.Setenv("TARIBOY_RPC_URL", s.URL+"/rpc")
	if err := os.WriteFile(c.TokenFile, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	return c
}

func run(ctx context.Context, c config.Config, args []string, machine, follow bool, in io.Reader, out, diagnostics io.Writer) error {
	key := strings.Join(args[:2], " ")
	b, ok := Builtins(nil)[key]
	if !ok {
		dynamic, err := Discover(ctx, c, args[0])
		if err != nil {
			return err
		}
		b, ok = dynamic[key]
	}
	if !ok || follow && !b.Definition.Watchable {
		return errors.New("invalid invocation")
	}
	p, err := b.Definition.Parse(args[2:])
	if err != nil {
		return err
	}
	return b.Run(ctx, c, p, Options{Machine: machine, Watch: follow}, in, out, diagnostics)
}

func TestOffline(t *testing.T) {
	c := isolated(t)
	err := run(t.Context(), c, []string{"agent", "list"}, true, false, nil, io.Discard, io.Discard)
	if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, net.ErrClosed) {
		t.Fatal(err)
	}
	files, err := os.ReadDir(c.RuntimeDir)
	if err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}

func TestTarget(t *testing.T) {
	var calls atomic.Int32
	c := server(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Redirect(w, r, "/rpc", http.StatusTemporaryRedirect)
	}))
	if err := run(t.Context(), c, []string{"agent", "stop", "bob"}, true, false, nil, io.Discard, io.Discard); err == nil || calls.Load() != 1 {
		t.Fatal(err, calls.Load())
	}
	for _, u := range []string{"http://example.org/rpc", "http://127.0.0.1:123/other", "http://evil@127.0.0.1:123/rpc"} {
		t.Setenv("TARIBOY_RPC_URL", u)
		if _, err := Client(c); err == nil {
			t.Fatal(u)
		}
	}
}

func TestCommands(t *testing.T) {
	r := new(rpckit.Registry)
	var writes atomic.Int32
	r.SetFallback(func(ctx context.Context, m string, p json.RawMessage) (any, error) {
		switch m {
		case "daemon.discover":
			return json.RawMessage(`{"methods":[{"name":"demo.api.ping","params":{},"result":{}}],"commands":[
				{"path":["demo","bad"],"method":"demo.api.ping","definition":{"path":"demo.bad","summary":"Conflict","model":"request","fields":[{"key":"config","name":"config","type":"string"}]}},
				{"path":["demo","ping"],"method":"demo.api.ping"},{"path":["demo","dup"],"method":"demo.api.ping"},{"path":["demo","dup"],"method":"demo.api.ping"},{"path":["agent","bad"],"method":"demo.api.ping"}]}`), nil
		case "demo.api.ping":
			return "pong", nil
		case "core.thread.send":
			var ack struct {
				ID string `json:"client_request_id,omitempty"`
			}
			return &ack, json.Unmarshal(p, &ack)
		case "core.agent.create", "core.mail.send":
			return p, nil
		case "daemon.operation.preview":
			return json.RawMessage(`{"digest":"abc","programs":[{"name":"tcount","tools":["run"]}],"permissions":{"methods":["core.agent.list"]}}`), nil
		case "daemon.operation.start":
			if strings.Contains(string(p), "uninstall") {
				id := 1
				if strings.Contains(string(p), `"purge":true`) {
					id = 2
				}
				return map[string]int{"operation_id": id}, nil
			}
			if !strings.Contains(string(p), `"digest":"abc"`) {
				t.Error(string(p))
			}

			writes.Add(1)
			if !strings.Contains(string(p), `"path":"/`) || !strings.Contains(string(p), "core.agent.list") {
				t.Error(string(p))
			}
			return map[string]int{"operation_id": 3}, nil
		case "daemon.watch":
			var q struct {
				ID     string
				Params struct{ ID int }
			}
			if err := json.Unmarshal(p, &q); err != nil {
				return false, err
			}
			results := []string{"", `{"name":"demo"}`, `{"name":"demo","purge":true}`, "true"}
			return true, rpckit.PeerFromContext(ctx).Notify(ctx, "daemon.changed", map[string]any{"id": q.ID, "result": map[string]any{"id": q.Params.ID, "status": "succeeded", "result": json.RawMessage(results[q.Params.ID])}})
		default:
			t.Error(m)
			return nil, fmt.Errorf("unexpected method")
		}
	})
	c := server(t, r)
	for _, tc := range []struct{ args, want string }{
		{"agent create alice --image basic --harness stub --timeout-seconds 45 --interactive", `{"harness":"stub","image":"basic","interactive":true,"name":"alice","timeout_seconds":45}`},
		{"mail send alice hi --notice", `{"notice":true,"text":"hi","to":["alice"]}`},
		{"thread send id same --client-request-id a", `{"client_request_id":"a"}`},
		{"thread send id same", "{}"},
		{"module uninstall demo", `{"name":"demo"}`},
		{"module uninstall demo --purge", `{"name":"demo","purge":true}`},
		{"demo ping", `"pong"`}, {"rpc call demo.api.ping {}", `"pong"`},
		{"rpc methods", `[{"name":"demo.api.ping","params":{},"result":{}}]`},
		{"rpc describe demo.api.ping", `{"name":"demo.api.ping","params":{},"result":{}}`},
		{`module install . --approved {"methods":["core.agent.list"]}`, "true"},
		{"module install token=private-package", "true"},
		{"module install . --approved {}", ""}, {"demo bad", ""}, {"demo dup", ""}, {"agent bad", ""}, {"agent create alice --name bob", ""}, {"rpc call demo.api.ping [", ""},
	} {
		var out, diag strings.Builder
		err := run(t.Context(), c, strings.Fields(tc.args), tc.args != "module install token=private-package", false, strings.NewReader("yes\n"), &out, &diag)
		if tc.want == "" {
			if err == nil {
				t.Errorf("%s unexpectedly succeeded", tc.args)
			}
			continue
		}
		if err != nil || out.String() != tc.want+"\n" {
			t.Errorf("%s: %v %q", tc.args, err, out.String())
		}
		if tc.args == "module install token=private-package" && (!strings.Contains(diag.String(), "tcount") || !strings.Contains(diag.String(), "core.agent.list") || strings.Contains(diag.String(), "private-package")) {
			t.Error(diag.String())
		}
	}
	var result strings.Builder
	if err := run(t.Context(), c, strings.Fields("module uninstall demo"), false, false, nil, &result, io.Discard); err != nil || result.String() != "Name  demo\n" {
		t.Fatal(result.String(), err)
	}
	if writes.Load() != 2 {
		t.Fatal(writes.Load())
	}
}

type cancelWriter struct {
	first  chan<- struct{}
	cancel context.CancelFunc
	data   strings.Builder
}

func (w *cancelWriter) Write(p []byte) (int, error) {
	if w.data.Len() == 0 {
		w.first <- struct{}{}
	} else {
		w.cancel()
	}
	return w.data.Write(p)
}

func TestWatch(t *testing.T) {
	first := make(chan struct{}, 1)
	r := new(rpckit.Registry)
	r.SetFallback(func(ctx context.Context, m string, p json.RawMessage) (any, error) {
		var q struct{ ID, Method string }
		if m != "daemon.watch" || json.Unmarshal(p, &q) != nil || q.Method != "core.agent.list" {
			t.Error(m, string(p))
			return false, fmt.Errorf("wrong watch")
		}
		peer := rpckit.PeerFromContext(ctx)
		go func() {
			select {
			case <-first:
				_ = peer.Notify(t.Context(), "daemon.changed", map[string]any{"id": q.ID, "result": []int{43}})
			case <-peer.Done():
			}
		}()
		return true, peer.Notify(ctx, "daemon.changed", map[string]any{"id": q.ID, "result": []int{42}})
	})
	c := server(t, r)
	for machine, want := range map[bool]string{true: "[42]\n[43]\n", false: "42\n\n43\n"} {
		for _, cmd := range []string{"agent list", "rpc watch core.agent.list {}"} {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			w := &cancelWriter{cancel: cancel, first: first}
			err := run(ctx, c, strings.Fields(cmd), machine, cmd == "agent list", nil, w, io.Discard)
			cancel()
			if w.data.String() != want {
				t.Fatal(cmd, err, w.data.String())
			}
		}
	}
	if err := run(t.Context(), c, []string{"agent", "stop", "bob"}, true, true, nil, io.Discard, io.Discard); err == nil {
		t.Fatal("watched write")
	}
}

func TestCancelDuringApproval(t *testing.T) {
	r := new(rpckit.Registry)
	var writes atomic.Int32
	r.SetFallback(func(ctx context.Context, method string, p json.RawMessage) (any, error) {
		if method != "daemon.operation.preview" {
			writes.Add(1)
		}
		return json.RawMessage(`{"digest":"abc","permissions":{}}`), nil
	})
	c := server(t, r)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	in, writer := io.Pipe()
	defer writer.Close()
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, c, []string{"module", "install", "."}, false, false, in, io.Discard, io.Discard)
		in.Close()
	}()
	// The first byte is consumed only once the CLI is reading approval.
	if _, err := io.WriteString(writer, "y"); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-done:
		if err != context.Canceled || writes.Load() != 0 {
			t.Fatalf("err %v, writes %d", err, writes.Load())
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation blocked waiting for stdin")
	}
}

func TestOperationTailAfterDisconnect(t *testing.T) {
	r := new(rpckit.Registry)
	var writes atomic.Int32
	r.SetFallback(func(ctx context.Context, method string, p json.RawMessage) (any, error) {
		switch method {
		case "daemon.operation.start":
			writes.Add(1)
			return json.RawMessage(`{"operation_id":7}`), nil
		case "daemon.watch":
			peer := rpckit.PeerFromContext(ctx)
			go peer.Close()
			return true, nil
		case "daemon.operation.inspect":
			return json.RawMessage(`{"id":7,"status":"succeeded","seq":2,"result":{"ok":true}}`), nil
		case "daemon.operation.logs":
			if strings.Contains(string(p), `"after":1`) {
				return json.RawMessage(`[{"operation_id":7,"seq":2,"message":"last event","level":"INFO"}]`), nil
			}
			return json.RawMessage(`[{"operation_id":7,"seq":1,"message":"hidden event","level":"DEBUG"}]`), nil
		default:
			return nil, errors.New("unexpected method")
		}
	})
	var out, diag strings.Builder
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	err := run(ctx, server(t, r), strings.Fields("image build . -n demo"), false, false, nil, &out, &diag)
	if err != nil || writes.Load() != 1 || out.String() != "Ok  true\n" || strings.Count(diag.String(), "last event") != 1 || strings.Contains(diag.String(), "hidden event") {
		t.Fatal(err, writes.Load(), out.String(), diag.String())
	}
}

func TestFollowReconnect(t *testing.T) {
	r := new(rpckit.Registry)
	var attempts atomic.Int32
	r.SetFallback(func(ctx context.Context, method string, p json.RawMessage) (any, error) {
		switch method {
		case "daemon.watch":
			if (rpckit.Traceparent(ctx) != "") != (attempts.Load() > 0) {
				t.Error("watch did not follow new server policy")
			}
			peer := rpckit.PeerFromContext(ctx)
			if attempts.Add(1) == 1 {
				go peer.Close()
				return true, nil
			}
			return true, peer.Notify(ctx, "daemon.changed", json.RawMessage(`{"id":"cli","result":{"id":7,"status":"succeeded","seq":3,"result":{"count":3}}}`))
		case "daemon.operation.inspect":
			if rpckit.Traceparent(ctx) == "" {
				t.Error("missing parent during reconciliation")
			}
			return json.RawMessage(`{"id":7,"status":"running","seq":1,"stage":"Counting"}`), nil
		case "daemon.operation.logs":
			if strings.Contains(string(p), `"after":1`) {
				return json.RawMessage(`[{"operation_id":7,"seq":2,"message":"next event","level":"INFO"}]`), nil
			}
			if strings.Contains(string(p), `"after":2`) {
				return json.RawMessage(`[{"operation_id":7,"seq":3,"message":"final event","level":"INFO"}]`), nil
			}
		}
		t.Error(method, string(p))
		return nil, errors.New("unexpected method")
	})
	var out, diag strings.Builder
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	b := Binding{}
	b.Definition.Path = "operation.follow"
	c := isolated(t)
	mux := http.NewServeMux()
	mux.Handle("/rpc", r)
	mux.HandleFunc("GET /telemetry", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"instance":"daemon.%d","tracing":%t,"logs":false}`, attempts.Load(), attempts.Load() > 0)
	})
	mux.HandleFunc("POST /telemetry", func(w http.ResponseWriter, q *http.Request) {
		if q.Header.Get("X-Tariboy-Instance") != "daemon.1" {
			t.Error("wrong generation")
		}
		w.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	t.Setenv("TARIBOY_RPC_URL", srv.URL+"/rpc")
	c.Mode, c.Listen = "local", srv.Listener.Addr().String()
	err := b.Run(ctx, c, map[string]any{"id": int64(7)}, Options{Machine: true}, nil, &out, &diag)
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if err != nil || attempts.Load() != 2 || diag.Len() != 0 || len(lines) != 4 {
		t.Fatal(err, attempts.Load(), out.String(), diag.String())
	}
	for i, s := range []string{"Counting", "next event", "final event", `"count":3`} {
		if !json.Valid([]byte(lines[i])) || !strings.Contains(lines[i], s) {
			t.Fatal(lines)
		}
	}
}

func TestVerboseStage(t *testing.T) {
	var out strings.Builder
	o := observer{Options: Options{Verbose: true}}
	if err := o.print(&out, op.Event{Seq: 1, Level: "INFO", Stage: "Counting", Message: "Counting"}); err != nil || out.String() != "1 INFO Counting\n" {
		t.Fatal(err, out.String())
	}
}

func TestResultFormats(t *testing.T) {
	r := new(rpckit.Registry)
	r.SetFallback(func(ctx context.Context, m string, p json.RawMessage) (any, error) {
		switch m {
		case "daemon.discover":
			return json.RawMessage(`{"methods":[{"name":"demo.api.list","params":{},"result":{}}],"commands":[{"path":["demo","list"],"method":"demo.api.list","definition":{"path":"demo.list","summary":"Demo","model":"request","output":{"columns":[{"field":"name","title":"Worker"}]}}}]}`), nil
		case "daemon.operation.start":
			return map[string]int{"operation_id": 23}, nil
		case "core.module.list":
			return json.RawMessage(`[{"manifest":{"name":"echo","version":"1"},"enabled":true,"running":false}]`), nil
		default:
			return json.RawMessage(`[{"name":"alice","running":true,"image":"basic","model":"one"}]`), nil
		}
	})
	c := server(t, r)
	for cmd, want := range map[string]string{
		"agent list":                "NAME   STATUS   IMAGE  MODEL\nalice  running  basic  one\n",
		"demo list":                 "WORKER\nalice\n",
		"module list":               "NAME  VERSION  ENABLED  RUNNING\necho  1        true     false\n",
		"rpc call demo.api.list {}": "IMAGE  MODEL  NAME   RUNNING\nbasic  one    alice  true\n",
	} {
		var out strings.Builder
		if err := run(t.Context(), c, strings.Fields(cmd), false, false, nil, &out, io.Discard); err != nil || out.String() != want {
			t.Errorf("%s %q %v", cmd, out.String(), err)
		}
	}
	for command, params := range map[string]map[string]any{
		"image build": {"source": ".", "no_cache": true},
		"image pull":  {"ref": "localhost:5000/demo:test"},
		"image push":  {"ref": "demo", "target": "localhost:5000/demo:test"},
	} {
		var out strings.Builder
		if err := Builtins(nil)[command].Run(t.Context(), c, params, Options{Detach: true}, nil, &out, io.Discard); err != nil || out.String() != "Operation id  23\n" {
			t.Fatal(command, out.String(), err)
		}
	}
}

func TestOperationLogs(t *testing.T) {
	var reg rpckit.Registry
	reg.SetFallback(func(ctx context.Context, method string, p json.RawMessage) (any, error) {
		var req struct{ ID, After, Limit int64 }
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, err
		}
		if method == "daemon.operation.inspect" {
			return op.Operation{ID: req.ID, Seq: 3}, nil
		}
		if method != "daemon.operation.logs" || req.Limit != 1 {
			return nil, errors.New("unexpected request")
		}
		if req.ID == 2 {
			return []op.Event{}, nil
		}
		if req.ID == 3 {
			return []op.Event{{OperationID: 4, Seq: 3}}, nil
		}
		if req.ID == 4 {
			return []op.Event{{OperationID: 4, Seq: req.After}}, nil
		}
		if req.After == 1 {
			return []op.Event{{OperationID: 1, Seq: 2, Level: "DEBUG", Message: "hidden"}}, nil
		}
		if req.After != 2 {
			return nil, errors.New("unexpected cursor")
		}
		return []op.Event{{OperationID: 1, Seq: 3, Level: "INFO", Message: "visible"}}, nil
	})
	c := server(t, &reg)
	for _, id := range []string{"1", "2", "3", "4"} {
		var out strings.Builder
		err := run(t.Context(), c, []string{"operation", "logs", id, "--after", "1", "--limit", "1"}, true, false, nil, &out, io.Discard)
		if id != "1" {
			if err == nil || out.Len() != 0 {
				t.Errorf("accepted incomplete or mismatched logs for %s: %v %s", id, err, out.String())
			}
			continue
		}
		var events []op.Event
		if err != nil || json.Unmarshal([]byte(out.String()), &events) != nil || len(events) != 1 || events[0].Message != "visible" {
			t.Fatal(out.String(), err)
		}
	}
}
