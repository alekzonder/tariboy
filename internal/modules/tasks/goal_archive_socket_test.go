package tasksmodule

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/backup"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/testutil"
)

// Sequential because the SDK fixture owns both stores and sets HOME.
type archiveModules struct {
	*privateFixture
	hooks      map[string]modkit.HookFunc
	importGoal func(modproto.ImportRequest) error
	other      string
}

func (m *archiveModules) Export(name string) (map[string]json.RawMessage, error) {
	response, err := archiveCall(m.t, m.hooks, modproto.HookAgentExport, modproto.ExportRequest{Agent: name})
	if err != nil {
		return nil, err
	}
	return map[string]json.RawMessage{"tasks": response.(modproto.ExportResponse).Data, "zeta": json.RawMessage(`{"key":42}`)}, nil
}

func (m *archiveModules) Available(name string) bool { return name == "tasks" || name == "zeta" }

func (m *archiveModules) Import(name string, req modproto.ImportRequest) error {
	if name == "zeta" {
		var data struct{ Key int }
		if json.Unmarshal(req.Data, &data) != nil || data.Key != 42 {
			return errors.New("wrong second section")
		}
		m.other = req.Agent
		return nil
	}
	if m.importGoal != nil {
		return m.importGoal(req)
	}
	return m.apply(req)
}

func (m *archiveModules) apply(req modproto.ImportRequest) error {
	_, err := archiveCall(m.t, m.hooks, modproto.HookAgentImport, req)
	return err
}

func (m *archiveModules) build() []byte {
	m.t.Helper()
	checkSchemaRows(m.t, m.core.Reader(), "SELECT name FROM sqlite_schema WHERE name='task_agent_goals'")
	var arc bytes.Buffer
	if _, err := backup.Build(&arc, m.core, m.t.TempDir(), "worker", backup.Options{Modules: m}, nil); err != nil {
		m.t.Fatal(err)
	}
	return arc.Bytes()
}

func (m *archiveModules) restore(arc []byte, name string, begin func(context.Context, string) (backup.RestoreGuard, error)) error {
	m.t.Helper()
	m.other = ""
	result, err := backup.Restore(bytes.NewReader(arc), m.core, m.t.TempDir(), backup.RestoreOptions{
		Context: m.t.Context(), References: m.refs, Modules: m, NewName: name, Force: true, BeginRestore: begin,
	})
	if m.other != name || len(result.Skipped) != 0 || m.refs.Removing(name) {
		m.t.Fatalf("restore %s: second provider=%s skipped=%v err=%v", name, m.other, result.Skipped, err)
	}
	checkSchemaRows(m.t, m.core.Reader(), "SELECT name FROM sqlite_schema WHERE name='task_agent_goals'")
	return err
}

func TestGoalArchiveRestart(t *testing.T) {
	for _, tc := range []struct {
		name, key, delivery string
		revision            int
	}{
		{"before import", "T-stale", "", 9},
		{"lost reply", "T-old", transitionTime, 9},
		{"empty key", "", transitionTime, 9},
		{"absent", "T-stale", "", 9},
		{"toggle", "", transitionTime, 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, dir := filepath.Join(t.TempDir(), "core.db"), privateDatabaseDir(t)
			var id string
			if !t.Run("interrupt", func(t *testing.T) {
				id = interruptArchive(t, path, dir, tc.name)
				if id == "" {
					t.Fatal("interruptArchive returned an empty incarnation")
				}
			}) || id == "" {
				return
			}
			for _, phase := range []string{"recover", "restart"} {
				t.Run(phase, func(t *testing.T) {
					core, err := store.Open(path)
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { core.Close() })
					h := newPrivateFixtureAt(t, core, dir)
					r, _ := h.archiveRuntime()
					checkSchemaRows(t, h.db.reader, "SELECT incarnation FROM goal_owners", id)
					if err := r.goalProjection.SyncAll(t.Context()); err != nil {
						t.Fatal(err)
					}
					h.checkTransition(tc.revision, tc.key, tc.delivery)
					checkSchemaRows(t, core.Reader(), "SELECT current_goal_task_key||':'||last_goal_delivery_at FROM agents", tc.key+":"+tc.delivery)
				})
			}
		})
	}
}

