package tasksmodule

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"
	"time"

	basestore "github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/taskstest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

var goalNow = time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)

func TestSetSelectsOnlyActiveAssignedGoal(t *testing.T) {
	s, base := goalStore(t, goalNow)
	seedTask(t, s, "T-1", "agent:worker", "P2", "open", "2026-09-01T00:00:00Z")
	seedTask(t, s, "T-2", "agent:other", "P2", "open", "2026-09-01T00:00:00Z")
	seedTask(t, s, "T-3", "agent:worker", "P2", "done", "2026-09-01T00:00:00Z")

	task, err := s.Set(context.Background(), testGoalView(t, base, "worker"), "T-1", goalNow)
	if err != nil || task.Key != "T-1" {
		t.Fatalf("Set active assigned goal: task=%#v err=%v", task, err)
	}
	assertStoredGoal(t, s, "T-1")

	for _, key := range []string{"T-2", "T-3", "T-404"} {
		if _, err := s.Set(context.Background(), testGoalView(t, base, "worker"), key, goalNow); err == nil {
			t.Errorf("Set(%s) succeeded, want error", key)
		}
		assertStoredGoal(t, s, "T-1")
	}
}

// TestCandidateReportsALetterTaskTheAgentMayWork: Candidate answers whether a
// task could be the Goal now, and never changes the sticky Goal.
func TestCandidateReportsALetterTaskTheAgentMayWork(t *testing.T) {
	s, base := goalStore(t, goalNow)
	seedTask(t, s, "T-1", "agent:worker", "P2", "open", "2026-09-01T00:00:00Z")
	seedTask(t, s, "T-2", "agent:other", "P2", "open", "2026-09-01T00:00:00Z")
	seedTask(t, s, "T-3", "agent:worker", "P2", "done", "2026-09-01T00:00:00Z")

	task, ok, err := s.Candidate(context.Background(), testGoalView(t, base, "worker"), "T-1", goalNow)
	if err != nil || !ok || task.Key != "T-1" {
		t.Fatalf("Candidate(T-1) = %#v, %v, %v; want the task", task, ok, err)
	}
	for _, key := range []string{"T-2", "T-3", "T-404"} {
		if _, ok, err := s.Candidate(context.Background(), testGoalView(t, base, "worker"), key, goalNow); err != nil || ok {
			t.Errorf("Candidate(%s) = %v, %v; want not a goal", key, ok, err)
		}
	}
	assertStoredGoal(t, s, "")
}

func TestSetDoesNotReplaceExistingGoal(t *testing.T) {
	s, base := goalStore(t, goalNow)
	seedTask(t, s, "T-1", "agent:worker", "P2", "open", "2026-09-01T00:00:00Z")
	seedTask(t, s, "T-2", "agent:worker", "P2", "open", "2026-09-01T00:00:00Z")
	assertSet := func(key string) error {
		_, err := s.Set(context.Background(), testGoalView(t, base, "worker"), key, goalNow)
		return err
	}
	if err := assertSet("T-1"); err != nil {
		t.Fatal(err)
	}
	if err := assertSet("T-1"); err != nil {
		t.Fatalf("idempotent set: %v", err)
	}
	if err := assertSet("T-2"); err == nil {
		t.Fatal("replacement set succeeded")
	}
	assertStoredGoal(t, s, "T-1")
}

// TestCheckRefusesWhatSetRefuses: Check answers every refusal of Set, in the
// same order and with the same error, and writes nothing; a selection Set
// would make passes Check and is stored only by Set.
func TestCheckRefusesWhatSetRefuses(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, key string
		setup     string // SQL run before the selection
		code, msg string
	}{
		{name: "disabled", key: "T-1", setup: `UPDATE agents SET goal_enabled=0 WHERE name='worker'`,
			code: "goal_failed", msg: "goal is disabled"},
		// Disabled is answered before an unknown task.
		{name: "disabled before not found", key: "T-404", setup: `UPDATE agents SET goal_enabled=0 WHERE name='worker'`,
			code: "goal_failed", msg: "goal is disabled"},
		{name: "not found", key: " T-404 ", code: "not_found", msg: `task "T-404" not found`},
		{name: "assigned to another agent", key: "T-2", code: "not_found", msg: `task "T-2" not found`},
		{name: "not active", key: "T-3", code: "goal_failed", msg: "task T-3 is not an active goal"},
		{name: "another goal set", key: "T-4", setup: `UPDATE agents SET current_goal_task_key='T-1' WHERE name='worker'`,
			code: "goal_failed", msg: "goal is already set to T-1"},
		// An inactive task is answered before another Goal.
		{name: "not active before another goal", key: "T-3", setup: `UPDATE agents SET current_goal_task_key='T-1' WHERE name='worker'`,
			code: "goal_failed", msg: "task T-3 is not an active goal"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, base := goalStore(t, goalNow)
			seedTask(t, s, "T-1", "agent:worker", "P2", "open", "2026-09-01T00:00:00Z")
			seedTask(t, s, "T-2", "agent:other", "P2", "open", "2026-09-01T00:00:00Z")
			seedTask(t, s, "T-3", "agent:worker", "P2", "done", "2026-09-01T00:00:00Z")
			seedTask(t, s, "T-4", "agent:worker", "P2", "open", "2026-09-01T00:00:00Z")
			if tc.setup != "" {
				execGoalCoreSQL(t, base, tc.setup)
			}
			before := storedGoal(t, s)
			_, checkErr := s.Check(context.Background(), testGoalView(t, base, "worker"), tc.key, goalNow)
			assertGoalError(t, "Check", checkErr, tc.code, tc.msg)
			assertStoredGoal(t, s, before)
			_, setErr := s.Set(context.Background(), testGoalView(t, base, "worker"), tc.key, goalNow)
			assertGoalError(t, "Set", setErr, tc.code, tc.msg)
			assertStoredGoal(t, s, before)
		})
	}
}

