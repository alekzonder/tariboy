package tasksmodule

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
)

// Goal is the task currently selected for an agent.
type Goal struct {
	Agent    string
	TaskKey  string
	Revision int64
	Reason   string
	Waiting  bool
}

// GoalState is the Tasks-owned Goal selection and its last delivery time.
type GoalState struct {
	Agent, CurrentTaskKey, LastDeliveryAt string
}

// ProjectionSink receives a committed agent whose core Goal projection needs
// repair. Enqueue is always called after the owning transaction commits.
type ProjectionSink interface{ Enqueue(agent string) }

const goalTaskSelect = `
SELECT t.id, t.task_key, t.queue_prefix, COALESCE(p.task_key, ''),
       t.position, t.priority, t.title, t.description, t.status, t.pull_request, t.author, t.customer,
       t.group_name, t.assignee, t.manual_block_reason,
       t.open_blockers > 0 OR t.manual_block_reason <> '',
       t.revision, t.created_at, t.started_at, t.updated_at, t.completed_at,` + tasks.TaskWorkflowColumns + `,
       COALESCE((
         SELECT waiting.requested_at
         FROM task_waiting_for waiting
         WHERE waiting.task_id = t.id
           AND waiting.expected_principal = t.customer
           AND waiting.resolved_at = ''
           -- The workflow's own wait (a customer status) hands the task to the
           -- customer; it is not the holder's question and earns no grace.
           AND waiting.requesting_principal <> 'system:workflow'
         ORDER BY waiting.requested_at, waiting.id
         LIMIT 1
       ), '')
FROM tasks t
LEFT JOIN tasks p ON p.id = t.parent_id` + tasks.TaskWorkflowJoin + `
`

// GoalStore reads and writes Tasks-owned Goal rows. db is the write connection;
// read is the read-only pool. Agent settings arrive as one core snapshot,
// never as a second agents-table read.
type GoalStore struct {
	db, read   *sql.DB
	projection ProjectionSink
	private    bool
	readiness  *tasks.GoalReadiness
}

// goalError is a Goal selection the agent must correct.
func goalError(format string, args ...any) error {
	return &tasks.Error{Status: http.StatusBadRequest, Code: "goal_failed", Msg: fmt.Sprintf(format, args...)}
}

func NewGoalStore(db, read *sql.DB) *GoalStore { return &GoalStore{db: db, read: read} }

// SetProjectionSink sets the asynchronous core-projection repair target.
// NewRuntime sets it before starting workers. Isolated tests may leave it nil.
func (s *GoalStore) SetProjectionSink(sink ProjectionSink) { s.projection = sink }

func (s *GoalStore) enqueue(agent string) {
	if s.projection != nil {
		s.projection.Enqueue(agent)
	}
}

func projectedGoalState(view modproto.AgentView) GoalState {
	return GoalState{Agent: view.Name, CurrentTaskKey: view.CurrentGoalTaskKey, LastDeliveryAt: view.LastGoalDeliveryAt}
}

type goalQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// readGoalState returns the owned row. A missing row of an old archive is a
// virtual projection only: reads never seed it, while ensureStateTx does on a
// subsequent write. found distinguishes that fallback from an intentionally
// empty owned row.
func readGoalState(ctx context.Context, q goalQueryer, view modproto.AgentView) (state GoalState, found bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT current_task_key, last_delivery_at FROM task_agent_goals WHERE agent = ?`, view.Name).
		Scan(&state.CurrentTaskKey, &state.LastDeliveryAt)
	if errors.Is(err, sql.ErrNoRows) {
		return projectedGoalState(view), false, nil
	}
	state.Agent = view.Name
	return state, err == nil, err
}

// ensureStateTx lazily seeds an old archive's missing row from its AgentView.
// ON CONFLICT DO NOTHING is important: an existing empty row is authoritative
// and must never be overwritten by a stale core projection.
func ensureStateTx(ctx context.Context, tx *sql.Tx, view modproto.AgentView) error {
	state := projectedGoalState(view)
	_, err := tx.ExecContext(ctx, `INSERT INTO task_agent_goals(agent, current_task_key, last_delivery_at)
		VALUES (?, ?, ?) ON CONFLICT(agent) DO NOTHING`, state.Agent, state.CurrentTaskKey, state.LastDeliveryAt)
	return err
}

// EnsureGoalState lazily restores a missing owned row from the core snapshot.
// It does not enqueue: ProjectionWorker.SyncAll projects the captured snapshot
// itself after this seed.
func (s *GoalStore) EnsureGoalState(ctx context.Context, view modproto.AgentView) error {
	tx, err := s.beginGoalTx(ctx, view, false)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := ensureStateTx(ctx, tx, view); err != nil {
		return err
	}
	return tx.Commit()
}

// Check validates the selection Set would make and writes nothing: it answers
// every refusal of Set, in the same order and with the same error. It reads in
// a read-only transaction of the read pool and never calls the core.
func (s *GoalStore) Check(ctx context.Context, view modproto.AgentView, key string, now time.Time) (tasks.Task, error) {
	tx, err := s.beginGoalTx(ctx, view, true)
	if err != nil {
		return tasks.Task{}, err
	}
	defer tx.Rollback()
	state, _, err := readGoalState(ctx, tx, view)
	if err != nil {
		return tasks.Task{}, err
	}
	return checkGoal(tx, view, state, key, now)
}

// Set selects an active task assigned to the agent as its sticky Goal. Only
// task_agent_goals changes; projection repair is enqueued after the commit.
func (s *GoalStore) Set(ctx context.Context, view modproto.AgentView, key string, now time.Time) (tasks.Task, error) {
	tx, err := s.beginGoalTx(ctx, view, false)
	if err != nil {
		return tasks.Task{}, err
	}
	defer tx.Rollback()
	if err := ensureStateTx(ctx, tx, view); err != nil {
		return tasks.Task{}, err
	}
	state, _, err := readGoalState(ctx, tx, view)
	if err != nil {
		return tasks.Task{}, err
	}
	task, err := checkGoal(tx, view, state, key, now)
	if err != nil {
		return tasks.Task{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE task_agent_goals SET current_task_key = ? WHERE agent = ?`, task.Key, view.Name); err != nil {
		return tasks.Task{}, err
	}
	if err := tx.Commit(); err != nil {
		return tasks.Task{}, err
	}
	s.enqueue(view.Name)
	return task, nil
}

// checkGoal reads in tx whether the agent may select key as its Goal and
// answers why not: Goal is disabled, the task is not assigned to the agent, it
// is not an active goal, or another Goal is set. The same Goal again passes.
func checkGoal(tx *sql.Tx, view modproto.AgentView, state GoalState, key string, now time.Time) (tasks.Task, error) {
	if !view.GoalEnabled {
		return tasks.Task{}, goalError("goal is disabled")
	}
	task, waitAt, err := readGoalTask(tx, strings.TrimSpace(key), view.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return tasks.Task{}, &tasks.Error{Status: http.StatusNotFound, Code: "not_found",
			Msg: fmt.Sprintf("task %q not found", strings.TrimSpace(key))}
	}
	if err != nil {
		return tasks.Task{}, err
	}
	valid, _, err := validGoal(task, waitAt, view.GoalWaitCustomerTimeoutS, now)
	if err != nil {
		return tasks.Task{}, err
	}
	if !valid {
		return tasks.Task{}, goalError("task %s is not an active goal", task.Key)
	}
	if state.CurrentTaskKey != "" && state.CurrentTaskKey != task.Key {
		return tasks.Task{}, goalError("goal is already set to %s", state.CurrentTaskKey)
	}
	return task, nil
}

