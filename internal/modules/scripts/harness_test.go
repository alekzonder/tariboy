package scripts

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/testutil"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// testClock is time.Now until a test fixes it.
type testClock struct {
	mu    sync.Mutex
	fixed time.Time
}

func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fixed.IsZero() {
		return time.Now()
	}
	return c.fixed
}

func (c *testClock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fixed = t
}

// harness holds what two module processes in a row share: the database, the
// core and the agent directory. Every supervisor it starts is stopped, and
// every script process group it saw is killed, when the test ends.
type harness struct {
	st        *Store
	core      *fakeCore
	clock     *testClock
	agentsDir string
	agentDir  string
	workdir   string
	results   atomic.Int32

	mu    sync.Mutex
	pids  []int
	sups  []*Supervisor
	grace time.Duration
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{clock: &testClock{}, core: newFakeCore(), agentsDir: t.TempDir(), workdir: t.TempDir(), grace: scriptCancelGrace}
	st, err := OpenStore(filepath.Join(t.TempDir(), "scripts.db"), h.clock.now)
	if err != nil {
		t.Fatal(err)
	}
	h.st = st
	h.agentDir = filepath.Join(h.agentsDir, "worker")
	h.core.addAgent("worker", h.agentDir, h.workdir)
	// Registered after the temporary directories, so it runs before they are
	// removed: no child process or goroutine outlives the test.
	t.Cleanup(func() {
		h.mu.Lock()
		pids, sups := append([]int(nil), h.pids...), append([]*Supervisor(nil), h.sups...)
		h.mu.Unlock()
		for _, s := range sups {
			s.Stop(modproto.StopReasonHandoff)
		}
		for _, pid := range pids {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		}
		for _, s := range sups {
			s.bg.Wait()
		}
		st.Close()
	})
	return h
}

// supervisor returns a supervisor on the harness without starting it.
func (h *harness) supervisor() *Supervisor {
	s := NewSupervisor(SupervisorConfig{
		Store: h.st, Core: h.core, Self: os.Args[0], Clock: h.clock.now, Log: discardLog(),
		OnResult: func() { h.results.Add(1) },
	})
	s.grace = h.grace
	h.mu.Lock()
	h.sups = append(h.sups, s)
	h.mu.Unlock()
	return s
}

// start starts a supervisor, as one module process.
func (h *harness) start(t *testing.T) *Supervisor {
	t.Helper()
	s := h.supervisor()
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s
}

func (h *harness) track(pid int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pids = append(h.pids, pid)
}

// awaitRun waits until the run satisfies want; a run with a pid is tracked
// for the cleanup.
func (h *harness) awaitRun(t *testing.T, id string, want func(Run) bool) Run {
	t.Helper()
	var r Run
	var err error
	if testutil.WaitFor(5*time.Second, func() bool {
		r, err = h.st.GetRun("worker", id)
		if err == nil && r.PID != nil {
			h.track(*r.PID)
		}
		return err == nil && want(r)
	}) {
		return r
	}
	t.Fatalf("script %s did not reach expected state: %#v %v", id, r, err)
	return Run{}
}

// runUntilLogged starts a one-shot script and waits until its log holds want.
func (h *harness) runUntilLogged(t *testing.T, s *Supervisor, command, want string) Run {
	t.Helper()
	_, run, err := s.RunOnce("worker", CreateOnce{Name: "long", Description: "test", Command: command})
	if err != nil {
		t.Fatal(err)
	}
	run = h.awaitRun(t, run.ID, func(r Run) bool { return r.Status == RunRunning && r.PID != nil })
	if !testutil.WaitFor(5*time.Second, func() bool {
		out, _ := os.ReadFile(run.LogPath)
		return strings.Contains(string(out), want)
	}) {
		out, _ := os.ReadFile(run.LogPath)
		t.Fatalf("script log %q does not contain %q", out, want)
	}
	return run
}

// letters publishes the outbox and returns the data of every script.result
// letter the core received.
func (h *harness) letters(t *testing.T) []map[string]any {
	t.Helper()
	if err := NewPublisher(h.st, h.core, time.Now, discardLog()).Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for _, m := range h.core.mail() {
		if m.Kind == "script.result" {
			out = append(out, m.Data)
		}
	}
	return out
}

func (h *harness) outboxCount(t *testing.T, runID string) int {
	t.Helper()
	var n int
	if err := h.st.db.QueryRow(`SELECT COUNT(*) FROM script_result_outbox WHERE run_id=?`, runID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func groupAlive(pid int) bool { return syscall.Kill(-pid, 0) == nil }
