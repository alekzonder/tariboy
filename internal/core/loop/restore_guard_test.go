package loop

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/backup"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/events"
	"github.com/alekzonder/tariboy/internal/core/shim"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/testutil"
)

func restoreBarrier(t *testing.T) (block, resume func(), entered <-chan struct{}) {
	t.Helper()
	pause, release := make(chan struct{}), make(chan struct{})
	resume = sync.OnceFunc(func() { close(release) })
	t.Cleanup(resume)
	return sync.OnceFunc(func() { close(pause); <-release }), resume, pause
}

func awaitRestoreBarrier(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("iteration did not reach barrier")
	}
}

func restoreSmoke(t *testing.T, m *Manager, s *store.Store) func() error {
	t.Helper()
	var archive bytes.Buffer
	if _, err := backup.Build(&archive, s, m.cfg.AgentsDir, "smoke", backup.Options{}, time.Now); err != nil {
		t.Fatal(err)
	}
	return func() error {
		_, err := backup.Restore(bytes.NewReader(archive.Bytes()), s, m.cfg.AgentsDir, backup.RestoreOptions{
			Force: true, Context: t.Context(), BeginRestore: m.BeginRestore,
		})
		return err
	}
}

func TestRestoreDuringIterationEffects(t *testing.T) {
	t.Parallel()
	for _, outcome := range []*Outcome{nil, {Status: "done", DoneFlag: true}} {
		name := "error"
		if outcome != nil {
			name = "done"
		}
		t.Run(name, func(t *testing.T) {
			r := &killBlockingRunner{started: make(chan string, 1), returnAfterCancel: outcome}
			m, as, _, s := newManager(t, r)
			t.Cleanup(m.Shutdown)
			if _, err := m.Run(dispatch.RunSpec{ImageRef: "basic:latest", Name: "smoke", Harness: "stub", Capabilities: []string{"context"}}); err != nil {
				t.Fatal(err)
			}
			if _, err := m.Exec("smoke", ""); err != nil {
				t.Fatal(err)
			}
			rt := m.runtimes.runtime("smoke")
			var id string
			select {
			case id = <-r.started:
			case <-time.After(5 * time.Second):
				t.Fatal("runner did not start")
			}
			beforeEnd, resumeEnd, atEnd := restoreBarrier(t)
			beforeClose, resumeClose, atClose := restoreBarrier(t)
			rt.engine.SetIterationEnd(func(string, string) agent.IterationEnd {
				beforeEnd()
				return agent.IterationEnd{}
			})
			rt.engine.SetOnIterationClose(func(string, string) { beforeClose() })
			restore := restoreSmoke(t, m, s)
			assertBusy := func(status agent.IterationStatus) {
				t.Helper()
				if err := restore(); err == nil || !strings.Contains(err.Error(), "retry") {
					t.Fatalf("restore during %s: %v", status, err)
				}
				if got, err := as.GetIteration("smoke", id); err != nil || got.Status != status ||
					persistedAgent(t, as, "smoke").ModuleView().Incarnation != rt.engine.incarnation || m.runtimes.runtime("smoke") != rt {
					t.Fatalf("refusal changed owner, runtime or row: %+v, %v", got, err)
				}
			}
			assertBusy(agent.IterationRunning)
			rt.engine.AbortCurrent(id)
			awaitRestoreBarrier(t, atEnd)
			if got := rt.engine.CurrentIterationID(); got != "" {
				t.Fatalf("current id at terminal write = %q", got)
			}
			assertBusy(agent.IterationRunning)
			resumeEnd()
			awaitRestoreBarrier(t, atClose)
			status := agent.IterationHarnessError
			if outcome != nil {
				status = outcome.Status
			}
			assertBusy(status)
			resumeClose()
			if !testutil.WaitFor(5*time.Second, func() bool { return restore() == nil }) {
				t.Fatal("restore still refused after close")
			}
			if m.runtimes.runtime("smoke") != nil {
				t.Fatal("restore left a parked runtime")
			}
			if err := m.Start("smoke"); err != nil {
				t.Fatal(err)
			}
			next := m.runtimes.runtime("smoke")
			if next == nil || next == rt || next.engine.incarnation != persistedAgent(t, as, "smoke").ModuleView().Incarnation {
				t.Fatal("Start reused the replaced engine")
			}
		})
	}
}