// TestCheckDoesNotTakeTheWriteConnection: Check reads through the store's
// read-only pool, so it answers while a transaction holds the one write
// connection.
func TestCheckDoesNotTakeTheWriteConnection(t *testing.T) {
	t.Parallel()
	s, base := goalStore(t, goalNow)
	seedTask(t, s, "T-1", "agent:worker", "P2", "open", "2026-09-01T00:00:00Z")
	view := testGoalView(t, base, "worker")
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	type answer struct {
		task tasks.Task
		err  error
	}
	done := make(chan answer, 1)
	go func() {
		task, err := s.Check(context.Background(), view, "T-1", goalNow)
		done <- answer{task, err}
	}()
	select {
	case a := <-done:
		if a.err != nil || a.task.Key != "T-1" {
			t.Fatalf("Check = %#v, %v; want T-1", a.task, a.err)
		}
	case <-time.After(5 * time.Second):
		_ = tx.Rollback()
		<-done
		t.Fatal("Check waited for the write connection")
	}
}

// TestCheckWritesNothing: a selection Set would make passes Check, which
// returns the task and leaves the stored Goal as it was; Set then stores it.
func TestCheckWritesNothing(t *testing.T) {
	t.Parallel()
	s, base := goalStore(t, goalNow)
	seedTask(t, s, "T-1", "agent:worker", "P2", "open", "2026-09-01T00:00:00Z")
	task, err := s.Check(context.Background(), testGoalView(t, base, "worker"), " T-1 ", goalNow)
	if err != nil || task.Key != "T-1" {
		t.Fatalf("Check = %#v, %v; want T-1", task, err)
	}
	assertStoredGoal(t, s, "")
	if task, err := s.Set(context.Background(), testGoalView(t, base, "worker"), "T-1", goalNow); err != nil || task.Key != "T-1" {
		t.Fatalf("Set = %#v, %v; want T-1", task, err)
	}
	assertStoredGoal(t, s, "T-1")
	// The same Goal again passes both.
	if _, err := s.Check(context.Background(), testGoalView(t, base, "worker"), "T-1", goalNow); err != nil {
		t.Fatalf("Check of the same Goal: %v", err)
	}
	assertStoredGoal(t, s, "T-1")
}

func assertGoalError(t *testing.T, op string, err error, code, msg string) {
	t.Helper()
	var te *tasks.Error
	if !errors.As(err, &te) || te.Code != code || te.Msg != msg {
		t.Fatalf("%s error = %v; want %s %q", op, err, code, msg)
	}
}