// End the subtest to close both databases and
// release the SDK lock before the restart opens either file.
func interruptArchive(t *testing.T, path, dir, phase string) string {
	var id string
	h := newPrivateFixtureAt(t, storetest.OpenAt(t, path), dir)
	h.goalAt(9)
	h.seed("UPDATE agents SET current_goal_task_key='T-stale'")
	if phase == "empty key" {
		h.privateExec("UPDATE task_agent_goals SET current_task_key=''")
	}
	if phase == "absent" {
		h.privateExec("DELETE FROM task_agent_goals")
	}
	_, hooks := h.archiveRuntime()
	m := &archiveModules{privateFixture: h, hooks: hooks}
	arc := m.build()
	old := h.identity("worker")
	m.importGoal = func(req modproto.ImportRequest) error {
		id = h.identity("worker")
		if id == old || req.Incarnation != id {
			t.Fatal("restore did not replace worker")
		}
		if phase == "toggle" {
			agents := agent.NewStore(h.core)
			a, err := agents.Get("worker")
			if err != nil {
				t.Fatal(err)
			}
			a.GoalEnabled = false
			if err := agents.Update(a); err != nil {
				t.Fatal(err)
			}
		}
		if phase != "before import" {
			if err := m.apply(req); err != nil {
				t.Fatal(err)
			}
		}
		return context.DeadlineExceeded
	}
	if err := m.restore(arc, "worker", nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("lost reply: %v", err)
	}
	return id
}

func TestGoalArchiveAssignment(t *testing.T) {
	h := newPrivateFixture(t)
	h.populate()
	h.seed("UPDATE agents SET image_ref='basic:latest',enabled=1,goal_enabled=1")
	h.privateExec(`DELETE FROM task_event_cursor;
        DELETE FROM task_workflow_holders;
        UPDATE goal_owners SET completion_seq=0,completion_id='';
        UPDATE task_agent_goals SET last_delivery_at=''`)
	r, _ := h.archiveRuntime()
	release := h.markWorker(0)
	if n, err := r.service.DispatchPending(t.Context()); n != 0 || !errors.Is(err, errGoalRestoring) {
		t.Fatalf("marked assignment: %d, %v", n, err)
	}
	checkSchemaRows(t, h.db.reader, "SELECT agent FROM task_workflow_holders")
	release()
	if n, err := r.service.DispatchPending(t.Context()); n != 1 || err != nil {
		t.Fatalf("retry assignment: %d, %v", n, err)
	}
	checkSchemaRows(t, h.db.reader, "SELECT agent FROM task_workflow_holders", "worker")
}

// Let the caller time out while the server still has a live request.
// Hold either the GET itself or the verified registry reply before the write.
func TestGoalImportLate(t *testing.T) {
	for _, order := range []string{"before read", "hook first", "sweep first", "replacement first", "back to absence", "epoch drift", "queued cancellation"} {
		t.Run(order, func(t *testing.T) { testLateImport(t, order) })
	}
}