// ReconcileAgent validates the agent's sticky goal and selects a replacement
// when necessary. Selection and Tasks-owned persistence share one transaction;
// projection repair starts only after that transaction commits.
func (s *GoalStore) ReconcileAgent(ctx context.Context, view modproto.AgentView, now time.Time) (Goal, error) {
	tx, err := s.beginGoalTx(ctx, view, false)
	if err != nil {
		return Goal{}, err
	}
	defer tx.Rollback()
	if err := ensureStateTx(ctx, tx, view); err != nil {
		return Goal{}, err
	}
	state, _, err := readGoalState(ctx, tx, view)
	if err != nil {
		return Goal{}, err
	}
	goal, _, err := reconcileAgent(tx, view, state, now, true)
	if err != nil {
		return Goal{}, err
	}
	if err := tx.Commit(); err != nil {
		return Goal{}, err
	}
	s.enqueue(view.Name)
	return goal, nil
}

// Current reconciles the sticky selection and returns its authoritative task.
func (s *GoalStore) Current(ctx context.Context, view modproto.AgentView, now time.Time) (tasks.Task, bool, error) {
	tx, err := s.beginGoalTx(ctx, view, false)
	if err != nil {
		return tasks.Task{}, false, err
	}
	defer tx.Rollback()
	if err := ensureStateTx(ctx, tx, view); err != nil {
		return tasks.Task{}, false, err
	}
	state, _, err := readGoalState(ctx, tx, view)
	if err != nil {
		return tasks.Task{}, false, err
	}
	goal, task, err := reconcileAgent(tx, view, state, now, true)
	if err != nil {
		return tasks.Task{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return tasks.Task{}, false, err
	}
	s.enqueue(view.Name)
	return task, goal.TaskKey != "", nil
}

// Preview is Current without a write or an enqueue: the Goal the next
// reconcile would leave. It uses the read pool and a virtual AgentView row
// only when the owned row is missing.
func (s *GoalStore) Preview(ctx context.Context, view modproto.AgentView, now time.Time) (tasks.Task, bool, error) {
	tx, err := s.beginGoalTx(ctx, view, true)
	if err != nil {
		return tasks.Task{}, false, err
	}
	defer tx.Rollback()
	state, _, err := readGoalState(ctx, tx, view)
	if err != nil {
		return tasks.Task{}, false, err
	}
	goal, task, err := reconcileAgent(tx, view, state, now, false)
	if err != nil {
		return tasks.Task{}, false, err
	}
	return task, goal.TaskKey != "", nil
}

// Candidate reads the task key for the agent and reports whether the agent may
// work it as a Goal now, by the rules of Set. It changes nothing: the sticky
// Goal stays as it is and no projection is enqueued.
func (s *GoalStore) Candidate(ctx context.Context, view modproto.AgentView, key string, now time.Time) (tasks.Task, bool, error) {
	tx, err := s.beginGoalTx(ctx, view, true)
	if err != nil {
		return tasks.Task{}, false, err
	}
	defer tx.Rollback()
	if !view.GoalEnabled {
		return tasks.Task{}, false, nil
	}
	task, waitAt, err := readGoalTask(tx, strings.TrimSpace(key), view.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return tasks.Task{}, false, nil
	}
	if err != nil {
		return tasks.Task{}, false, err
	}
	valid, _, err := validGoal(task, waitAt, view.GoalWaitCustomerTimeoutS, now)
	if err != nil || !valid {
		return tasks.Task{}, false, err
	}
	return task, true, nil
}

// GoalDeliveryAllowed suppresses another goal wake while a Goal letter to the
// agent is open (a dead one does not count) and until the configured cooldown
// has elapsed since the last one: the owned last_delivery_at, or without it
// the newest Goal letter. The local read ends before the core mail calls.
func (s *GoalStore) GoalDeliveryAllowed(ctx context.Context, mailroom tasks.Mailroom, view modproto.AgentView, now time.Time) (bool, error) {
	ctx, err := s.captureOwner(ctx)
	if err != nil {
		return false, err
	}
	state, err := s.goalState(ctx, view)
	if err != nil {
		return false, err
	}
	principal := "agent:" + view.Name
	open, err := readGoalLetters(ctx, mailroom, modproto.MailLettersQuery{To: principal, Kinds: []string{KindGoal}, State: "open", Limit: 1})
	if err != nil {
		return false, err
	}
	if len(open) > 0 {
		return false, s.recheckOwner(ctx, view)
	}
	last := state.LastDeliveryAt
	if last == "" {
		newest, err := readGoalLetters(ctx, mailroom, modproto.MailLettersQuery{
			To: principal, Kinds: []string{KindGoal}, State: "any", Newest: true, Limit: 1,
		})
		if err != nil {
			return false, err
		}
		if len(newest) > 0 {
			last = newest[0].CreatedAt
		}
	}
	if err := s.recheckOwner(ctx, view); err != nil {
		return false, err
	}
	if last == "" {
		return true, nil
	}
	at, err := modkit.ParseStoredTime(last)
	if err != nil {
		return false, err
	}
	return cooldownWait(at, now, view.GoalDeliveryCooldownS) == 0, nil
}

// readGoalLetters is one bounded read of the agent's Goal letters from the core.
func readGoalLetters(ctx context.Context, mailroom tasks.Mailroom, q modproto.MailLettersQuery) ([]modproto.Letter, error) {
	ctx, cancel := tasks.MailContext(ctx)
	defer cancel()
	letters, err := mailroom.Letters(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("read the goal letters of %s: %w", q.To, err)
	}
	return letters, nil
}

// Reset clears only the owned current Goal key, preserving the delivery
// timestamp. A missing owned row is seeded from the view first, so the clear
// is authoritative over the stale core projection.
func (s *GoalStore) Reset(ctx context.Context, view modproto.AgentView) error {
	tx, err := s.beginGoalTx(ctx, view, false)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := ensureStateTx(ctx, tx, view); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE task_agent_goals SET current_task_key = '' WHERE agent = ?`, view.Name); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.enqueue(view.Name)
	return nil
}

func (s *GoalStore) MarkGoalDelivered(ctx context.Context, view modproto.AgentView, now time.Time) error {
	tx, err := s.beginGoalTx(ctx, view, false)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := ensureStateTx(ctx, tx, view); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE task_agent_goals SET last_delivery_at = ? WHERE agent = ?`, modkit.FormatTime(now), view.Name); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.enqueue(view.Name)
	return nil
}