func storedGoal(t *testing.T, s *GoalStore) string {
	t.Helper()
	var key string
	err := s.db.QueryRow(`SELECT current_task_key FROM task_agent_goals WHERE agent = 'worker'`).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestReconcileAgentPreemptsStickyGoalForHigherPriority(t *testing.T) {
	s, base := goalStore(t, goalNow)
	seedTask(t, s, "T-2", "agent:worker", "P2", "in_progress", "2026-09-02T00:00:00Z")

	goal, err := s.ReconcileAgent(context.Background(), testGoalView(t, base, "worker"), goalNow)
	if err != nil || goal.TaskKey != "T-2" || goal.Reason != "selected" || goal.Waiting {
		t.Fatalf("goal=%#v err=%v", goal, err)
	}

	seedTask(t, s, "T-1", "agent:worker", "P1", "open", "2026-09-01T00:00:00Z")
	goal, err = s.ReconcileAgent(context.Background(), testGoalView(t, base, "worker"), goalNow)
	if err != nil || goal.TaskKey != "T-1" {
		t.Fatalf("preempted goal=%#v err=%v", goal, err)
	}
	assertStoredGoal(t, s, "T-1")
}

func TestReconcileAgentKeepsStickyGoalForEqualOrLowerPriority(t *testing.T) {
	s, base := goalStore(t, goalNow)
	seedTask(t, s, "T-1", "agent:worker", "P1", "open", "2026-09-02T00:00:00Z")
	if goal, err := s.ReconcileAgent(context.Background(), testGoalView(t, base, "worker"), goalNow); err != nil || goal.TaskKey != "T-1" {
		t.Fatalf("initial goal=%#v err=%v", goal, err)
	}

	seedTask(t, s, "T-2", "agent:worker", "P1", "in_progress", "2026-09-01T00:00:00Z")
	goal, err := s.ReconcileAgent(context.Background(), testGoalView(t, base, "worker"), goalNow)
	if err != nil || goal.TaskKey != "T-1" {
		t.Fatalf("sticky goal=%#v err=%v", goal, err)
	}

	seedTask(t, s, "T-3", "agent:worker", "P2", "in_progress", "2026-08-01T00:00:00Z")
	goal, err = s.ReconcileAgent(context.Background(), testGoalView(t, base, "worker"), goalNow)
	if err != nil || goal.TaskKey != "T-1" {
		t.Fatalf("sticky goal with lower priority candidate=%#v err=%v", goal, err)
	}
	assertStoredGoal(t, s, "T-1")
}

func TestReconcileAgentSkipsDependencyBlockedCandidate(t *testing.T) {
	s, base := goalStore(t, goalNow)
	seedTask(t, s, "T-blocker", "agent:other", "P0", "in_progress", "2026-09-01T00:00:00Z")
	seedTask(t, s, "T-blocked", "agent:worker", "P0", "in_progress", "2026-09-01T00:00:00Z")
	seedTask(t, s, "T-ready", "agent:worker", "P1", "in_progress", "2026-09-02T00:00:00Z")
	seedBlockingRelation(t, s, "T-blocker", "T-blocked")

	goal, err := s.ReconcileAgent(context.Background(), testGoalView(t, base, "worker"), goalNow)
	if err != nil || goal.TaskKey != "T-ready" {
		t.Fatalf("goal=%#v err=%v, want unblocked task", goal, err)
	}
}

func TestReconcileAgentReleasesBlockedStickyGoal(t *testing.T) {
	s, base := goalStore(t, goalNow)
	seedTask(t, s, "T-1", "agent:worker", "P0", "in_progress", "2026-09-01T00:00:00Z")
	seedTask(t, s, "T-2", "agent:worker", "P1", "in_progress", "2026-09-02T00:00:00Z")
	if goal, err := s.ReconcileAgent(context.Background(), testGoalView(t, base, "worker"), goalNow); err != nil || goal.TaskKey != "T-1" {
		t.Fatalf("initial goal=%#v err=%v", goal, err)
	}

	execGoalSQL(t, s, `UPDATE tasks SET manual_block_reason='waiting' WHERE task_key='T-1'`)
	goal, err := s.ReconcileAgent(context.Background(), testGoalView(t, base, "worker"), goalNow)
	if err != nil || goal.TaskKey != "T-2" {
		t.Fatalf("replacement goal=%#v err=%v, want unblocked task", goal, err)
	}
}

func TestReconcileAgentBlockedHigherPriorityDoesNotPreempt(t *testing.T) {
	s, base := goalStore(t, goalNow)
	seedTask(t, s, "T-current", "agent:worker", "P2", "in_progress", "2026-09-02T00:00:00Z")
	if goal, err := s.ReconcileAgent(context.Background(), testGoalView(t, base, "worker"), goalNow); err != nil || goal.TaskKey != "T-current" {
		t.Fatalf("initial goal=%#v err=%v", goal, err)
	}

	seedTask(t, s, "T-blocker", "agent:other", "P0", "in_progress", "2026-09-01T00:00:00Z")
	seedTask(t, s, "T-blocked", "agent:worker", "P0", "in_progress", "2026-09-01T00:00:00Z")
	seedBlockingRelation(t, s, "T-blocker", "T-blocked")
	goal, err := s.ReconcileAgent(context.Background(), testGoalView(t, base, "worker"), goalNow)
	if err != nil || goal.TaskKey != "T-current" {
		t.Fatalf("goal=%#v err=%v, want sticky unblocked task", goal, err)
	}
}

func TestReconcileAgentOrdersCandidates(t *testing.T) {
	tests := []struct {
		name  string
		tasks []goalTask
		want  string
	}{
		{
			name: "priority",
			tasks: []goalTask{
				{key: "T-p1", priority: "P1", status: "in_progress", createdAt: "2026-09-01T00:00:00Z"},
				{key: "T-p0", priority: "P0", status: "open", createdAt: "2026-09-02T00:00:00Z"},
			},
			want: "T-p0",
		},
		{
			name: "status",
			tasks: []goalTask{
				{key: "T-open", priority: "P1", status: "open", createdAt: "2026-09-01T00:00:00Z"},
				{key: "T-progress", priority: "P1", status: "in_progress", createdAt: "2026-09-02T00:00:00Z"},
			},
			want: "T-progress",
		},
		{
			name: "created_at",
			tasks: []goalTask{
				{key: "T-new", priority: "P1", status: "open", createdAt: "2026-09-02T00:00:00Z"},
				{key: "T-old", priority: "P1", status: "open", createdAt: "2026-09-01T00:00:00Z"},
			},
			want: "T-old",
		},
		{
			name: "task_key",
			tasks: []goalTask{
				{key: "T-2", priority: "P1", status: "open", createdAt: "2026-09-01T00:00:00Z"},
				{key: "T-1", priority: "P1", status: "open", createdAt: "2026-09-01T00:00:00Z"},
			},
			want: "T-1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, base := goalStore(t, goalNow)
			for _, task := range tt.tasks {
				seedTask(t, s, task.key, "agent:worker", task.priority, task.status, task.createdAt)
			}
			goal, err := s.ReconcileAgent(context.Background(), testGoalView(t, base, "worker"), goalNow)
			if err != nil || goal.TaskKey != tt.want || goal.Reason != "selected" || goal.Revision != 1 {
				t.Fatalf("goal=%#v err=%v, want key %q revision 1", goal, err, tt.want)
			}
		})
	}
}

func TestReconcileAgentIgnoresPullRequest(t *testing.T) {
	t.Run("candidate", func(t *testing.T) {
		s, base := openGoalStore(t)
		seedAgent(t, base, "worker", goalNow.Add(-time.Hour))
		svc := tasks.NewService(s.db, "customer", func() time.Time { return goalNow })
		svc.SetReader(s.read)
		svc.SetAgentSource(storetest.AgentSource(base.Reader()))
		actor := tasks.CustomerActor("customer")
		if _, err := svc.CreateQueue(context.Background(), actor, tasks.CreateQueueInput{Prefix: "GOAL", Name: "Tasks"}); err != nil {
			t.Fatal(err)
		}
		task, err := svc.CreateTask(context.Background(), actor, tasks.CreateTaskInput{Queue: "GOAL", Title: "candidate", Assignee: "worker"})
		if err != nil {
			t.Fatal(err)
		}
		status := tasks.StatusInProgress
		pullRequest := "https://example.test/pull/1"
		if _, err := svc.UpdateTask(context.Background(), actor, task.Key, tasks.UpdateTaskInput{Status: &status, PullRequest: &pullRequest, Revision: task.Revision}); err != nil {
			t.Fatal(err)
		}

		goal, err := s.ReconcileAgent(context.Background(), testGoalView(t, base, "worker"), goalNow)
		if err != nil || goal.TaskKey != task.Key {
			t.Fatalf("goal=%#v err=%v, want task with pull request", goal, err)
		}
	})

	t.Run("sticky", func(t *testing.T) {
		s, base := goalStore(t, goalNow)
		seedTask(t, s, "T-1", "agent:worker", "P1", "in_progress", "2026-09-01T00:00:00Z")
		if goal, err := s.ReconcileAgent(context.Background(), testGoalView(t, base, "worker"), goalNow); err != nil || goal.TaskKey != "T-1" {
			t.Fatalf("initial goal=%#v err=%v", goal, err)
		}

		updateTask(t, s, "T-1", "pull_request", "https://example.test/pull/1")
		goal, err := s.ReconcileAgent(context.Background(), testGoalView(t, base, "worker"), goalNow)
		if err != nil || goal.TaskKey != "T-1" {
			t.Fatalf("goal=%#v err=%v, want sticky task with pull request", goal, err)
		}
	})

	t.Run("higher_priority_candidate", func(t *testing.T) {
		s, base := goalStore(t, goalNow)
		seedTask(t, s, "T-2", "agent:worker", "P2", "in_progress", "2026-09-02T00:00:00Z")
		if goal, err := s.ReconcileAgent(context.Background(), testGoalView(t, base, "worker"), goalNow); err != nil || goal.TaskKey != "T-2" {
			t.Fatalf("initial goal=%#v err=%v", goal, err)
		}

		seedTask(t, s, "T-1", "agent:worker", "P1", "in_progress", "2026-09-01T00:00:00Z")
		updateTask(t, s, "T-1", "pull_request", "https://example.test/pull/1")
		goal, err := s.ReconcileAgent(context.Background(), testGoalView(t, base, "worker"), goalNow)
		if err != nil || goal.TaskKey != "T-1" {
			t.Fatalf("goal=%#v err=%v, want higher-priority task with pull request", goal, err)
		}
	})
}

