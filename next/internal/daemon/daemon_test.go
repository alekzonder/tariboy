package daemon

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/internal/daemon/transport"
	"github.com/alekzonder/tariboy/next/libs/authkit"
	"github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/operationkit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func isolated(t *testing.T) config.Config {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "daemon-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	t.Setenv("HOME", root)
	t.Setenv("TARIBOY_SHELL_ENV", "1")
	t.Setenv("TARIBOY_BASE_DIR", filepath.Join(root, "base"))
	t.Setenv("TARIBOY_RUNTIME_DIR", root)
	t.Setenv("TARIBOY_CONFIG", "")
	c, err := config.Load([]string{"--listen=", "--shim-bin=true", "--mail-bin=true"})
	if err != nil {
		t.Fatal(err)
	}
	c.Proxy.ExplicitRates = true
	return c
}

func TestRefuseLegacyBeforeWrites(t *testing.T) {
	c := isolated(t)
	if err := os.Mkdir(c.BaseDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.BaseDir+"/old", []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Run(t.Context(), c); err == nil || !strings.Contains(err.Error(), "missing VERSION") {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(c.BaseDir); err != nil || len(entries) != 1 {
		t.Fatal(entries, err)
	}
	if _, err := os.Stat(c.RuntimeDir); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestExclusiveLifecycle(t *testing.T) {
	c := isolated(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Run(ctx, c) }()
	for {
		if _, err := os.Stat(c.PIDFile()); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("daemon stopped early: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
	}
	client := rpckit.HTTPClient{Client: rpckit.UnixClient(c.Socket()), URL: "http://local/rpc"}
	defer client.Client.CloseIdleConnections()
	var usage struct{ Requests int }
	if err := client.Call(ctx, "daemon.usage", struct{}{}, &usage); err != nil || usage.Requests != 0 {
		t.Fatal(usage, err)
	}
	if err := client.Call(ctx, "daemon.reindex", struct{}{}, nil); err != nil {
		t.Fatal(err)
	}
	if err := Run(ctx, c); err == nil || !strings.Contains(err.Error(), "already owned") {
		t.Fatal(err)
	}
	var status struct{ Instance string }
	if err := client.Call(ctx, "daemon.status", struct{}{}, &status); err != nil || status.Instance == "" {
		t.Fatal(status, err)
	}
	peer, err := rpckit.Dial(ctx, "ws://local/rpc", client.Client, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if err := peer.Call(ctx, "daemon.shutdown", map[string]string{"instance": status.Instance}, nil); err == nil {
		t.Fatal("WebSocket shutdown accepted")
	}
	if err := peer.Call(ctx, "daemon.status", struct{}{}, &status); err != nil {
		t.Fatal(err)
	}
	if err := client.Call(ctx, "daemon.shutdown", map[string]string{"instance": "wrong"}, nil); err == nil {
		t.Fatal("stale shutdown accepted")
	}
	if err := client.Call(ctx, "daemon.shutdown", map[string]string{"instance": status.Instance}, nil); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil || ctx.Err() != nil {
		t.Fatal(err, ctx.Err())
	}
	for _, p := range []string{c.Socket(), c.PIDFile(), filepath.Join(c.BaseDir, "logs", "telemetry")} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
}

func TestObstructedIdentity(t *testing.T) {
	c := isolated(t)
	ctx := t.Context()
	r, err := core.Open(core.Options{BaseDir: c.BaseDir, RuntimeDir: c.RuntimeDir, ShimBin: "true", MailBin: "true"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Tariboyfile.yaml"), []byte("schema_version: 4\nprompts:\n  - file: ./role.md\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "role.md"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Images.Build(dir, "test", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Agents.Create(ctx, core.AgentConfig{Name: "bob", Image: "test", Harness: "stub", PermissionMode: "default", IntervalSeconds: 1}); err != nil {
		t.Fatal(err)
	}
	if err := r.Agents.Start(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(c.PIDFile(), 0700); err != nil {
		t.Fatal(err)
	}
	d := instance{runtime: r, logger: slog.Default()}
	if err := d.serve(ctx, c); err == nil || !strings.Contains(err.Error(), "daemon.json") {
		t.Fatal(err)
	}
	if err := r.Agents.Stop(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	if err := r.Start(ctx); err != nil {
		t.Fatalf("runtime already started before identity publication: %v", err)
	}
}

func TestProxyRetiredKey(t *testing.T) {
	c := isolated(t)
	c.Proxy.OpenAIKeyFile = "/absent"
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := Run(ctx, c); err == nil || !strings.Contains(err.Error(), "key file") {
		t.Fatal(err)
	}
}

func TestOperationRPC(t *testing.T) {
	c := isolated(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	r, err := core.Open(core.Options{BaseDir: c.BaseDir, RuntimeDir: c.RuntimeDir, ShimBin: "true", MailBin: "true"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	m := operationkit.NewManager(r.Operations)
	defer m.Shutdown(context.Background())
	d := instance{runtime: r, logger: slog.Default(), operations: m}
	token := filepath.Join(c.RuntimeDir, "token")
	if err := os.WriteFile(token, []byte("token"), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := d.endpoint(transport.Access{Kind: transport.Legacy, TokenFile: token}, cancel)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	h := httptest.NewServer(s)
	defer h.Close()
	url := "ws" + strings.TrimPrefix(h.URL, "http") + "/rpc"
	if peer, err := rpckit.Dial(ctx, url, nil, nil, nil); err == nil {
		peer.Close()
		t.Fatal("unauthorized connection")
	}
	auth := http.Header{"Authorization": {"Bearer token"}}
	peer, err := rpckit.Dial(ctx, url, nil, auth, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	updates, _, err := peer.Subscribe("daemon.changed")
	if err != nil {
		t.Fatal(err)
	}
	id, err := m.Start(ctx, operationkit.Spec{Kind: "test"}, func(ctx context.Context, r *operationkit.Reporter) (json.RawMessage, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"method": "daemon.operation.inspect", "id": "a", "params": map[string]int64{"id": id}}
	if err := peer.Call(ctx, "daemon.watch", args, nil); err != nil {
		t.Fatal(err)
	}
	client := rpckit.HTTPClient{URL: h.URL + "/rpc", Client: h.Client()}
	if err := client.Call(ctx, "daemon.operation.cancel", args["params"], nil); err == nil {
		t.Fatal("unauthorized cancellation")
	}
	client.Header = auth
	if err := client.Call(ctx, "daemon.operation.cancel", args["params"], nil); err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case raw := <-updates:
			var change struct{ Result operationkit.Operation }
			if err := json.Unmarshal(raw, &change); err != nil || change.Result.ID != id {
				t.Fatal(err, string(raw))
			}
			if change.Result.Status == "canceled" {
				return
			}
		case <-ctx.Done():
			t.Fatal("missed terminal status")
		}
	}
}

func TestShutdownOperationsDrainsAfterTimeout(t *testing.T) {
	c := isolated(t)
	r, err := core.Open(core.Options{BaseDir: c.BaseDir, RuntimeDir: c.RuntimeDir, ShimBin: "true", MailBin: "true"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	d := instance{runtime: r, operations: operationkit.NewManager(r.Operations)}
	started := make(chan struct{})
	finished := make(chan struct{})
	_, err = d.operations.Start(t.Context(), operationkit.Spec{Kind: "test"}, func(ctx context.Context, _ *operationkit.Reporter) (json.RawMessage, error) {
		close(started)
		<-ctx.Done()
		time.Sleep(50 * time.Millisecond)
		close(finished)
		return nil, ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if err := d.shutdownOperations(0); err != nil {
		t.Fatal(err)
	}
	select {
	case <-finished:
	default:
		t.Fatal("shutdown returned before worker finished")
	}
	if err := r.Start(t.Context()); err == nil {
		t.Fatal("did not stop provider host")
	}
	if _, err := r.Modules.List(t.Context()); err != nil {
		t.Fatal("storage closed before runtime close", err)
	}
}

func TestProxyGate(t *testing.T) {
	for _, mode := range []string{"exec", "tmux", "session"} {
		cfg := harnesskit.Config{CWD: t.TempDir(), Harness: "unknown", Mode: mode}
		if _, _, err := prepareProxy(t.Context(), nil, config.Proxy{}, "owner", "run", true, cfg); err == nil || len(diagnostickit.Public(err)) != 1 || !strings.Contains(err.Error(), mode) {
			t.Fatal(mode, err)
		}
	}
}

func TestRecovery(t *testing.T) {
	c := isolated(t)
	c.Mode, c.AuthRecovery = "secure", true
	c.Auth.ServerNames = "127.0.0.1"
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	c.AdminListen = l.Addr().String()
	l.Close()
	c.ShimBin = "/missing"
	lock, err := config.LockBase(c.BaseDir)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := authkit.Init(c.BaseDir, c.Auth)
	lock.Close()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Run(ctx, c) }()
	for {
		if _, err := os.Stat(c.PIDFile()); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("recovery failed: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
	}
	client, err := config.AdminClient(c)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	rpc := rpckit.HTTPClient{Client: client, URL: "http://" + c.AdminListen + "/rpc", Header: http.Header{"Authorization": {"Bearer " + secret}}}
	var status struct{ Instance string }
	if err := rpc.Call(ctx, "daemon.status", nil, &status); err != nil || status.Instance == "" {
		t.Fatal(status, err)
	}
	for _, method := range []string{"daemon.discover", "core.agent.list", "daemon.watch"} {
		if err := rpc.Call(ctx, method, nil, nil); err == nil {
			t.Fatal(method)
		}
	}
	for action, want := range map[string]int{"ca.show": 200, "server.renew": 200, "user.list": 403} {
		q, err := http.NewRequestWithContext(ctx, "POST", "http://"+c.AdminListen+"/auth", strings.NewReader(`{"action":"`+action+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		q.Header = rpc.Header
		res, err := client.Do(q)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Fatal(action, res.StatusCode)
		}
	}
	if err := rpc.Call(ctx, "daemon.shutdown", map[string]string{"instance": status.Instance}, nil); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{c.Socket(), c.BaseDir + "/core.db"} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatal(p, err)
		}
	}
}

func TestSocketReplacement(t *testing.T) {
	c := isolated(t)
	if err := config.PrivateDir(c.RuntimeDir); err != nil {
		t.Fatal(err)
	}
	path := c.Socket()
	if err := os.WriteFile(path, []byte("owned"), 0600); err != nil {
		t.Fatal(err)
	}
	if l, err := socket(path); err == nil {
		l.Close()
		t.Fatal("replaced a regular file")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "owned" {
		t.Fatal(string(b), err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	stale.Close()
	l, err := socket(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if info, err := os.Lstat(path); err != nil || info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0600 {
		t.Fatal(info, err)
	}
}

func TestWebSettings(t *testing.T) {
	c := isolated(t)
	t.Setenv("TARIBOY_SETTINGS_OPERATORS", "local")
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Run(ctx, c, "--listen=", "--shim-bin=true", "--mail-bin=true") }()
	client := rpckit.HTTPClient{Client: rpckit.UnixClient(c.Socket()), URL: "http://local/rpc"}
	defer client.Client.CloseIdleConnections()
	var state struct {
		Instance, Revision string
		Running, File      map[string]string
	}
	for {
		if err := client.Call(ctx, "daemon.settings", struct{}{}, &state); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatal(err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
	if state.Instance == "" || state.Revision == "" {
		t.Fatal(state)
	}
	args := map[string]any{"instance": state.Instance, "revision": state.Revision, "changes": map[string]string{"logging.level": "warn"}}
	if err := client.Call(ctx, "daemon.configure", args, &state); err != nil || state.File["logging.level"] != "warn" || state.Running["logging.level"] == "warn" {
		t.Fatal(err, state)
	}
	if err := client.Call(ctx, "daemon.configure", args, nil); err == nil {
		t.Fatal("stale write")
	}
	delete(args, "changes")
	args["revision"] = state.Revision
	if err := client.Call(ctx, "daemon.reload", args, &state); err != nil || state.Running["logging.level"] != "warn" {
		t.Fatal(err, state)
	}
	var entries []struct{ Message string }
	if err := client.Call(ctx, "daemon.logs", struct{}{}, &entries); err != nil || len(entries) == 0 {
		t.Fatal(entries, err)
	}
	before := state.Instance
	if err := client.Call(ctx, "daemon.restart", args, nil); err != nil {
		t.Fatal(err)
	}
	for state.Instance == before && ctx.Err() == nil {
		time.Sleep(25 * time.Millisecond)
		_ = client.Call(ctx, "daemon.settings", struct{}{}, &state)
	}
	if state.Instance == before || state.Running["logging.level"] != "warn" {
		t.Fatal("restart failed", state)
	}
	if err := client.Call(ctx, "daemon.restart", args, nil); err == nil {
		t.Fatal("stale instance accepted")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
