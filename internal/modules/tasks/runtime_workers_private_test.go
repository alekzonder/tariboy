package tasksmodule

// Sequential because newPrivateFixture isolates the environment. These
// tests control the workers inside Tasks. The daemon suite separately
// exercises delivery over the supervised process boundary.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/testutil"
)

func readyWorkerRuntime(t *testing.T, h *privateFixture) *Runtime {
	t.Helper()
	r := h.recoveryRuntime(h.recoveryCore(nil, nil))
	r.iterationEvents.setLifetime(t.Context())
	t.Cleanup(r.iterationEvents.joinDrains)
	drain(t, r.iterationEvents)
	if err := r.publisher.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestPrivateWorkerBudgetRetry(t *testing.T) {
	h := newPrivateFixture(t)
	r := readyWorkerRuntime(t, h)
	seedTask(t, h.db.goals, "T-1", "", "P2", "open", modkit.FormatTime(goalNow))
	h.privateExec("UPDATE tasks SET budget_usd=1 WHERE task_key='T-1'")
	h.seed(`INSERT INTO ai_requests(id,ts,agent,cost_usd,task_id) VALUES ('spent','2026-09-03T11:58:00Z','worker',1.5,'T-1');
		INSERT INTO module_events(type,agent,ts,data) VALUES ('ai.limit.exhausted','worker','2026-09-03T11:59:30Z','{"module":"tasks","value":"T-1"}')`)
	r.service.SetLedger(r.iterationEvents.Core)
	var calls []string
	r.cfg.Hooks.BudgetEventHook = func(key string) error {
		calls = append(calls, key)
		if len(calls) == 1 {
			return modkit.ErrCoreNotReady
		}
		return nil
	}
	apply := func() error {
		return drainBudgetEvents(t.Context(), r.iterationEvents.Core, r.budgetHandler(), r.cfg.Log)
	}
	if err := apply(); !errors.Is(err, modkit.ErrCoreNotReady) {
		t.Fatalf("first budget handler error = %v", err)
	}
	checkSchemaRows(t, h.db.reader, `SELECT seq FROM task_event_cursor WHERE name='budget'`)
	if err := apply(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(calls, []string{"T-1", "T-1"}) {
		t.Fatalf("handler calls = %v, want the failed call and its retry", calls)
	}
	checkSchemaRows(t, h.db.reader, `SELECT seq FROM task_event_cursor WHERE name='budget'`, "1")
	checkSchemaRows(t, h.db.reader, `SELECT manual_block_reason FROM tasks WHERE task_key='T-1'`, "budget exhausted: task T-1 spent $1.50 of $1.00")
}

// Hold completion under the reader lock, let another agent's preparation
// return, then fail the cursor save. A later drain must retry only the save.
func TestPrivateWorkerCompletionHoldsCursor(t *testing.T) {
	h := newPrivateFixture(t)
	h.goalAt(9)
	h.seed("INSERT INTO agents(name,image_ref,enabled) VALUES ('other','basic:latest',1)")
	r := readyWorkerRuntime(t, h)
	p := r.iterationEvents
	other, err := r.goal.agents.Agent(t.Context(), "other")
	if err != nil {
		t.Fatal(err)
	}
	h.seed(recoveryFinish)
	h.privateExec(`CREATE TRIGGER reject_iteration_cursor BEFORE INSERT ON task_event_cursor
		WHEN new.name='iteration' BEGIN SELECT RAISE(FAIL,'cursor failed'); END`)
	entered, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	var calls atomic.Int32
	r.cfg.Hooks.BeforeIterationCompleted = func(agent, id string) {
		if agent != "worker" || id != "finished" {
			t.Errorf("unexpected completion %s/%s", agent, id)
		}
		if calls.Add(1) == 1 {
			close(entered)
			select {
			case <-release:
			case <-t.Context().Done():
			}
		}
	}
	prep := Preparer{Goals: r.goalStore, Tasks: r.service, Drain: r.drainIterationEvents, drainTimeout: 100 * time.Millisecond}
	done := make(chan error, 1)
	go func() {
		_, err := prep.Prepare(t.Context(), modproto.IterationPrepareRequest{Agent: other.Name, AgentConfig: other, At: goalNow, Iteration: "other-1"})
		done <- err
	}()
	awaitRecovery(t, entered)
	if err := awaitRecovery(t, done); err != nil {
		t.Fatalf("preparation while worker completion held: %v", err)
	}
	checkSchemaRows(t, h.db.reader, `SELECT seq FROM task_event_cursor WHERE name='iteration'`, "0")
	select {
	case p.lock <- struct{}{}:
		p.release()
		t.Fatal("completion released the reader lock early")
	default:
	}
	resume()
	// A competing drain retries the outstanding save before reading again.
	if err := p.Drain(t.Context()); err == nil || !strings.Contains(err.Error(), "cursor failed") {
		t.Fatalf("expected the injected cursor failure, got %v", err)
	}
	checkSchemaRows(t, h.db.reader, `SELECT seq FROM task_event_cursor WHERE name='iteration'`, "0")
	h.privateExec("DROP TRIGGER reject_iteration_cursor")
	drain(t, p)
	checkSchemaRows(t, h.db.reader, `SELECT seq FROM task_event_cursor WHERE name='iteration'`, "1")
	if n := calls.Load(); n != 1 {
		t.Fatalf("completion calls = %d, want one", n)
	}
}

func TestPrivateWorkerRemovedRecipientCompletesOnce(t *testing.T) {
	h := newPrivateFixture(t)
	h.seed(recoveryFinish)
	r := h.recoveryRuntime(h.recoveryCore(nil, nil))
	p := r.iterationEvents
	p.setLifetime(t.Context())
	defer p.joinDrains()
	var calls []string
	r.cfg.Hooks.BeforeIterationCompleted = func(agent, id string) { calls = append(calls, agent+"/"+id) }
	drain(t, p)
	if err := r.publisher.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	drain(t, p)
	if !slices.Equal(calls, []string{"worker/finished"}) {
		t.Fatalf("completion calls = %v", calls)
	}
	checkSchemaRows(t, h.db.reader, `SELECT seq FROM task_event_cursor WHERE name='iteration'`, "1")
	checkSchemaRows(t, h.db.reader, `SELECT id FROM task_mail_close_outbox`)
}

// Both setup changes must coalesce into one scan. Hold each full scan
// before it reads any agent, then assign work silently after the setup
// scan has visited other. Only the stop event should wake the third pass.
func TestPrivateWorkerGoalScanOrder(t *testing.T) {
	h := newPrivateFixture(t)
	h.goalAt(9)
	h.seed("INSERT INTO agents(name,image_ref,enabled) VALUES ('other','basic:latest',1)")
	r := readyWorkerRuntime(t, h)
	ctx, cancel := context.WithCancel(t.Context())
	entered, release, done := make(chan struct{}, 1), make(chan struct{}, 1), make(chan struct{})
	r.goal.beforeReconcile = func() {
		select {
		case entered <- struct{}{}:
		case <-ctx.Done():
			return
		}
		select {
		case <-release:
		case <-ctx.Done():
		}
	}
	go func() {
		defer close(done)
		r.goal.Run(ctx)
	}()
	defer func() {
		cancel()
		awaitRecovery(t, done)
	}()
	awaitRecovery(t, entered)
	h.seed(`INSERT INTO module_events(type,agent,ts,data) VALUES
		('agent.changed','worker','2026-09-03T11:59:30Z','{"reason":"start"}'),
		('agent.changed','other','2026-09-03T11:59:31Z','{"reason":"start"}')`)
	drain(t, r.iterationEvents)
	checkSchemaRows(t, h.db.reader, `SELECT seq FROM task_event_cursor WHERE name='iteration'`, "2")
	release <- struct{}{}
	awaitRecovery(t, entered)
	seedTask(t, h.db.goals, "T-1", "agent:worker", "P0", "open", modkit.FormatTime(goalNow))
	release <- struct{}{}
	waitLetter := func(recipient, key string) {
		t.Helper()
		if !testutil.WaitFor(10*time.Second, func() bool {
			var n int
			if err := h.core.Reader().QueryRow(`SELECT COUNT(*) FROM mail WHERE kind='task.goal' AND recipient=? AND json_extract(data,'$.task_key')=?`, recipient, key).Scan(&n); err != nil {
				t.Fatal(err)
			}
			return n == 1
		}) {
			t.Fatalf("missing Goal letter for %s and %s", recipient, key)
		}
	}
	waitLetter("agent:worker", "T-1")
	seedTask(t, h.db.goals, "T-2", "agent:other", "P2", "open", modkit.FormatTime(goalNow))
	select {
	case <-entered:
		t.Fatal("unexpected full scan before stop")
	default:
	}
	checkSchemaRows(t, h.db.reader, `SELECT current_task_key FROM task_agent_goals WHERE agent='other' AND current_task_key!=''`)
	h.seed(`INSERT INTO module_events(type,agent,ts,data) VALUES ('agent.changed','worker','2026-09-03T11:59:32Z','{"reason":"stop"}')`)
	drain(t, r.iterationEvents)
	awaitRecovery(t, entered)
	checkSchemaRows(t, h.db.reader, `SELECT seq FROM task_event_cursor WHERE name='iteration'`, "3")
	release <- struct{}{}
	waitLetter("agent:other", "T-2")
}