func TestReconcileAgentReleasesInvalidStickyGoal(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*testing.T, *GoalStore, *basestore.Store)
		want   string
	}{
		{name: "done", mutate: func(t *testing.T, s *GoalStore, _ *basestore.Store) { updateTask(t, s, "T-1", "status", "done") }, want: "T-2"},
		{name: "cancelled", mutate: func(t *testing.T, s *GoalStore, _ *basestore.Store) { updateTask(t, s, "T-1", "status", "cancelled") }, want: "T-2"},
		{name: "deleted", mutate: func(t *testing.T, s *GoalStore, _ *basestore.Store) {
			execGoalSQL(t, s, `DELETE FROM tasks WHERE task_key='T-1'`)
		}, want: "T-2"},
		{name: "reassigned", mutate: func(t *testing.T, s *GoalStore, _ *basestore.Store) {
			updateTask(t, s, "T-1", "assignee", "agent:other")
		}, want: "T-2"},
		{name: "goal_disabled", mutate: func(t *testing.T, _ *GoalStore, base *basestore.Store) {
			execGoalCoreSQL(t, base, `UPDATE agents SET goal_enabled=0 WHERE name='worker'`)
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, base := goalStore(t, goalNow)
			seedTask(t, s, "T-1", "agent:worker", "P0", "in_progress", "2026-09-01T00:00:00Z")
			seedTask(t, s, "T-2", "agent:worker", "P1", "in_progress", "2026-09-02T00:00:00Z")
			if goal, err := s.ReconcileAgent(context.Background(), testGoalView(t, base, "worker"), goalNow); err != nil || goal.TaskKey != "T-1" {
				t.Fatalf("initial goal=%#v err=%v", goal, err)
			}

			tt.mutate(t, s, base)
			goal, err := s.ReconcileAgent(context.Background(), testGoalView(t, base, "worker"), goalNow)
			if err != nil || goal.TaskKey != tt.want {
				t.Fatalf("goal=%#v err=%v, want key %q", goal, err, tt.want)
			}
			assertStoredGoal(t, s, tt.want)
		})
	}
}

func TestReconcileAgentPreservesStickyGoalWhileAgentCannotRun(t *testing.T) {
	tests := []struct {
		name     string
		disable  string
		reenable string
	}{
		{name: "agent_disabled", disable: `UPDATE agents SET enabled=0 WHERE name='worker'`, reenable: `UPDATE agents SET enabled=1 WHERE name='worker'`},
		{name: "bare_image", disable: `UPDATE agents SET image_ref='bare:latest' WHERE name='worker'`, reenable: `UPDATE agents SET image_ref='basic:latest' WHERE name='worker'`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, base := goalStore(t, goalNow)
			seedTask(t, s, "T-1", "agent:worker", "P0", "in_progress", "2026-09-01T00:00:00Z")
			seedTask(t, s, "T-2", "agent:worker", "P1", "in_progress", "2026-09-02T00:00:00Z")
			if goal, err := s.ReconcileAgent(context.Background(), testGoalView(t, base, "worker"), goalNow); err != nil || goal.TaskKey != "T-1" {
				t.Fatalf("initial goal=%#v err=%v", goal, err)
			}

			execGoalCoreSQL(t, base, tt.disable)
			goal, err := s.ReconcileAgent(context.Background(), testGoalView(t, base, "worker"), goalNow)
			if err != nil || goal.TaskKey != "" {
				t.Fatalf("disabled goal=%#v err=%v", goal, err)
			}
			assertStoredGoal(t, s, "T-1")

			updateTask(t, s, "T-1", "status", "done")
			execGoalCoreSQL(t, base, tt.reenable)
			goal, err = s.ReconcileAgent(context.Background(), testGoalView(t, base, "worker"), goalNow)
			if err != nil || goal.TaskKey != "T-2" {
				t.Fatalf("re-enabled goal=%#v err=%v", goal, err)
			}
			assertStoredGoal(t, s, "T-2")
		})
	}
}

