package modkit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func testModule() *modkit.Module {
	return &modkit.Module{
		Name: "demo", Version: "1.2.3",
		Hooks: map[string]modkit.HookFunc{
			modproto.HookModuleStop: func(_ context.Context, body json.RawMessage) (any, error) {
				var req modproto.StopRequest
				if err := json.Unmarshal(body, &req); err != nil {
					return nil, err
				}
				return map[string]string{"stopped": req.Reason}, nil
			},
		},
	}
}

// running is a module started with run.
type running struct {
	cfg    modkit.ServeConfig
	cancel context.CancelFunc
	done   chan error
}

func startRun(t *testing.T, workdir string, start func(context.Context, modkit.Env) error) (*running, modulehost.Handshake) {
	t.Helper()
	pr, pw := io.Pipe()
	cfg := modkit.ServeConfig{Name: "demo", Socket: filepath.Join(testutil.ShortDir(t), "m.sock"), Workdir: workdir,
		DaemonSocket: "/nonexistent", Token: "tok", Handshake: pw}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	r := &running{cfg: cfg, cancel: cancel, done: make(chan error, 1)}
	go func() {
		err := modkit.Serve(ctx, testModule(), start, cfg)
		pw.Close()
		r.done <- err
	}()
	hs, err := modulehost.ReadHandshake(pr)
	if err != nil {
		t.Fatalf("handshake: %v (run: %v)", err, <-r.done)
	}
	return r, hs
}

func TestRunServesAndPrintsHandshake(t *testing.T) {
	t.Parallel()
	started := make(chan modkit.Env, 1)
	r, hs := startRun(t, t.TempDir(), func(ctx context.Context, env modkit.Env) error {
		started <- env
		<-ctx.Done()
		return nil
	})
	if hs.Name != "demo" || hs.Version != "1.2.3" || hs.ProtocolVersion != 2 || hs.Socket != r.cfg.Socket || len(hs.Types) != 0 {
		t.Fatalf("handshake = %+v", hs)
	}
	if err := (modulehost.Handshake{Name: "demo", ProtocolVersion: 2}).Validate(modulehost.Manifest{Name: "demo", ProtocolVersion: 2}); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(r.cfg.Socket); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket = %v %v", fi, err)
	}
	if err := modulehost.NewClient(r.cfg.Socket).Health(context.Background()); err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := modulehost.NewClient(r.cfg.Socket).Hook(context.Background(), "module.stop", modproto.StopRequest{Reason: "stop"}, &out); err != nil || out["stopped"] != "stop" {
		t.Fatalf("hook = %v %v", out, err)
	}
	if env := <-started; env.Workdir != r.cfg.Workdir || env.Core == nil {
		t.Fatalf("env = %+v", env)
	}
	r.cancel()
	if err := <-r.done; err != nil {
		t.Fatalf("run = %v", err)
	}
	if _, err := net.Dial("unix", r.cfg.Socket); err == nil {
		t.Fatal("socket still accepts after Run returned")
	}
}

func TestRunSecondInstanceIsLocked(t *testing.T) {
	t.Parallel()
	workdir := t.TempDir()
	first, _ := startRun(t, workdir, nil)
	var printed bytes.Buffer
	cfg := first.cfg
	cfg.Socket = filepath.Join(testutil.ShortDir(t), "second.sock")
	cfg.Handshake = &printed
	err := modkit.Serve(context.Background(), testModule(), nil, cfg)
	if !errors.Is(err, modkit.ErrLocked) {
		t.Fatalf("second run = %v, want ErrLocked", err)
	}
	if printed.Len() != 0 {
		t.Fatalf("second instance printed %q", printed.String())
	}
	if _, err := os.Stat(cfg.Socket); err == nil {
		t.Fatal("second instance created its socket")
	}
	if err := modulehost.NewClient(first.cfg.Socket).Health(context.Background()); err != nil {
		t.Fatalf("first instance disturbed: %v", err)
	}
	first.cancel()
	<-first.done
	// The lock is released with the process-level run, so a new run starts.
	again, _ := startRun(t, workdir, nil)
	again.cancel()
	if err := <-again.done; err != nil {
		t.Fatal(err)
	}
}

func TestRunStartErrorShutsDownAndIsReturned(t *testing.T) {
	t.Parallel()
	boom := errors.New("start failed")
	r, _ := startRun(t, t.TempDir(), func(context.Context, modkit.Env) error { return boom })
	select {
	case err := <-r.done:
		if !errors.Is(err, boom) {
			t.Fatalf("run = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run did not return after start failed")
	}
}

func TestRunReplacesStaleSocket(t *testing.T) {
	t.Parallel()
	dir := testutil.ShortDir(t)
	sock := filepath.Join(dir, "m.sock")
	if err := os.WriteFile(sock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	pr, pw := io.Pipe()
	cfg := modkit.ServeConfig{Name: "demo", Socket: sock, Workdir: t.TempDir(), Handshake: pw}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- modkit.Serve(ctx, testModule(), nil, cfg) }()
	if _, err := modulehost.ReadHandshake(pr); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestServeWithoutHandshakeCallsOnListening(t *testing.T) {
	t.Parallel()
	sock := filepath.Join(testutil.ShortDir(t), "m.sock")
	var listening atomic.Int32
	cfg := modkit.ServeConfig{Name: "demo", Socket: sock, Workdir: t.TempDir(),
		OnListening: func() { listening.Add(1) }}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	startedAfterListening := make(chan bool, 1)
	done := make(chan error, 1)
	go func() {
		done <- modkit.Serve(ctx, testModule(), func(ctx context.Context, _ modkit.Env) error {
			startedAfterListening <- listening.Load() == 1
			<-ctx.Done()
			return nil
		}, cfg)
	}()
	if !testutil.WaitFor(5*time.Second, func() bool { return len(startedAfterListening) > 0 }) {
		t.Fatal("start never ran")
	}
	if !<-startedAfterListening {
		t.Fatal("start ran before OnListening")
	}
	if err := modulehost.NewClient(sock).Health(context.Background()); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Serve = %v", err)
	}
	if n := listening.Load(); n != 1 {
		t.Fatalf("OnListening called %d times", n)
	}
}
