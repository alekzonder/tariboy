package tasksmodule

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

// Sequential because the two-store fixture sets HOME and owns the SDK lock.
func (h *privateFixture) archiveRuntime() (*Runtime, map[string]modkit.HookFunc) {
	r := h.recoveryRuntime(h.recoveryCore(nil, nil))
	r.iterationEvents.setLifetime(h.t.Context())
	drain(h.t, r.iterationEvents)
	hooks, err := r.privateGoalHooks()
	if err != nil {
		h.t.Fatal(err)
	}
	return r, hooks
}

func archiveCall(t *testing.T, hooks map[string]modkit.HookFunc, name string, req any) (any, error) {
	t.Helper()
	if hooks[name] == nil {
		t.Fatalf("missing private %s handler", name)
	}
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	return hooks[name](t.Context(), body)
}

func (h *privateFixture) markWorker(revision uint64) func() {
	h.t.Helper()
	release, err := h.refs.BeginRemoval(h.t.Context(), "worker")
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(release)
	if err := h.refs.BindRestore("worker", h.identity("worker"), revision); err != nil {
		h.t.Fatal(err)
	}
	return release
}

const archivePair = `{"current_task_key":"T-old","last_delivery_at":"` + transitionTime + `"}`

func TestGoalArchive(t *testing.T) {
	h := newPrivateFixture(t)
	h.goalAt(9)
	h.seed("UPDATE agents SET current_goal_task_key='T-stale'")
	_, hooks := h.archiveRuntime()
	for _, tc := range []struct{ sql, want string }{
		{"", archivePair},
		{"UPDATE task_agent_goals SET current_task_key=''", `{"current_task_key":"","last_delivery_at":"` + transitionTime + `"}`},
		{"UPDATE task_agent_goals SET last_delivery_at=''", `{"current_task_key":"","last_delivery_at":""}`},
		{"DELETE FROM task_agent_goals", `{}`},
	} {
		if tc.sql != "" {
			h.privateExec(tc.sql)
		}
		got, err := archiveCall(t, hooks, modproto.HookAgentExport, modproto.ExportRequest{Agent: "worker"})
		if err != nil || string(got.(modproto.ExportResponse).Data) != tc.want {
			t.Fatalf("want %s, got %+v, %v", tc.want, got, err)
		}
	}
	checkSchemaRows(t, h.db.reader, "SELECT agent FROM task_agent_goals")
	checkSchemaRows(t, h.core.Reader(), "SELECT current_goal_task_key FROM agents", "T-stale")
	h.markWorker(9)
	if _, err := archiveCall(t, hooks, modproto.HookAgentExport, modproto.ExportRequest{Agent: "worker"}); err == nil {
		t.Fatal("exported marked worker")
	}
}