func TestRestoreDuringDelayedStaleKill(t *testing.T) {
	t.Parallel()
	m, st, l, li := finalizeFixture(t, nil)
	old := staleKillTarget(st.owner)
	if err := m.cfg.Store.Remove(li.Agent); err != nil {
		t.Fatal(err)
	}
	if err := m.cfg.Store.Create(agent.Agent{Name: li.Agent, ImageRef: "basic:latest"}); err != nil {
		t.Fatal(err)
	}
	st.owner = persistedAgent(t, m.cfg.Store, li.Agent).ModuleView().Incarnation
	m.noteIterationGoal(li.Agent, li.ID, "new", time.Now())
	if err := m.recoverStaleKill(li.Agent, li.ID, old, l, errors.New("delayed failure")); err != nil {
		t.Errorf("stale recovery = %v", err)
	}
	if _, err := os.Stat(l.ShimSock()); err != nil || st.updates != 0 {
		t.Fatalf("recovery touched replacement: socket %v, writes %d", err, st.updates)
	}
	if key, ok := m.iterationTask(li.Agent, li.ID); !ok || key != "new" {
		t.Fatal("recovery forgot successor focus")
	}
}

func TestRestoreDuringRollbackAndFileFailure(t *testing.T) {
	t.Parallel()
	m, as, dir, s := newManager(t, &fakeRunner{})
	defer m.Shutdown()
	if err := as.Create(agent.Agent{Name: "smoke", ImageRef: "basic:latest"}); err != nil {
		t.Fatal(err)
	}
	m.cfg.Mail = nil
	if err := m.Start("smoke"); err != nil {
		t.Fatal(err)
	}
	rt := m.runtimes.runtime("smoke")
	path := filepath.Join(dir, "smoke", "CONTEXT.md")
	mustWrite(t, path, "archive")
	restore := restoreSmoke(t, m, s)
	if _, err := s.DB.Exec("CREATE TRIGGER refuse BEFORE INSERT ON agents BEGIN SELECT RAISE(ABORT,'rollback test'); END"); err != nil {
		t.Fatal(err)
	}
	if err := restore(); err == nil || !strings.Contains(err.Error(), "rollback test") {
		t.Fatalf("rollback: %v", err)
	}
	if _, err := s.DB.Exec("DROP TRIGGER refuse"); err != nil {
		t.Fatal(err)
	}
	if err := m.Start("smoke"); err != nil || m.runtimes.runtime("smoke") != rt {
		t.Fatalf("runtime lost on rollback: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := restore(); err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("unpack failure: %v", err)
	}
	if m.runtimes.runtime("smoke") != nil || rt.engine.incarnation == persistedAgent(t, as, "smoke").ModuleView().Incarnation {
		t.Fatal("unpack failure left old runtime or identity")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := restore(); err != nil {
		t.Fatal(err)
	}
}

func assertRestoreBusy(t *testing.T, m *Manager) {
	t.Helper()
	guard, err := m.BeginRestore(t.Context(), "smoke")
	if guard.Release != nil {
		defer guard.Release()
	}
	if err != nil || guard.Busy == nil {
		t.Fatalf("restore during active work: busy=%v err=%v", guard.Busy, err)
	}
}

func TestRestoreBusyWhileFinalizing(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"adopt", "stale-kill"} {
		t.Run(path, func(t *testing.T) {
			m, st, l, li := finalizeFixture(t, nil)
			t.Cleanup(m.Shutdown)
			pause, resume, entered := restoreBarrier(t)
			st.beforeCAS = pause
			var done <-chan struct{}
			if path == "adopt" {
				m.cfg.AdoptPollInterval = time.Millisecond
				li.ResultPath = l.ResultPath(li.ID)
				mustWrite(t, li.ResultPath, `{"exit_code":0}`)
				done = m.adopt(t.Context(), li, st.owner)
				assertRestoreBusy(t, m)
			} else {
				finished := make(chan struct{})
				done = finished
				go func() {
					defer close(finished)
					if err := m.recoverStaleKill(li.Agent, li.ID, staleKillTarget(st.owner), l, errors.New("unreachable")); err != nil {
						t.Error(err)
					}
				}()
			}
			awaitRestoreBarrier(t, entered)
			assertRestoreBusy(t, m)
			resume()
			awaitRestoreBarrier(t, done)
			if st.updates != 1 || st.committedStat == "" {
				t.Fatalf("finalizations = %d, status = %q", st.updates, st.committedStat)
			}
			guard, err := m.BeginRestore(t.Context(), "smoke")
			if err != nil || guard.Busy != nil {
				t.Fatalf("restore after finish: %v %v", err, guard.Busy)
			}
			guard.Release()
		})
	}
}

func TestRestoreDuringMailTidy(t *testing.T) {
	t.Parallel()
	m, as, _, _ := newManager(t, &fakeRunner{})
	t.Cleanup(m.Shutdown)
	if err := as.Create(agent.Agent{Name: "smoke", ImageRef: "basic:latest"}); err != nil {
		t.Fatal(err)
	}
	pause, _, entered := restoreBarrier(t)
	m.cfg.TidyMail = func(context.Context, string) (bool, error) { pause(); return true, nil }
	if err := m.Start("smoke"); err != nil {
		t.Fatal(err)
	}
	awaitRestoreBarrier(t, entered)
	assertRestoreBusy(t, m)
}

func TestRestoreBusyReservation(t *testing.T) {
	t.Parallel()
	m, as, _, _ := newManager(t, &fakeRunner{})
	t.Cleanup(m.Shutdown)
	m.cfg.Mail = nil
	for _, name := range []string{"smoke", "other"} {
		if err := as.Create(agent.Agent{Name: name, ImageRef: "basic:latest"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Start("smoke"); err != nil {
		t.Fatal(err)
	}
	rt := m.runtimes.runtime("smoke")
	old := persistedAgent(t, as, "smoke")
	guard, err := m.BeginRestore(t.Context(), "smoke")
	if err != nil || guard.Busy != nil {
		t.Fatalf("reserve: %v %v", err, guard.Busy)
	}
	release := sync.OnceFunc(guard.Release)
	defer release()
	if err := m.Start("other"); err != nil {
		t.Fatal(err)
	}
	if err := m.Start("smoke"); err == nil {
		t.Error("Start rebound a reserved name")
	}
	if _, err := m.Exec("smoke", ""); err == nil {
		t.Error("Exec queued on a reserved name")
	}
	if err := m.Kill("smoke"); err == nil || !strings.Contains(err.Error(), "being restored") {
		t.Errorf("Kill on a reserved name = %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	waiting := make(chan error, 1)
	go func() {
		_, err := m.beginIterationUse(ctx, "smoke", rt.engine.incarnation)
		waiting <- err
	}()
	cancel()
	select {
	case err := <-waiting:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("wait = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("canceled worker still blocked")
	}
	rt.engine.Trigger("queued before commit")
	waitForBlockedIn(t, "(*Engine).runOnceGuarded", "(*agentRuntimes).beginUse")
	if err := as.Remove("smoke"); err != nil {
		t.Fatal(err)
	}
	if err := as.Create(agent.Agent{Name: "smoke", ImageRef: "basic:latest"}); err != nil {
		t.Fatal(err)
	}
	guard.Committed()
	release()
	if err := m.startAgent(old); !errors.Is(err, store.ErrAgentChanged) {
		t.Errorf("start from delayed lookup = %v", err)
	}
	if err := m.Start("smoke"); err != nil {
		t.Fatal(err)
	}
	if m.runtimes.runtime("smoke").engine.incarnation == rt.engine.incarnation {
		t.Fatal("replacement bound a stale engine")
	}
	if got := iterationCount(t, as, "smoke"); got != 0 {
		t.Fatalf("queued launch created %d rows", got)
	}
}

func TestRestoreDuringRestart(t *testing.T) {
	t.Parallel()
	m, as, _, _ := newManager(t, &fakeRunner{})
	t.Cleanup(m.Shutdown)
	if err := as.Create(agent.Agent{Name: "smoke", ImageRef: "basic:latest", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	guard, err := m.BeginRestore(t.Context(), "smoke")
	if err != nil || guard.Busy != nil {
		t.Fatalf("reserve: %v %v", err, guard.Busy)
	}
	if err := m.Stop("smoke"); err == nil || !persistedAgent(t, as, "smoke").Enabled {
		t.Error("Stop disabled a reserved agent")
	}
	guard.Release()
	pause, resume, stopped := restoreBarrier(t)
	m.cfg.Emit = func(events.Event) { pause() }
	done := make(chan error, 1)
	go func() { done <- m.Restart("smoke") }()
	awaitRestoreBarrier(t, stopped)
	assertRestoreBusy(t, m)
	resume()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("restart blocked")
	}
}

func TestRestoreBusyReprovision(t *testing.T) {
	t.Parallel()
	m, as, dir, s := newManager(t, &fakeRunner{})
	t.Cleanup(m.Shutdown)
	name, err := m.Run(dispatch.RunSpec{ImageRef: "basic:latest", Name: "smoke", Harness: "stub"})
	if err != nil {
		t.Fatal(err)
	}
	buildBasic2(t, m.cfg.ImgStore)
	guard, err := m.BeginRestore(t.Context(), name)
	if err != nil || guard.Busy != nil {
		t.Fatalf("reserve: %v %v", err, guard.Busy)
	}
	defer guard.Release()
	// Model the import phase after commit and file unpack, before release.
	guard.Committed()
	before := persistedAgent(t, as, name)
	for _, sub := range []string{"image", "bin"} {
		mustWrite(t, filepath.Join(dir, name, sub, "marker"), "restored")
	}
	if err := m.Reprovision(name, "basic2:latest"); err == nil || !strings.Contains(err.Error(), "being restored") {
		t.Errorf("Reprovision during restore = %v", err)
	}
	if got := persistedAgent(t, as, name); !reflect.DeepEqual(got, before) {
		t.Errorf("refusal changed settings: image=%s enabled=%t", got.ImageRef, got.Enabled)
	}
	for _, sub := range []string{"image", "bin"} {
		if got, err := os.ReadFile(filepath.Join(dir, name, sub, "marker")); err != nil || string(got) != "restored" {
			t.Errorf("refusal changed %s: %q, %v", sub, got, err)
		}
	}
	if got := changedReasons(t, s, name); len(got) != 0 {
		t.Errorf("refusal wrote agent.changed: %v", got)
	}
}

func TestRestoreDuringKillDial(t *testing.T) {
	t.Parallel()
	r := &killBlockingRunner{started: make(chan string, 1), returnAfterCancel: &Outcome{Status: "done", DoneFlag: true}}
	m, as, _, s := newManager(t, r)
	t.Cleanup(m.Shutdown)
	pause, resume, dialing := restoreBarrier(t)
	m.cfg.ConnectShim = func(sock string) (*shim.Client, error) {
		pause()
		return shim.Connect(sock)
	}
	name, err := m.Run(dispatch.RunSpec{ImageRef: "basic:latest", Name: "smoke", Harness: "stub"})
	if err != nil {
		t.Fatal(err)
	}
	restore := restoreSmoke(t, m, s)
	if _, err := m.Exec(name, ""); err != nil {
		t.Fatal(err)
	}
	id := awaitCurrentIteration(t, m, name)
	rt := m.runtimes.runtime(name)
	killed := make(chan error, 1)
	go func() { killed <- m.Kill(name) }()
	awaitRestoreBarrier(t, dialing)
	// Let the original iteration finish and release its own use. Only the
	// pending connection can now keep a replacement off the same socket.
	rt.cancel()
	finished := make(chan struct{})
	go func() { m.wg.Wait(); close(finished) }()
	awaitRestoreBarrier(t, finished)
	if it, err := as.GetIteration(name, id); err != nil || it.Status != "done" {
		t.Fatalf("original iteration = %+v, %v", it, err)
	}
	if err := restore(); err == nil || !strings.Contains(err.Error(), "retry") {
		t.Errorf("restore during Kill dial = %v", err)
	}
	resume()
	select {
	case err := <-killed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Kill blocked after dial")
	}
	if err := restore(); err != nil {
		t.Fatalf("restore after Kill: %v", err)
	}
	if got := persistedAgent(t, as, name).ModuleView().Incarnation; got == rt.engine.incarnation {
		t.Fatal("restore did not replace the agent")
	}
}
