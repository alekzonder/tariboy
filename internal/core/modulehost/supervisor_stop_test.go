package modulehost

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/testutil"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// eventLog is an ordered record shared by a test module and its process
// handle, so a test can see whether module.stop came before the signal.
type eventLog struct {
	mu     sync.Mutex
	events []string
}

func (l *eventLog) add(e string) {
	l.mu.Lock()
	l.events = append(l.events, e)
	l.mu.Unlock()
}

func (l *eventLog) get() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.events)
}

// moduleSocket serves /health (status, read atomically) and records every
// hook call as "hook <name> <reason>" in log.
func moduleSocket(t *testing.T, sock string, status *atomic.Int32, log *eventLog) {
	t.Helper()
	_ = os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(int(status.Load())) })
	mux.HandleFunc("/hooks/", func(w http.ResponseWriter, r *http.Request) {
		var body modproto.StopRequest
		_ = json.NewDecoder(r.Body).Decode(&body)
		log.add(strings.TrimSpace("hook " + strings.TrimPrefix(r.URL.Path, "/hooks/") + " " + body.Reason))
		_, _ = io.WriteString(w, `{"ok":true,"result":{}}`)
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
}

// loggingRunner hands out fakeHandles whose Stop is recorded as "signal".
type loggingRunner struct {
	line   string
	log    *eventLog
	mu     sync.Mutex
	starts int
	last   *fakeHandle
}

type loggingHandle struct {
	*fakeHandle
	log *eventLog
}

func (h loggingHandle) Stop(grace time.Duration) error {
	h.log.add("signal")
	return h.fakeHandle.Stop(grace)
}

func (r *loggingRunner) Start(SpawnSpec, io.Writer) (ProcHandle, error) {
	h := &fakeHandle{hs: make(chan HandshakeResult, 1), done: make(chan struct{})}
	h.hs <- HandshakeResult{Line: []byte(r.line)}
	r.mu.Lock()
	r.starts++
	r.last = h
	r.mu.Unlock()
	return loggingHandle{fakeHandle: h, log: r.log}, nil
}

func (r *loggingRunner) handle() *fakeHandle {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.last
}

func (r *loggingRunner) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.starts
}

// stopModuleManifest is a protocol 2 manifest that declares module.stop.
func stopModuleManifest(hooks ...string) Manifest {
	return Manifest{Name: "mod", Version: "1.0.0", ProtocolVersion: modproto.ProtocolV2, Exec: "run.sh", Hooks: hooks}
}

type supervisorRig struct {
	sup    *Supervisor
	runner *loggingRunner
	log    *eventLog
	status *atomic.Int32
	states chan string
	served chan bool
}

func newSupervisorRig(t *testing.T, m Manifest, mutate func(*SupervisorConfig)) *supervisorRig {
	t.Helper()
	sock := filepath.Join(testutil.ShortDir(t), "m.sock")
	rig := &supervisorRig{log: &eventLog{}, status: &atomic.Int32{}, states: make(chan string, 64), served: make(chan bool, 64)}
	rig.status.Store(200)
	moduleSocket(t, sock, rig.status, rig.log)
	protocol := m.ProtocolVersion
	if protocol == 0 {
		protocol = ProtocolVersion
	}
	line, _ := json.Marshal(map[string]any{"name": m.Name, "version": "1.0.0", "types": m.Types, "protocol_version": protocol, "socket": sock})
	rig.runner = &loggingRunner{line: string(line), log: rig.log}
	cfg := SupervisorConfig{
		Name: m.Name, Manifest: m, Spec: SpawnSpec{Name: m.Name, Socket: sock},
		Runner: rig.runner, Client: NewClient(sock),
		OnState: func(state string, _ map[string]any) { rig.states <- state },
		OnRunning: func(running bool) error {
			rig.log.add(map[bool]string{true: "serving", false: "withdrawn"}[running])
			rig.served <- running
			return nil
		},
		Clock: func() time.Time { return time.Unix(0, 0) },
		After: func(time.Duration) <-chan time.Time { return time.After(time.Millisecond) },
		Log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	if mutate != nil {
		mutate(&cfg)
	}
	rig.sup = NewSupervisor(cfg)
	return rig
}

func (rig *supervisorRig) waitState(t *testing.T, want string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case got := <-rig.states:
			if got == want {
				return
			}
		case <-deadline:
			t.Fatalf("state %q never reached; events %v", want, rig.log.get())
		}
	}
}

// The supervisor reports "running" before OnRunning records "serving".
func (rig *supervisorRig) waitReactivation(t *testing.T) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for _, want := range []bool{true, false, true} {
		select {
		case got := <-rig.served:
			if got != want {
				t.Fatalf("OnRunning(%t), want %t; events %v", got, want, rig.log.get())
			}
		case <-deadline:
			t.Fatalf("waiting for OnRunning(%t); events %v", want, rig.log.get())
		}
	}
}