// reconcileAgent computes one selection. When write is false it performs no
// UPDATE at all, which is the dry-run contract of Preview.
func reconcileAgent(tx *sql.Tx, view modproto.AgentView, state GoalState, now time.Time, write bool) (Goal, tasks.Task, error) {
	if !view.GoalEnabled {
		if write {
			// Disable clears only the selection; the delivery timestamp remains.
			if _, err := tx.Exec(`UPDATE task_agent_goals SET current_task_key = '' WHERE agent = ?`, view.Name); err != nil {
				return Goal{}, tasks.Task{}, err
			}
		}
		return Goal{}, tasks.Task{}, nil
	}
	// The terminal-only bare image and a stopped agent preserve a valid sticky
	// key but select and receive nothing.
	if !view.Enabled || view.Image == "bare:latest" {
		return Goal{}, tasks.Task{}, nil
	}

	current := state.CurrentTaskKey
	if current != "" {
		task, waitAt, err := readGoalTask(tx, current, view.Name)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return Goal{}, tasks.Task{}, err
		}
		if err == nil {
			valid, waiting, err := validGoal(task, waitAt, view.GoalWaitCustomerTimeoutS, now)
			if err != nil {
				return Goal{}, tasks.Task{}, err
			}
			var higherPriority bool
			if valid {
				err = tx.QueryRow(`SELECT EXISTS(
					SELECT 1 FROM tasks t
					WHERE t.assignee='agent:' || ?
					  AND t.status IN ('in_progress','open') AND t.priority < ?
					  AND t.manual_block_reason = '' AND t.open_blockers = 0
				)`, view.Name, task.Priority).Scan(&higherPriority)
			}
			if err != nil {
				return Goal{}, tasks.Task{}, err
			}
			if valid && !higherPriority {
				return Goal{Agent: view.Name, TaskKey: task.Key, Revision: task.Revision, Reason: "selected", Waiting: waiting}, task, nil
			}
		}
	}

	selected := ""
	var revision int64
	err := tx.QueryRow(`
			SELECT t.task_key, t.revision
			FROM tasks t
			WHERE t.assignee='agent:' || ?
			  AND t.status IN ('in_progress','open')
			  AND t.manual_block_reason = '' AND t.open_blockers = 0
			ORDER BY CASE t.priority WHEN 'P0' THEN 0 WHEN 'P1' THEN 1 WHEN 'P2' THEN 2 ELSE 3 END,
			         CASE t.status WHEN 'in_progress' THEN 0 ELSE 1 END,
			         t.created_at, t.task_key
			LIMIT 1`, view.Name).Scan(&selected, &revision)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Goal{}, tasks.Task{}, err
	}

	if write {
		if _, err := tx.Exec(`UPDATE task_agent_goals SET current_task_key = ? WHERE agent = ?`, selected, view.Name); err != nil {
			return Goal{}, tasks.Task{}, err
		}
	}
	if selected == "" {
		return Goal{}, tasks.Task{}, nil
	}

	task, _, err := readGoalTask(tx, selected, view.Name)
	if err != nil {
		return Goal{}, tasks.Task{}, err
	}
	return Goal{Agent: view.Name, TaskKey: task.Key, Revision: task.Revision, Reason: "selected"}, task, nil
}