func TestGoalImportOnce(t *testing.T) {
	h := newPrivateFixture(t)
	h.goalAt(9)
	r, hooks := h.archiveRuntime()
	h.privateExec("UPDATE goal_owners SET completion_seq=1,completion_id='old'")
	h.seed("DELETE FROM agents;INSERT INTO agents(name,image_ref,enabled,goal_enabled) VALUES ('worker','basic:latest',1,1)")
	req := modproto.ImportRequest{Agent: "worker", Incarnation: h.identity("worker"), Data: json.RawMessage(`{}`)}
	imp := func() error { _, err := archiveCall(t, hooks, modproto.HookAgentImport, req); return err }
	if imp() == nil {
		t.Fatal("accepted unmarked import")
	}
	release := h.markWorker(0)
	req.Incarnation = oldGoalID
	if imp() == nil {
		t.Fatal("accepted wrong incarnation")
	}
	req.Incarnation = h.identity("worker")
	for _, bad := range []string{
		"null", "[]", `{"current_task_key":""}`, `{"last_delivery_at":""}`, `{"extra":1}`,
		`{"current_task_key":null,"last_delivery_at":""}`,
		`{"current_task_key":"","last_delivery_at":"bad"}`,
		`{"current_task_key":"","current_task_key":"","last_delivery_at":""}`,
		`{"current_task_key":"","last_delivery_at":1}`,
	} {
		req.Data = json.RawMessage(bad)
		if imp() == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	h.checkTransition(9, "T-old", transitionTime)
	req.Data = json.RawMessage(`{}`)
	if err := imp(); err != nil {
		t.Fatal(err)
	}
	checkSchemaRows(t, h.db.reader, recoveryEvidence, "0:")
	checkSchemaRows(t, h.db.reader, "SELECT generation FROM goal_owner_epoch", "1")
	checkSchemaRows(t, h.db.reader, "SELECT agent FROM task_agent_goals")
	req.Data = json.RawMessage(archivePair)
	if imp() == nil {
		t.Fatal("accepted duplicate without a pair")
	}
	if err := r.goalProjection.Sync(t.Context(), "worker"); err == nil {
		t.Fatal("repaired during import")
	}
	seedTask(t, h.db.goals, "T-1", "agent:worker", "P2", "open", modkit.FormatTime(goalNow))
	marked, err := r.goal.agents.Agent(t.Context(), "worker")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.db.goals.EnsureGoalState(t.Context(), marked); err == nil {
		t.Fatal("seeded during import")
	}
	if _, err := h.db.goals.Set(t.Context(), marked, "T-1", goalNow); err == nil {
		t.Fatal("selected during import")
	}
	checkSchemaRows(t, h.db.reader, "SELECT agent FROM task_agent_goals")
	if got := r.goalProjection.pending["worker"]; got != 1 {
		t.Fatalf("queued %d repairs, want one", got)
	}
	release()
	view, err := r.goal.agents.Agent(t.Context(), "worker")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.goals.Set(t.Context(), view, "T-1", goalNow); err != nil {
		t.Fatal(err)
	}
	if imp() == nil {
		t.Fatal("accepted late duplicate")
	}
	h.checkTransition(0, "T-1", "")
}

func TestGoalArchiveMarkedSweep(t *testing.T) {
	h := newPrivateFixture(t)
	h.goalAt(9)
	r, hooks := h.archiveRuntime()
	h.seed("DELETE FROM agents;INSERT INTO agents(name,image_ref,enabled,goal_enabled,goal_config_revision) VALUES ('worker','basic:latest',1,1,7)")
	release := h.markWorker(7)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	p := r.iterationEvents
	if err := p.recoverGoals(ctx); err != nil {
		t.Fatal(err)
	}
	h.checkTransition(9, "T-old", transitionTime)
	h.seed("UPDATE agents SET goal_enabled=0,goal_config_revision=8;" + retainedDisable)
	if err := p.Drain(ctx); err == nil || p.appliedSeq.Load() != 0 || ctx.Err() != nil {
		t.Fatalf("marked toggle advanced or spun: %v", err)
	}
	req := modproto.ImportRequest{Agent: "worker", Incarnation: h.identity("worker"), Data: json.RawMessage(archivePair)}
	if _, err := archiveCall(t, hooks, modproto.HookAgentImport, req); err != nil {
		t.Fatal(err)
	}
	h.checkTransition(7, "T-old", transitionTime)
	release()
	drain(t, p)
	h.checkTransition(8, "", transitionTime)
	checkSchemaRows(t, h.db.reader, "SELECT seq FROM task_event_cursor WHERE name='iteration'", "1")
}

func TestGoalExportEpoch(t *testing.T) {
	h := newPrivateFixture(t)
	h.goalAt(9)
	var pause atomic.Bool
	entered, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	env := h.recoveryCore(func(api http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
			if q.URL.Path == modproto.APIPrefix+"agents/worker" && pause.CompareAndSwap(true, false) {
				close(entered)
				<-release
			}
			api.ServeHTTP(w, q)
		})
	}, nil)
	r := h.recoveryRuntime(env)
	r.iterationEvents.setLifetime(t.Context())
	drain(t, r.iterationEvents)
	hooks, err := r.privateGoalHooks()
	if err != nil {
		t.Fatal(err)
	}
	pause.Store(true)
	done := make(chan error, 1)
	go func() {
		_, err := hooks[modproto.HookAgentExport](t.Context(), json.RawMessage(`{"agent":"worker"}`))
		done <- err
	}()
	awaitRecovery(t, entered)
	(&poolRemoval{privateFixture: h}).probeWriters()
	h.privateExec("UPDATE goal_owner_epoch SET generation=generation+1")
	resume()
	if err := awaitRecovery(t, done); !errors.Is(err, errGoalOwnerChanged) {
		t.Fatalf("epoch changed during export: %v", err)
	}
}