func TestSupervisorDefaultHookTimeout(t *testing.T) {
	t.Parallel()
	if got := NewSupervisor(SupervisorConfig{}).cfg.HookTimeout; got != modproto.HookTimeout {
		t.Fatalf("default HookTimeout = %v, want %v", got, modproto.HookTimeout)
	}
}

// A cancelled life is withdrawn, then asked to stop with the reason of whoever
// cancelled it, and only then signalled.
func TestSupervisorCancelSendsReasonBeforeSignal(t *testing.T) {
	t.Parallel()
	rig := newSupervisorRig(t, stopModuleManifest(modproto.HookModuleStop), func(c *SupervisorConfig) {
		c.StopReason = func() string { return modproto.StopReasonDisable }
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { rig.sup.Run(ctx); close(done) }()
	rig.waitState(t, "running")
	cancel()
	<-done
	want := []string{"serving", "withdrawn", "hook module.stop disable", "signal"}
	if got := rig.log.get(); !slices.Equal(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
}

// Three failed health checks restart the module with handoff before the
// signal; the next life serves again.
func TestSupervisorHealthRestartSendsHandoffBeforeSignal(t *testing.T) {
	t.Parallel()
	rig := newSupervisorRig(t, stopModuleManifest(modproto.HookModuleStop), nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go rig.sup.Run(ctx)
	rig.waitState(t, "running")
	rig.status.Store(500)
	rig.waitState(t, "unhealthy")
	rig.status.Store(200)
	rig.waitState(t, "running")
	rig.waitReactivation(t)
	got := rig.log.get()
	want := []string{"serving", "withdrawn", "hook module.stop handoff", "signal", "serving"}
	if len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
		t.Fatalf("events = %v, want prefix %v", got, want)
	}
}

// A crashed process gets no module.stop; the life is still withdrawn.
func TestSupervisorCrashSendsNoHook(t *testing.T) {
	t.Parallel()
	rig := newSupervisorRig(t, stopModuleManifest(modproto.HookModuleStop), nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go rig.sup.Run(ctx)
	rig.waitState(t, "running")
	close(rig.runner.handle().done) // the process exits on its own
	rig.waitState(t, "unhealthy")
	rig.waitState(t, "running")
	rig.waitReactivation(t)
	for _, e := range rig.log.get() {
		if strings.HasPrefix(e, "hook") {
			t.Fatalf("crash sent a hook: %v", rig.log.get())
		}
	}
	if got := rig.log.get(); len(got) < 2 || got[0] != "serving" || got[1] != "withdrawn" {
		t.Fatalf("events = %v, want serving then withdrawn", got)
	}
}

// A module that does not declare module.stop, and every protocol 1 module,
// is stopped by the signal alone.
func TestSupervisorNoHookWithoutDeclaration(t *testing.T) {
	t.Parallel()
	protocol1, err := ParseManifest([]byte(goodManifest))
	if err != nil {
		t.Fatal(err)
	}
	for name, m := range map[string]Manifest{"module without hook": stopModuleManifest(), "protocol 1": protocol1} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rig := newSupervisorRig(t, m, func(c *SupervisorConfig) {
				if !m.IsModule() {
					c.OnRunning = nil
				}
			})
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() { rig.sup.Run(ctx); close(done) }()
			rig.waitState(t, "running")
			cancel()
			<-done
			for _, e := range rig.log.get() {
				if strings.HasPrefix(e, "hook") {
					t.Fatalf("events = %v, want no hook", rig.log.get())
				}
			}
		})
	}
}

// A refused life ends in "error" with the reason, is stopped and is not
// restarted.
func TestSupervisorRefusedLifeIsNotRestarted(t *testing.T) {
	t.Parallel()
	var detail atomic.Value
	rig := newSupervisorRig(t, stopModuleManifest(modproto.HookModuleStop), func(c *SupervisorConfig) {
		c.OnRunning = func(running bool) error {
			if running {
				return errors.New("route GET /api/x is already owned by the core")
			}
			t.Error("a refused life must not be withdrawn")
			return nil
		}
		onState := c.OnState
		c.OnState = func(state string, health map[string]any) {
			if state == "error" {
				detail.Store(health["detail"])
			}
			onState(state, health)
		}
	})
	done := make(chan struct{})
	go func() { rig.sup.Run(context.Background()); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run kept going after a refused life")
	}
	if d, _ := detail.Load().(string); !strings.Contains(d, "already owned by the core") {
		t.Fatalf("error detail = %q", d)
	}
	if n := rig.runner.count(); n != 1 {
		t.Fatalf("starts = %d, want 1", n)
	}
	if got, want := rig.log.get(), []string{"hook module.stop stop", "signal"}; !slices.Equal(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
}