func TestReconcileAgentAppliesCustomerWaitBoundary(t *testing.T) {
	tests := []struct {
		name     string
		waitAge  time.Duration
		seedWait bool
		answered bool
		wantKey  string
		wantWait bool
	}{
		{name: "299_seconds", waitAge: 299 * time.Second, seedWait: true, wantKey: "T-1", wantWait: true},
		{name: "300_seconds", waitAge: 300 * time.Second, seedWait: true},
		{name: "wait_customer_without_unresolved_wait"},
		{name: "answered_wait_returns_to_in_progress", waitAge: time.Hour, seedWait: true, answered: true, wantKey: "T-1"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, base := goalStore(t, goalNow)
			seedTask(t, s, "T-1", "agent:worker", "P1", "in_progress", "2026-09-01T00:00:00Z")
			if goal, err := s.ReconcileAgent(context.Background(), testGoalView(t, base, "worker"), goalNow); err != nil || goal.TaskKey != "T-1" {
				t.Fatalf("initial goal=%#v err=%v", goal, err)
			}

			updateTask(t, s, "T-1", "status", "wait_customer")
			if tt.seedWait {
				seedCustomerWait(t, s, "T-1", goalNow.Add(-tt.waitAge), tt.answered)
			}
			if tt.answered {
				updateTask(t, s, "T-1", "status", "in_progress")
			}

			goal, err := s.ReconcileAgent(context.Background(), testGoalView(t, base, "worker"), goalNow)
			if err != nil || goal.TaskKey != tt.wantKey || goal.Waiting != tt.wantWait {
				t.Fatalf("goal=%#v err=%v, want key %q waiting %t", goal, err, tt.wantKey, tt.wantWait)
			}
			assertStoredGoal(t, s, tt.wantKey)
		})
	}
}

func TestReconcileAgentReleasesTaskWaitingOnWorkflowCustomerStatus(t *testing.T) {
	tests := []struct {
		name      string
		workflow  bool
		requester string
		wantKey   string
	}{
		{name: "workflow_status_wait_releases", workflow: true, requester: "system:workflow"},
		{name: "workflow_holder_question_keeps_grace", workflow: true, requester: "agent:worker", wantKey: "T-1"},
		{name: "flexible_question_keeps_grace", requester: "agent:worker", wantKey: "T-1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, base := goalStore(t, goalNow)
			seedTask(t, s, "T-1", "agent:worker", "P1", "in_progress", "2026-09-01T00:00:00Z")
			if tt.workflow {
				execGoalSQL(t, s, `INSERT INTO task_workflow_images(digest,name,version,manifest,built_at) VALUES ('d1','flow','1.0.0','{}','now')`)
				execGoalSQL(t, s, `UPDATE tasks SET workflow_digest='d1', workflow_status='build' WHERE task_key='T-1'`)
			}
			if goal, err := s.ReconcileAgent(context.Background(), testGoalView(t, base, "worker"), goalNow); err != nil || goal.TaskKey != "T-1" {
				t.Fatalf("initial goal=%#v err=%v", goal, err)
			}
			updateTask(t, s, "T-1", "status", "wait_customer")
			seedCustomerWaitBy(t, s, "T-1", tt.requester, goalNow.Add(-time.Second), false)

			goal, err := s.ReconcileAgent(context.Background(), testGoalView(t, base, "worker"), goalNow)
			if err != nil || goal.TaskKey != tt.wantKey || goal.Waiting != (tt.wantKey != "") {
				t.Fatalf("goal=%#v err=%v, want key %q", goal, err, tt.wantKey)
			}
			assertStoredGoal(t, s, tt.wantKey)
		})
	}
}

func TestRepeatedCustomerQuestionKeepsOldestWaitGraceBoundary(t *testing.T) {
	goals, base := openGoalStore(t)
	askedAt := goalNow.Add(-300 * time.Second)
	now := askedAt
	seedAgent(t, base, "worker", askedAt.Add(-time.Hour))
	svc := tasks.NewService(goals.db, "customer", func() time.Time { return now })
	svc.SetReader(goals.read)
	svc.SetAgentSource(storetest.AgentSource(base.Reader()))
	actor := tasks.CustomerActor("customer")
	if _, err := svc.CreateQueue(context.Background(), actor, tasks.CreateQueueInput{Prefix: "GOAL", Name: "Tasks"}); err != nil {
		t.Fatal(err)
	}
	task, err := svc.CreateTask(context.Background(), actor, tasks.CreateTaskInput{Queue: "GOAL", Title: "decision", Assignee: "worker"})
	if err != nil {
		t.Fatal(err)
	}
	status := tasks.StatusInProgress
	task, err = svc.UpdateTask(context.Background(), actor, task.Key, tasks.UpdateTaskInput{Status: &status, Revision: task.Revision})
	if err != nil {
		t.Fatal(err)
	}
	if goal, err := goals.ReconcileAgent(context.Background(), testGoalView(t, base, "worker"), now); err != nil || goal.TaskKey != task.Key {
		t.Fatalf("initial goal = %#v, %v", goal, err)
	}
	first, err := svc.AddComment(context.Background(), tasks.AgentActor("worker"), task.Key, tasks.AddCommentInput{Body: "@user:customer first question"})
	if err != nil || len(first.CreatedWaits) != 1 {
		t.Fatalf("first question = %#v, %v", first, err)
	}

	now = askedAt.Add(299 * time.Second)
	second, err := svc.AddComment(context.Background(), tasks.AgentActor("worker"), task.Key, tasks.AddCommentInput{Body: "@user:customer follow-up"})
	if err != nil || len(second.CreatedWaits) != 1 {
		t.Fatalf("second question = %#v, %v", second, err)
	}
	wait := second.CreatedWaits[0]
	if wait.ID != first.CreatedWaits[0].ID || wait.RequestedAt != basestore.FormatTime(askedAt) || wait.RequestingCommentID == first.CreatedWaits[0].RequestingCommentID {
		t.Fatalf("updated wait = %#v, first = %#v", wait, first.CreatedWaits[0])
	}

	goal, err := goals.ReconcileAgent(context.Background(), testGoalView(t, base, "worker"), askedAt.Add(300*time.Second))
	if err != nil || goal.TaskKey != "" || goal.Waiting {
		t.Fatalf("goal at original grace boundary = %#v, %v", goal, err)
	}
}