func readGoalTask(tx *sql.Tx, key, agent string) (tasks.Task, string, error) {
	var task tasks.Task
	var blocked bool
	var waitAt string
	// A key reaches this path from an agent, so it is normalized, and a key
	// retired by the random key migration resolves through its alias — an
	// agent's stored context can still name the number it was given.
	key = tasks.NormalizeKey(key)
	workflow, finish := tasks.WorkflowScanTargets(&task)
	dest := []any{
		&task.ID, &task.Key, &task.Queue, &task.ParentKey,
		&task.Position, &task.Priority, &task.Title, &task.Description, &task.Status, &task.PullRequest, &task.Author, &task.Customer,
		&task.Group, &task.Assignee, &task.ManualBlockReason, &blocked,
		&task.Revision, &task.CreatedAt, &task.StartedAt, &task.UpdatedAt, &task.CompletedAt,
	}
	dest = append(append(dest, workflow...), &waitAt)
	err := tx.QueryRow(goalTaskSelect+`
		WHERE (t.task_key=? OR t.id=(SELECT task_id FROM task_key_aliases WHERE old_key=?))
		  AND t.assignee='agent:' || ?`, key, key, agent).Scan(dest...)
	task.Blocked = blocked
	finish()
	return task, waitAt, err
}

func validGoal(task tasks.Task, waitAt string, timeoutS int, now time.Time) (bool, bool, error) {
	if task.Blocked {
		return false, false, nil
	}
	switch task.Status {
	case "open", "in_progress":
		return true, false, nil
	case "wait_customer":
		if waitAt == "" {
			return false, false, nil
		}
		requestedAt, err := modkit.ParseStoredTime(waitAt)
		if err != nil {
			return false, false, fmt.Errorf("parse customer wait for %s: %w", task.Key, err)
		}
		waiting := now.Before(requestedAt.Add(time.Duration(timeoutS) * time.Second))
		return waiting, waiting, nil
	default:
		return false, false, nil
	}
}

// goalState releases its read snapshot before a mail or projection call.
func (s *GoalStore) goalState(ctx context.Context, view modproto.AgentView) (GoalState, error) {
	tx, err := s.beginGoalTx(ctx, view, true)
	if err != nil {
		return GoalState{}, err
	}
	defer tx.Rollback()
	state, _, err := readGoalState(ctx, tx, view)
	return state, err
}
