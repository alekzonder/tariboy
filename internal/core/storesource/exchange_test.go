package storesource_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/storesource"
	storesmodule "github.com/alekzonder/tariboy/internal/modules/stores"
	"github.com/alekzonder/tariboy/internal/modules/stores/catalogdb"
	"github.com/alekzonder/tariboy/internal/storeproto"
	"github.com/alekzonder/tariboy/internal/stores"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// Only process launch is simulated. Each pin captures one lifetime while
// successive listeners reuse the same socket path.
type launch struct {
	socket       string
	life         context.Context
	stop         context.CancelFunc
	beforeReturn func()
}

type pin struct {
	socket    string
	ctx, life context.Context
	cancel    context.CancelFunc
}

func (l *launch) PinStoreSource(ctx context.Context) (storesource.Pin, bool) {
	if l.life.Err() != nil {
		return nil, false
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(l.life, cancel)
	p := &pin{l.socket, ctx, l.life, func() { stop(); cancel() }}
	if l.beforeReturn != nil {
		l.beforeReturn()
	}
	return p, true
}

func (p *pin) Context() context.Context { return p.ctx }
func (p *pin) Alive() bool              { return p.life.Err() == nil && p.ctx.Err() == nil }
func (p *pin) Release()                 { p.cancel() }
func (p *pin) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "unix", p.socket)
}

const (
	selector = "team/demo"
	lock     = testutil.GitHubSkillLock
)

type exchange struct {
	launch
	client              *storesource.Provider
	catalog             *stores.Catalog
	ctx                 context.Context
	root, commit, trace string
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
}

// These tests run sequentially because the Git fixture uses PATH and
// the production catalog lock is process-wide.
func newExchange(t *testing.T, beforeFetch string) *exchange {
	t.Helper()
	base, runtime, root := t.TempDir(), testutil.ShortDir(t), t.TempDir()
	t.Setenv("TARIBOY_BASE_DIR", base)
	t.Setenv("TARIBOY_RUNTIME_DIR", runtime)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	trace := filepath.Join(testutil.SkillGit(t, beforeFetch), "trace")
	write(t, filepath.Join(root, "skills-lock.json"), lock)
	write(t, filepath.Join(root, "workflows/demo/Workflowfile.yaml"), "version: 1\n")
	const image = "schema_version: 2\ncapabilities: []\nprompts: []\n"
	write(t, filepath.Join(root, "images/base/Tariboyfile.yaml"), image)
	write(t, filepath.Join(root, "images/base/inherited"), "from parent")
	demo := filepath.Join(root, "images/demo/Tariboyfile.yaml")
	write(t, demo, image+"extends: [../base]\n")
	for _, args := range [][]string{
		{"init", "-q"},
		{"add", "."},
		{"-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-qm", "test"},
	} {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s (%v)", args, out, err)
		}
	}
	write(t, demo, image)
	db, err := catalogdb.OpenDB(base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	catalog := stores.New(db, base, nil)
	reg, err := catalog.Add(t.Context(), "team", root, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	f := &exchange{catalog: catalog, ctx: ctx, root: root, commit: reg.Commit, trace: trace}
	f.socket = filepath.Join(runtime, "stores.sock")
	f.client = storesource.New(&f.launch)
	return f
}

func (f *exchange) serve(t *testing.T, wrap func(http.Handler) http.Handler) *http.Server {
	t.Helper()
	listener, err := net.Listen("unix", f.socket)
	if err != nil {
		t.Fatal(err)
	}
	f.life, f.stop = context.WithCancel(f.ctx)
	t.Cleanup(f.stop)
	module := modkit.Module{Routes: storesmodule.SourceRoutes(f.catalog, filepath.Join(f.catalog.BaseDir, "modules"))}
	srv := &http.Server{Handler: module.Handler()}
	if wrap != nil {
		srv.Handler = wrap(srv.Handler)
	}
	go srv.Serve(listener)
	t.Cleanup(func() { srv.Close() })
	return srv
}

func (f *exchange) workflow(t *testing.T) *storesource.Source {
	t.Helper()
	s, err := f.client.OpenWorkflow(f.ctx, selector)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if s.Path != filepath.Join(f.root, "workflows/demo") {
		t.Fatalf("workflow path %q", s.Path)
	}
	if err := s.Check(f.ctx); err != nil {
		t.Fatal(err)
	}
	return s
}

func (f *exchange) busy(t *testing.T) {
	t.Helper()
	_, release, err := f.catalog.PrepareWorkflowBuildContext(f.ctx, selector, time.Millisecond)
	if release != nil {
		release()
	}
	if !errors.Is(err, stores.ErrCatalogBusy) {
		t.Fatalf("expected held catalog, got %v", err)
	}
}

func missing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected %s removed, got %v", path, err)
	}
}