func TestCurrentReturnsAuthoritativeSelectedTask(t *testing.T) {
	s, base := goalStore(t, goalNow)
	seedTask(t, s, "T-1", "agent:worker", "P0", "in_progress", "2026-09-01T00:00:00Z")
	seedTask(t, s, "T-2", "agent:worker", "P1", "open", "2026-09-02T00:00:00Z")

	task, ok, err := s.Current(context.Background(), testGoalView(t, base, "worker"), goalNow)
	if err != nil || !ok {
		t.Fatalf("Current initial: task=%#v ok=%t err=%v", task, ok, err)
	}
	if task.Key != "T-1" || task.Title != "title T-1" || task.Description != "description T-1" || task.Priority != "P0" || task.Status != "in_progress" || task.Revision != 1 {
		t.Fatalf("Current initial task=%#v", task)
	}

	updateTask(t, s, "T-1", "status", "done")
	task, ok, err = s.Current(context.Background(), testGoalView(t, base, "worker"), goalNow)
	if err != nil || !ok || task.Key != "T-2" {
		t.Fatalf("Current after release: task=%#v ok=%t err=%v", task, ok, err)
	}
	assertStoredGoal(t, s, "T-2")

	execGoalCoreSQL(t, base, `UPDATE agents SET enabled=0 WHERE name='worker'`)
	task, ok, err = s.Current(context.Background(), testGoalView(t, base, "worker"), goalNow)
	if err != nil || ok || task.Key != "" {
		t.Fatalf("Current disabled: task=%#v ok=%t err=%v", task, ok, err)
	}
	assertStoredGoal(t, s, "T-2")

	execGoalCoreSQL(t, base, `UPDATE agents SET enabled=1 WHERE name='worker'`)
	task, ok, err = s.Current(context.Background(), testGoalView(t, base, "worker"), goalNow)
	if err != nil || !ok || task.Key != "T-2" {
		t.Fatalf("Current re-enabled: task=%#v ok=%t err=%v", task, ok, err)
	}
}

func TestSetSelectsWorkflowTaskByStoredCategory(t *testing.T) {
	s, base := goalStore(t, goalNow)
	seedTask(t, s, "T-1", "agent:worker", "P2", "in_progress", "2026-09-01T00:00:00Z")
	execGoalSQL(t, s, `INSERT INTO task_workflow_images(digest,name,version,manifest,built_at) VALUES ('d1','flow','1.0.0','{}','now')`)
	execGoalSQL(t, s, `UPDATE tasks SET workflow_digest='d1', workflow_status='build' WHERE task_key='T-1'`)

	task, err := s.Set(context.Background(), testGoalView(t, base, "worker"), "T-1", goalNow)
	if err != nil || task.Key != "T-1" {
		t.Fatalf("Set workflow task: task=%#v err=%v", task, err)
	}
	if task.Status != "in_progress" || task.Category != "in_progress" || task.WorkflowStatus != "build" || task.WorkflowName != "flow" || task.WorkflowVersion != "1.0.0" {
		t.Fatalf("workflow task fields = %#v", task)
	}
}

type goalTask struct {
	key, priority, status, createdAt string
}

func goalStore(t *testing.T, now time.Time) (*GoalStore, *basestore.Store) {
	t.Helper()
	s, base := openGoalStore(t)
	seedAgent(t, base, "worker", now.Add(-time.Hour))
	return s, base
}

func seedAgent(t *testing.T, base *basestore.Store, name string, createdAt time.Time) {
	t.Helper()
	if _, err := base.DB.Exec(`INSERT INTO agents(name,image_ref,created_at,enabled,goal_enabled,goal_wait_customer_timeout_s) VALUES (?,?,?,?,?,?)`,
		name, "basic:latest", basestore.FormatTime(createdAt), true, true, 300); err != nil {
		t.Fatalf("insert agent %s: %v", name, err)
	}
}

