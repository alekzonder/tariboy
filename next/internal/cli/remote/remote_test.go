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
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestHelp(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"agent create", "rpc describe", "module install", "daemon usage"} {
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
	return b.Run(ctx, c, p, machine, follow, in, out, diagnostics)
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
			return json.RawMessage(`{"methods":[{"name":"demo.api.ping","params":{},"result":{}}],"commands":[{"path":["demo","ping"],"method":"demo.api.ping"},{"path":["demo","dup"],"method":"demo.api.ping"},{"path":["demo","dup"],"method":"demo.api.ping"},{"path":["agent","bad"],"method":"demo.api.ping"}]}`), nil
		case "demo.api.ping":
			return "pong", nil
		case "core.agent.create", "core.mail.send", "core.module.uninstall":
			return p, nil
		case "core.module.preview":
			return json.RawMessage(`{"permissions":{"methods":["core.agent.list"]}}`), nil
		case "core.module.install":
			writes.Add(1)
			if !strings.Contains(string(p), `"path":"/`) || !strings.Contains(string(p), "core.agent.list") {
				t.Error(string(p))
			}
			return true, nil
		default:
			t.Error(m)
			return nil, fmt.Errorf("unexpected method")
		}
	})
	c := server(t, r)
	for _, tc := range []struct{ args, want string }{
		{"agent create alice --image basic --harness stub --timeout-seconds 45 --interactive", `{"harness":"stub","image":"basic","interactive":true,"name":"alice","timeout_seconds":45}`},
		{"mail send alice hi --notice", `{"notice":true,"text":"hi","to":["alice"]}`},
		{"module uninstall demo", `{"name":"demo"}`},
		{"module uninstall demo --purge", `{"name":"demo","purge":true}`},
		{"demo ping", `"pong"`}, {"rpc call demo.api.ping {}", `"pong"`},
		{"rpc methods", `[{"name":"demo.api.ping","params":{},"result":{}}]`},
		{"rpc describe demo.api.ping", `{"name":"demo.api.ping","params":{},"result":{}}`},
		{`module install . --approved {"methods":["core.agent.list"]}`, "true"},
		{"module install .", "true"},
		{"module install . --approved {}", ""}, {"demo dup", ""}, {"agent bad", ""}, {"agent create alice --name bob", ""}, {"rpc call demo.api.ping [", ""},
	} {
		var out, diag strings.Builder
		err := run(t.Context(), c, strings.Fields(tc.args), tc.args != "module install .", false, strings.NewReader("yes\n"), &out, &diag)
		if tc.want == "" {
			if err == nil {
				t.Errorf("%s unexpectedly succeeded", tc.args)
			}
			continue
		}
		if err != nil || out.String() != tc.want+"\n" {
			t.Errorf("%s: %v %q", tc.args, err, out.String())
		}
		if tc.args == "module install ." && !strings.Contains(diag.String(), "core.agent.list") {
			t.Error(diag.String())
		}
	}
	if writes.Load() != 2 {
		t.Fatal(writes.Load())
	}
}

type cancelWriter struct {
	cancel context.CancelFunc
	data   strings.Builder
}

func (w *cancelWriter) Write(p []byte) (int, error) { w.cancel(); return w.data.Write(p) }

func TestWatch(t *testing.T) {
	r := new(rpckit.Registry)
	r.SetFallback(func(ctx context.Context, m string, p json.RawMessage) (any, error) {
		var q struct{ ID, Method string }
		if m != "daemon.watch" || json.Unmarshal(p, &q) != nil || q.Method != "core.agent.list" {
			t.Error(m, string(p))
			return false, fmt.Errorf("wrong watch")
		}
		return true, rpckit.PeerFromContext(ctx).Notify(ctx, "daemon.changed", map[string]any{"id": q.ID, "result": []int{42}})
	})
	c := server(t, r)
	for _, cmd := range []string{"agent list", "rpc watch core.agent.list {}"} {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		w := &cancelWriter{cancel: cancel}
		err := run(ctx, c, strings.Fields(cmd), true, cmd == "agent list", nil, w, io.Discard)
		cancel()
		if w.data.String() != "[42]\n" {
			t.Fatal(cmd, err, w.data.String())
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
		if method != "core.module.preview" {
			writes.Add(1)
		}
		return json.RawMessage(`{"permissions":{}}`), nil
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