func TestStoreSourceExchange(t *testing.T) {
	f := newExchange(t, "")
	f.serve(t, nil)
	manual, err := f.client.OpenImage(f.ctx, selector)
	if err != nil {
		t.Fatal(err)
	}
	defer manual.Close()
	checkout := filepath.Join(f.root, "images/demo")
	if manual.Name != "demo" || manual.Path != checkout || manual.SourcePath != checkout || manual.Commit != "" || manual.LockDigest != "" {
		t.Fatalf("manual source %+v", manual)
	}
	missing(t, f.trace)
	path, err := manual.Prepare(f.ctx, nil)
	if err != nil || path == checkout {
		t.Fatalf("manual prepare %q, %v", path, err)
	}
	if _, err := os.Stat(filepath.Join(path, "../../.agents/skills/demo/SKILL.md")); err != nil {
		t.Fatal(err)
	}
	missing(t, filepath.Join(f.root, ".agents"))
	if err := manual.Check(f.ctx); err != nil {
		t.Fatal(err)
	}
	manual.Close()

	auto, err := f.client.OpenAuto(f.ctx, selector)
	if err != nil {
		t.Fatal(err)
	}
	defer auto.Close()
	missing(t, path)
	record := fmt.Sprintf("skills-lock.json\x00%x\n", sha256.Sum256([]byte(lock)))
	wantDigest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(record)))
	if auto.Name != "demo" || auto.Path == checkout || auto.SourcePath != checkout || auto.Commit != f.commit || auto.LockDigest != wantDigest {
		t.Fatalf("automatic source %+v, want commit %s and digest %s", auto, f.commit, wantDigest)
	}
	var logs bytes.Buffer
	assembly, err := auto.Prepare(f.ctx, &logs)
	if err != nil || !bytes.Contains(logs.Bytes(), []byte("restore skills-lock.json in ")) {
		t.Fatalf("prepare %q: logs %q, %v", assembly, logs.String(), err)
	}
	if err := auto.Check(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.busy(t)
	if got, err := os.ReadFile(filepath.Join(assembly, "inherited")); err != nil || string(got) != "from parent" {
		t.Fatalf("parent layer %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(auto.Path, "Tariboyfile.yaml")); err != nil {
		t.Fatal(err)
	}
	auto.Close()
	f.workflow(t)
	missing(t, assembly)
	missing(t, auto.Path)
	f.busy(t)
}

func wait(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("Store source did not stop")
	}
}

type progress struct {
	bytes.Buffer
	trace     string
	interrupt func()
}

func (p *progress) Write(data []byte) (int, error) {
	n, err := p.Buffer.Write(data)
	if p.interrupt != nil && bytes.Contains(p.Bytes(), []byte("restore skills-lock.json in ")) {
		if !testutil.WaitFor(5*time.Second, func() bool {
			_, err := os.Stat(p.trace)
			return err == nil
		}) {
			return n, errors.New("Git fetch did not start")
		}
		p.interrupt()
		p.interrupt = nil
	}
	return n, err
}

func TestStoreSourceSetupInterrupted(t *testing.T) {
	for _, reason := range []string{"failure", "lost confirm", "cancel", "disconnect"} {
		t.Run(reason, func(t *testing.T) {
			beforeFetch := "read -r line < \"$GATE\""
			if reason == "failure" {
				beforeFetch = "exit 1"
			}
			f := newExchange(t, beforeFetch)
			gate := filepath.Join(f.catalog.BaseDir, "gate")
			if err := syscall.Mkfifo(gate, 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("GATE", gate)
			var confirms atomic.Int32
			srv := f.serve(t, func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					next.ServeHTTP(w, r)
					if r.URL.Path == storeproto.ConfirmPath {
						confirms.Add(1)
						if reason == "lost confirm" {
							// Discard the buffered response after the real handler signalled setup.
							panic(http.ErrAbortHandler)
						}
					}
				})
			})
			s, err := f.client.OpenAuto(f.ctx, selector)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			ctx, cancel := context.WithCancel(f.ctx)
			defer cancel()
			out := &progress{trace: f.trace}
			switch reason {
			case "cancel":
				out.interrupt = cancel
			case "disconnect":
				out.interrupt = func() { srv.Close() }
			}
			if path, err := s.Prepare(ctx, out); path != "" || err == nil || f.ctx.Err() != nil || out.interrupt != nil {
				t.Fatalf("prepare %q: logs %q, %v", path, out.String(), err)
			} else if reason == "failure" {
				se, ok := errors.AsType[*modproto.ServiceError](err)
				if !ok || se.Status != 500 || se.Code != "internal" || !bytes.Contains(out.Bytes(), []byte("restore skills-lock.json in ")) {
					t.Fatalf("setup error %v, logs %q", err, out.String())
				}
			}
			wait(t, s.Done())
			if _, err := s.Prepare(f.ctx, nil); err == nil || confirms.Load() != 1 {
				t.Fatalf("replayed setup: %v, %d confirmations", err, confirms.Load())
			}
			if reason == "disconnect" {
				f.stop()
				f.serve(t, nil)
			}
			f.workflow(t)
			missing(t, s.Path)
		})
	}
}