func seedTask(t *testing.T, s *GoalStore, key, assignee, priority, status, createdAt string) {
	t.Helper()
	if _, err := s.db.Exec(`INSERT OR IGNORE INTO task_queues(prefix,name,created_at,updated_at) VALUES ('T','Tasks',?,?)`, createdAt, createdAt); err != nil {
		t.Fatalf("insert queue: %v", err)
	}
	if _, err := s.db.Exec(`INSERT INTO tasks(task_key,queue_prefix,priority,title,description,status,author,customer,assignee,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		key, "T", priority, "title "+key, "description "+key, status, "user:customer", "user:customer", assignee, createdAt, createdAt); err != nil {
		t.Fatalf("insert task %s: %v", key, err)
	}
}

func seedCustomerWait(t *testing.T, s *GoalStore, key string, requestedAt time.Time, answered bool) {
	t.Helper()
	seedCustomerWaitBy(t, s, key, "agent:worker", requestedAt, answered)
}

// seedCustomerWaitBy seeds a question to the customer asked by requester.
func seedCustomerWaitBy(t *testing.T, s *GoalStore, key, requester string, requestedAt time.Time, answered bool) {
	t.Helper()
	var taskID int64
	if err := s.db.QueryRow(`SELECT id FROM tasks WHERE task_key=?`, key).Scan(&taskID); err != nil {
		t.Fatal(err)
	}
	result, err := s.db.Exec(`INSERT INTO task_comments(task_id,author,body,created_at,updated_at) VALUES (?,?,?,?,?)`,
		taskID, requester, "question", basestore.FormatTime(requestedAt), basestore.FormatTime(requestedAt))
	if err != nil {
		t.Fatal(err)
	}
	commentID, err := result.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	resolvedAt := ""
	var resolvingCommentID any
	if answered {
		resolvedAt = basestore.FormatTime(goalNow)
		resolvingCommentID = commentID
	}
	if _, err := s.db.Exec(`INSERT INTO task_waiting_for(task_id,expected_principal,requesting_principal,requesting_comment_id,requested_at,resolving_comment_id,resolved_at) VALUES (?,?,?,?,?,?,?)`,
		taskID, "user:customer", requester, commentID, basestore.FormatTime(requestedAt), resolvingCommentID, resolvedAt); err != nil {
		t.Fatal(err)
	}
}

func seedBlockingRelation(t *testing.T, s *GoalStore, source, target string) {
	t.Helper()
	if _, err := s.db.Exec(`INSERT INTO task_relations(source_id,target_id,type,created_by,created_at)
		SELECT source.id,target.id,'blocks','user:customer',? FROM tasks source,tasks target
		WHERE source.task_key=? AND target.task_key=?`, basestore.FormatTime(goalNow), source, target); err != nil {
		t.Fatal(err)
	}
}

func updateTask(t *testing.T, s *GoalStore, key, field, value string) {
	t.Helper()
	queries := map[string]string{
		"status":       `UPDATE tasks SET status=? WHERE task_key=?`,
		"pull_request": `UPDATE tasks SET pull_request=? WHERE task_key=?`,
		"assignee":     `UPDATE tasks SET assignee=? WHERE task_key=?`,
	}
	query, ok := queries[field]
	if !ok {
		t.Fatalf("unsupported task field %q", field)
	}
	if _, err := s.db.Exec(query, value, key); err != nil {
		t.Fatal(err)
	}
}

func assertStoredGoal(t *testing.T, s *GoalStore, want string) {
	t.Helper()
	if got := storedGoal(t, s); got != want {
		t.Fatalf("stored goal = %q, want %q", got, want)
	}
}

func execGoalSQL(t *testing.T, s *GoalStore, query string) {
	t.Helper()
	if _, err := s.db.Exec(query); err != nil {
		t.Fatal(err)
	}
}

func openGoalStore(t *testing.T) (*GoalStore, *basestore.Store) {
	t.Helper()
	private := taskstest.Open(t)
	return NewGoalStore(private.DB, private.Reader()), storetest.Open(t)
}

func execGoalCoreSQL(t *testing.T, base *basestore.Store, query string) {
	t.Helper()
	if _, err := base.DB.Exec(query); err != nil {
		t.Fatal(err)
	}
}

// TestPreviewReportsTheReconciledGoalWithoutWritingIt: a stored Goal that is
// done is replaced in the answer by the next task, and the stored key stays;
// Current afterwards selects the same task and stores it.
func TestPreviewReportsTheReconciledGoalWithoutWritingIt(t *testing.T) {
	t.Parallel()
	s, base := goalStore(t, goalNow)
	seedTask(t, s, "T-1", "agent:worker", "P0", "in_progress", "2026-09-01T00:00:00Z")
	seedTask(t, s, "T-2", "agent:worker", "P1", "open", "2026-09-02T00:00:00Z")
	if _, ok, err := s.Current(context.Background(), testGoalView(t, base, "worker"), goalNow); err != nil || !ok {
		t.Fatalf("Current initial: ok=%t err=%v", ok, err)
	}
	assertStoredGoal(t, s, "T-1")
	updateTask(t, s, "T-1", "status", "done")

	task, ok, err := s.Preview(context.Background(), testGoalView(t, base, "worker"), goalNow)
	if err != nil || !ok || task.Key != "T-2" || task.Title != "title T-2" {
		t.Fatalf("Preview = %#v, %t, %v; want T-2", task, ok, err)
	}
	assertStoredGoal(t, s, "T-1")

	current, ok, err := s.Current(context.Background(), testGoalView(t, base, "worker"), goalNow)
	if err != nil || !ok || !reflect.DeepEqual(current, task) {
		t.Fatalf("Current after Preview = %#v, %t, %v; want %#v", current, ok, err, task)
	}
	assertStoredGoal(t, s, "T-2")
}

// TestPreviewEqualsCurrentForAValidGoal: with nothing to reconcile, Preview
// and Current answer the same task.
func TestPreviewEqualsCurrentForAValidGoal(t *testing.T) {
	t.Parallel()
	s, base := goalStore(t, goalNow)
	seedTask(t, s, "T-1", "agent:worker", "P1", "in_progress", "2026-09-01T00:00:00Z")
	current, ok, err := s.Current(context.Background(), testGoalView(t, base, "worker"), goalNow)
	if err != nil || !ok {
		t.Fatalf("Current: ok=%t err=%v", ok, err)
	}
	preview, ok, err := s.Preview(context.Background(), testGoalView(t, base, "worker"), goalNow)
	if err != nil || !ok || !reflect.DeepEqual(preview, current) {
		t.Fatalf("Preview = %#v, %t, %v; want %#v", preview, ok, err, current)
	}
	assertStoredGoal(t, s, "T-1")
}

// testGoalView builds the same narrow snapshot the core supplies. Tests may
// read agents; the production GoalStore must never do so.
func testGoalView(t *testing.T, base *basestore.Store, name string) modproto.AgentView {
	t.Helper()
	var view modproto.AgentView
	var revision uint64
	if err := base.Reader().QueryRow(`SELECT name, enabled, "group", image_ref, goal_enabled,
		goal_wait_customer_timeout_s, goal_delivery_cooldown_s, current_goal_task_key,
		last_goal_delivery_at, goal_config_revision, incarnation, event_after
		FROM agents JOIN agent_identities USING (name) WHERE name = ?`, name).
		Scan(&view.Name, &view.Enabled, &view.Group, &view.Image, &view.GoalEnabled,
			&view.GoalWaitCustomerTimeoutS, &view.GoalDeliveryCooldownS, &view.CurrentGoalTaskKey,
			&view.LastGoalDeliveryAt, &revision, &view.Incarnation, &view.EventAfter); err != nil {
		t.Fatal(err)
	}
	view.GoalConfigRevision = revision
	return view
}

type goalProjectionLog struct {
	agents []string
}

func (p *goalProjectionLog) Enqueue(agent string) { p.agents = append(p.agents, agent) }

// TestSetWritesTasksOwnedStateBeforeProjection proves that Set neither writes
// the core projection synchronously nor enqueues before its own row commits.
func TestSetWritesTasksOwnedStateBeforeProjection(t *testing.T) {
	t.Parallel()
	s, base := goalStore(t, goalNow)
	seedTask(t, s, "T-1", "agent:worker", "P2", "open", "2026-09-01T00:00:00Z")
	projection := &goalProjectionLog{}
	s.SetProjectionSink(projection)

	task, err := s.Set(context.Background(), testGoalView(t, base, "worker"), "T-1", goalNow)
	if err != nil || task.Key != "T-1" {
		t.Fatalf("Set = %#v, %v", task, err)
	}
	var projected string
	if err := base.Reader().QueryRow(`SELECT current_goal_task_key FROM agents WHERE name = 'worker'`).Scan(&projected); err != nil {
		t.Fatal(err)
	}
	if projected != "" {
		t.Fatalf("core projection = %q after Set; want no synchronous write", projected)
	}
	var owned string
	if err := s.db.QueryRow(`SELECT current_task_key FROM task_agent_goals WHERE agent = 'worker'`).Scan(&owned); err != nil {
		t.Fatal(err)
	}
	if owned != "T-1" {
		t.Fatalf("Tasks-owned Goal = %q; want T-1", owned)
	}
	if len(projection.agents) != 1 || projection.agents[0] != "worker" {
		t.Fatalf("projection enqueue = %v; want [worker] after commit", projection.agents)
	}
}

// TestDisableClearsOnlyTheOwnedKeyAndReenableSelectsCurrentTasks pins both
// halves of Goal state: delivery survives disable, while an invalid old task
// cannot return when Goal is enabled again.
func TestDisableClearsOnlyTheOwnedKeyAndReenableSelectsCurrentTasks(t *testing.T) {
	t.Parallel()
	s, base := goalStore(t, goalNow)
	seedTask(t, s, "T-1", "agent:worker", "P0", "in_progress", "2026-09-01T00:00:00Z")
	seedTask(t, s, "T-2", "agent:worker", "P1", "open", "2026-09-02T00:00:00Z")
	view := testGoalView(t, base, "worker")
	if goal, err := s.ReconcileAgent(context.Background(), view, goalNow); err != nil || goal.TaskKey != "T-1" {
		t.Fatalf("initial Goal = %#v, %v", goal, err)
	}
	if err := s.MarkGoalDelivered(context.Background(), view, goalNow); err != nil {
		t.Fatal(err)
	}
	view.GoalEnabled = false
	if goal, err := s.ReconcileAgent(context.Background(), view, goalNow); err != nil || goal.TaskKey != "" {
		t.Fatalf("disabled Goal = %#v, %v", goal, err)
	}
	var key, delivered string
	if err := s.db.QueryRow(`SELECT current_task_key, last_delivery_at FROM task_agent_goals WHERE agent = 'worker'`).Scan(&key, &delivered); err != nil {
		t.Fatal(err)
	}
	if key != "" || delivered != basestore.FormatTime(goalNow) {
		t.Fatalf("disabled owned state = (%q, %q); want empty key and preserved delivery", key, delivered)
	}

	updateTask(t, s, "T-1", "status", "done")
	view.GoalEnabled = true
	if goal, err := s.ReconcileAgent(context.Background(), view, goalNow); err != nil || goal.TaskKey != "T-2" {
		t.Fatalf("re-enabled Goal = %#v, %v; want current task T-2", goal, err)
	}
}

// TestReadOnlyGoalMethodsUseVirtualStateWithoutSeeding proves that a missing
// row of an old restore can be read from AgentView without turning Check,
// Preview or Candidate into a write or a projection enqueue.
func TestReadOnlyGoalMethodsUseVirtualStateWithoutSeeding(t *testing.T) {
	t.Parallel()
	s, base := goalStore(t, goalNow)
	seedTask(t, s, "T-1", "agent:worker", "P2", "open", "2026-09-01T00:00:00Z")
	projection := &goalProjectionLog{}
	s.SetProjectionSink(projection)
	view := testGoalView(t, base, "worker")
	view.CurrentGoalTaskKey = "T-1"
	view.LastGoalDeliveryAt = basestore.FormatTime(goalNow.Add(-time.Minute))

	if _, err := s.Check(context.Background(), view, "T-1", goalNow); err != nil {
		t.Fatalf("Check: %v", err)
	}
	if task, ok, err := s.Preview(context.Background(), view, goalNow); err != nil || !ok || task.Key != "T-1" {
		t.Fatalf("Preview = %#v, %t, %v", task, ok, err)
	}
	if task, ok, err := s.Candidate(context.Background(), view, "T-1", goalNow); err != nil || !ok || task.Key != "T-1" {
		t.Fatalf("Candidate = %#v, %t, %v", task, ok, err)
	}
	var rows int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM task_agent_goals WHERE agent = 'worker'`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 || len(projection.agents) != 0 {
		t.Fatalf("read-only calls seeded %d rows and enqueued %v", rows, projection.agents)
	}
}

// TestResetClearsOnlyTheCurrentKey: Reset clears the owned selection and
// preserves the delivery timestamp, enqueuing the projection repair.
func TestResetClearsOnlyTheCurrentKey(t *testing.T) {
	t.Parallel()
	s, base := goalStore(t, goalNow)
	seedTask(t, s, "T-1", "agent:worker", "P0", "open", "2026-09-01T00:00:00Z")
	view := testGoalView(t, base, "worker")
	if _, err := s.Set(context.Background(), view, "T-1", goalNow); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkGoalDelivered(context.Background(), view, goalNow); err != nil {
		t.Fatal(err)
	}
	projection := &goalProjectionLog{}
	s.SetProjectionSink(projection)
	if err := s.Reset(context.Background(), view); err != nil {
		t.Fatal(err)
	}
	var key, delivery string
	if err := s.db.QueryRow(`SELECT current_task_key, last_delivery_at FROM task_agent_goals WHERE agent='worker'`).
		Scan(&key, &delivery); err != nil {
		t.Fatal(err)
	}
	if key != "" || delivery != basestore.FormatTime(goalNow) {
		t.Fatalf("after Reset key=%q delivery=%q; want cleared key, preserved delivery", key, delivery)
	}
	if len(projection.agents) != 1 || projection.agents[0] != "worker" {
		t.Fatalf("enqueued = %v; want one repair for worker", projection.agents)
	}
}