func testLateImport(t *testing.T, order string) {
	h := newPrivateFixture(t)
	h.goalAt(9)
	entered, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	var armed atomic.Bool
	env := h.recoveryCore(func(api http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
			if q.URL.Path != modproto.APIPrefix+"agents/clone" || !armed.Swap(false) {
				api.ServeHTTP(w, q)
				return
			}
			if order == "before read" {
				close(entered)
				<-release
				api.ServeHTTP(w, q)
				return
			}
			captured := httptest.NewRecorder()
			api.ServeHTTP(captured, q)
			close(entered)
			<-release
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(captured.Code)
			_, _ = w.Write(captured.Body.Bytes())
		})
	}, nil)
	r := h.recoveryRuntime(env)
	r.iterationEvents.setLifetime(t.Context())
	drain(t, r.iterationEvents)
	hooks, err := r.privateGoalHooks()
	if err != nil {
		t.Fatal(err)
	}
	m := &archiveModules{privateFixture: h, hooks: hooks}
	arc := m.build()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	var previous modproto.ImportRequest
	m.importGoal = func(req modproto.ImportRequest) error {
		previous = req
		body, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		armed.Store(true)
		go func() {
			_, err := hooks[modproto.HookAgentImport](ctx, body)
			done <- err
		}()
		awaitRecovery(t, entered)
		(&poolRemoval{privateFixture: h}).probeWriters()
		return context.DeadlineExceeded
	}
	if err := m.restore(arc, "clone", nil); !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "module tasks") {
		t.Fatalf("timeout: %v", err)
	}
	m.importGoal = nil
	finish := func() error { resume(); return awaitRecovery(t, done) }
	sweep := func() {
		if err := r.iterationEvents.recoverGoals(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	const key = "SELECT current_task_key||':'||last_delivery_at FROM task_agent_goals WHERE agent='clone'"
	switch order {
	case "before read":
		begin := func(context.Context, string) (backup.RestoreGuard, error) {
			if !h.refs.Removing("clone") || h.identity("clone") != previous.Incarnation {
				t.Fatal("missed second marker")
			}
			if err := finish(); !errors.Is(err, errGoalOwnerChanged) {
				t.Fatalf("accepted expired ID before second write: %v", err)
			}
			return backup.RestoreGuard{}, nil
		}
		m.importGoal = func(req modproto.ImportRequest) error {
			if err := m.apply(previous); !errors.Is(err, errGoalOwnerChanged) {
				t.Fatalf("accepted expired ID after second write: %v", err)
			}
			return m.apply(req)
		}
		if err := m.restore(arc, "clone", begin); err != nil {
			t.Fatal(err)
		}
		checkSchemaRows(t, h.db.reader, key, "T-old:"+transitionTime)
	case "hook first":
		if err := finish(); err != nil {
			t.Fatal(err)
		}
		sweep()
		checkSchemaRows(t, h.db.reader, key, "T-old:"+transitionTime)
	case "sweep first", "replacement first":
		if order == "sweep first" {
			sweep()
		} else if err := m.restore(arc, "clone", nil); err != nil {
			t.Fatal(err)
		}
		view, err := r.goal.agents.Agent(ctx, "clone")
		if err != nil {
			t.Fatal(err)
		}
		if err := h.db.goals.Reset(ctx, view); err != nil {
			t.Fatal(err)
		}
		want := ":" + transitionTime
		if order == "sweep first" {
			seedTask(t, h.db.goals, "T-1", "agent:clone", "P2", "open", modkit.FormatTime(goalNow))
			if _, err := h.db.goals.Set(ctx, view, "T-1", goalNow); err != nil {
				t.Fatal(err)
			}
			want = "T-1:"
		}
		wantErr := modkit.ErrCoreNotReady
		if order == "replacement first" {
			wantErr = errGoalOwnerChanged
		}
		if err := finish(); !errors.Is(err, wantErr) {
			t.Fatalf("late overwrite: %v", err)
		}
		checkSchemaRows(t, h.db.reader, key, want)
	case "back to absence":
		sweep()
		h.seed("DELETE FROM agents WHERE name='clone'")
		sweep()
		if err := finish(); !errors.Is(err, modkit.ErrCoreNotReady) {
			t.Fatalf("late owner resurrection: %v", err)
		}
		checkSchemaRows(t, h.db.reader, "SELECT agent FROM goal_owners", "worker")
	case "epoch drift":
		h.privateExec("UPDATE goal_owner_epoch SET generation=generation+1")
		if err := finish(); !errors.Is(err, errGoalOwnerChanged) {
			t.Fatalf("unrelated change: %v", err)
		}
		checkSchemaRows(t, h.db.reader, key)
	case "queued cancellation":
		conn, err := h.db.writer.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		waits := h.db.writer.Stats().WaitCount
		resume()
		if !testutil.WaitFor(3*time.Second, func() bool { return h.db.writer.Stats().WaitCount > waits }) {
			t.Fatal("hook did not queue")
		}
		cancel()
		if err := awaitRecovery(t, done); !errors.Is(err, context.Canceled) {
			t.Fatalf("queued cancellation: %v", err)
		}
		checkSchemaRows(t, h.db.reader, key)
	}
	checkSchemaRows(t, h.db.reader, "SELECT current_task_key FROM task_agent_goals WHERE agent='worker'", "T-old")
}

func TestGoalImportRollback(t *testing.T) {
	h := newPrivateFixture(t)
	h.goalAt(9)
	r, hooks := h.archiveRuntime()
	m := &archiveModules{privateFixture: h, hooks: hooks}
	arc := m.build()
	old := h.identity("worker")
	h.privateExec(`UPDATE task_agent_goals SET current_task_key='prior';
 CREATE TRIGGER reject_pair BEFORE INSERT ON task_agent_goals BEGIN SELECT RAISE(FAIL,'pair failed'); END`)
	if err := m.restore(arc, "worker", nil); err == nil || !strings.Contains(err.Error(), "pair failed") || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("failure: %v", err)
	}
	committed := h.identity("worker")
	if committed == old {
		t.Fatal("lost core commit")
	}
	checkSchemaRows(t, h.db.reader, "SELECT incarnation FROM goal_owners", old)
	checkSchemaRows(t, h.db.reader, "SELECT generation FROM goal_owner_epoch", "0")
	h.checkTransition(9, "prior", transitionTime)
	if err := r.goalProjection.Sync(t.Context(), "worker"); err == nil {
		t.Fatal("projected obsolete owner")
	}
	checkSchemaRows(t, h.core.Reader(), "SELECT current_goal_task_key FROM agents", "")
	h.privateExec("DROP TRIGGER reject_pair")
	if err := m.restore(arc, "worker", nil); err != nil {
		t.Fatal(err)
	}
	if h.identity("worker") == committed {
		t.Fatal("retry reused ID")
	}
	checkSchemaRows(t, h.db.reader, "SELECT incarnation FROM goal_owners", h.identity("worker"))
	h.checkTransition(9, "T-old", transitionTime)
}