func TestStoreSourceCancelAcquisition(t *testing.T) {
	f := newExchange(t, "exit 1")
	server := f.serve(t, nil)
	// Block the lookup after the source has acquired the catalog lock.
	db := f.catalog.DB
	if got := db.Stats().MaxOpenConnections; got != 1 {
		t.Fatalf("catalog connection limit = %d, want 1", got)
	}
	conn, err := db.Conn(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	before := db.Stats().WaitCount
	ctx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		s, err := f.client.OpenImage(ctx, selector)
		if err == nil || s != nil || ctx.Err() == nil || f.ctx.Err() != nil {
			t.Errorf("cancelled open %v, %v", s, err)
		}
	}()
	if !testutil.WaitFor(5*time.Second, func() bool { return db.Stats().WaitCount > before }) {
		t.Fatal("Store lookup did not block")
	}
	cancel()
	wait(t, finished)
	// No database connection is available yet. The lookup must have been cancelled.
	if err := server.Shutdown(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.stop()
	f.serve(t, nil)
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	f.workflow(t)
}

func TestStoreSourceControlFailure(t *testing.T) {
	for _, reason := range []string{"cancel", "stale ID"} {
		t.Run(reason, func(t *testing.T) {
			f := newExchange(t, "exit 1")
			ctx, cancel := context.WithCancel(f.ctx)
			defer cancel()
			var checks atomic.Int32
			f.serve(t, func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != storeproto.CheckPath || checks.Add(1) != 1 {
						next.ServeHTTP(w, r)
						return
					}
					if reason == "stale ID" {
						r.Body = io.NopCloser(strings.NewReader(fmt.Sprintf(`{"id":%q}`, rand.Text())))
					}
					next.ServeHTTP(w, r)
					if reason == "cancel" {
						// Cancel after validation but before the buffered acknowledgement.
						cancel()
						<-r.Context().Done()
					}
				})
			})
			s, err := f.client.OpenWorkflow(f.ctx, selector)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			err = s.Check(ctx)
			if err == nil || f.ctx.Err() != nil || checks.Load() != 1 {
				t.Fatalf("check returned %v after %d calls", err, checks.Load())
			}
			if reason == "stale ID" {
				se, ok := errors.AsType[*modproto.ServiceError](err)
				if !ok || se.Status != 404 || se.Code != "not_found" {
					t.Fatalf("lost control error %v", err)
				}
			}
			wait(t, s.Done())
			f.workflow(t)
		})
	}
}

func TestStoreSourceReplacement(t *testing.T) {
	f := newExchange(t, "exit 1")
	first := f.serve(t, nil)
	idle, cancel := context.WithCancel(f.ctx)
	defer cancel()
	s, err := f.client.OpenWorkflow(idle, selector)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	cancel()
	wait(t, s.Done())
	old := f.workflow(t)
	// Pause a second open after pinning the first instance. Resume only
	// when a new instance is already listening at the very same path.
	paused := f.launch
	pinned, resume, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	paused.beforeReturn = func() {
		close(pinned)
		select {
		case <-resume:
		case <-f.ctx.Done():
		}
	}
	go func() {
		defer close(finished)
		if _, err := storesource.New(&paused).OpenImage(f.ctx, selector); err == nil {
			t.Error("stale open succeeded")
		}
	}()
	wait(t, pinned)
	f.stop()
	// No caller close before draining the process.
	ctx, stop := context.WithTimeout(f.ctx, 5*time.Second)
	defer stop()
	if err := first.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	wait(t, old.Done())
	var requests atomic.Int32
	f.serve(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			next.ServeHTTP(w, r)
		})
	})
	close(resume)
	wait(t, finished)
	current := f.workflow(t)
	if old.Check(f.ctx) == nil || requests.Load() != 2 {
		t.Fatalf("stale request reached replacement (%d calls)", requests.Load())
	}
	old.Close()
	if err := current.Check(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.busy(t)
}
