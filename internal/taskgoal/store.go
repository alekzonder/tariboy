package taskgoal

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/internal/modproto"
	basestore "github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/tasks"
)

// Goal is the task currently selected for an agent.
type Goal struct {
	Agent    string
	TaskKey  string
	Revision int64
	Reason   string
	Waiting  bool
}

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

// Store reads and writes the agents' Goals. db is the write connection; read
// is the store's read-only pool (basestore.Store.Reader), which Check uses.
type Store struct{ db, read *sql.DB }

// goalError is a Goal selection the agent must correct.
func goalError(format string, args ...any) error {
	return &tasks.Error{Status: http.StatusBadRequest, Code: "goal_failed", Msg: fmt.Sprintf(format, args...)}
}

func NewStore(s *basestore.Store) *Store { return &Store{db: s.DB, read: s.Reader()} }

// Check validates the selection Set would make and writes nothing: it
// answers every refusal of Set, in the same order and with the same error.
// It reads in a read-only transaction of the read pool, so it never waits
// for the write connection.
func (s *Store) Check(agent, key string, now time.Time) (tasks.Task, error) {
	tx, err := s.read.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return tasks.Task{}, err
	}
	defer tx.Rollback()
	return checkGoal(tx, agent, key, now)
}

// Set selects an active task assigned to agent as its sticky Goal. It calls
// nothing outside the database while its transaction is open.
func (s *Store) Set(agent, key string, now time.Time) (tasks.Task, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return tasks.Task{}, err
	}
	defer tx.Rollback()

	task, err := checkGoal(tx, agent, key, now)
	if err != nil {
		return tasks.Task{}, err
	}
	if _, err := tx.Exec(`UPDATE agents SET current_goal_task_key=? WHERE name=?`, task.Key, agent); err != nil {
		return tasks.Task{}, err
	}
	if err := tx.Commit(); err != nil {
		return tasks.Task{}, err
	}
	return task, nil
}

// checkGoal reads in tx whether agent may select key as its Goal and answers
// why not: the Goal is disabled, the task is not assigned to agent, it is not
// an active goal, or another Goal is set. The same Goal again passes.
func checkGoal(tx *sql.Tx, agent, key string, now time.Time) (tasks.Task, error) {
	var enabled bool
	var timeoutS int
	var current string
	if err := tx.QueryRow(`SELECT goal_enabled, goal_wait_customer_timeout_s, current_goal_task_key FROM agents WHERE name=?`, agent).Scan(&enabled, &timeoutS, &current); err != nil {
		return tasks.Task{}, err
	}
	if !enabled {
		return tasks.Task{}, goalError("goal is disabled")
	}
	task, waitAt, err := readGoalTask(tx, strings.TrimSpace(key), agent)
	if errors.Is(err, sql.ErrNoRows) {
		return tasks.Task{}, &tasks.Error{Status: http.StatusNotFound, Code: "not_found",
			Msg: fmt.Sprintf("task %q not found", strings.TrimSpace(key))}
	}
	if err != nil {
		return tasks.Task{}, err
	}
	valid, _, err := validGoal(task, waitAt, timeoutS, now)
	if err != nil {
		return tasks.Task{}, err
	}
	if !valid {
		return tasks.Task{}, goalError("task %s is not an active goal", task.Key)
	}
	if current != "" && current != task.Key {
		return tasks.Task{}, goalError("goal is already set to %s", current)
	}
	return task, nil
}

// ReconcileAgent validates the agent's sticky goal and selects a replacement
// when necessary. Selection and persistence share one transaction.
func (s *Store) ReconcileAgent(agent string, now time.Time) (Goal, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return Goal{}, err
	}
	defer tx.Rollback()

	goal, _, err := reconcileAgent(tx, agent, now)
	if err != nil {
		return Goal{}, err
	}
	if err := tx.Commit(); err != nil {
		return Goal{}, err
	}
	return goal, nil
}

// Current reconciles the sticky selection and returns its authoritative task.
func (s *Store) Current(agent string, now time.Time) (tasks.Task, bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return tasks.Task{}, false, err
	}
	defer tx.Rollback()

	goal, task, err := reconcileAgent(tx, agent, now)
	if err != nil {
		return tasks.Task{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return tasks.Task{}, false, err
	}
	return task, goal.TaskKey != "", nil
}

// Preview is Current without the commit: the Goal the next reconcile would
// leave, with nothing written. The reconcile runs in a transaction that is
// always rolled back.
func (s *Store) Preview(agent string, now time.Time) (tasks.Task, bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return tasks.Task{}, false, err
	}
	defer tx.Rollback()

	goal, task, err := reconcileAgent(tx, agent, now)
	if err != nil {
		return tasks.Task{}, false, err
	}
	return task, goal.TaskKey != "", nil
}

// Candidate reads the task key for agent and reports whether the agent may
// work it as a Goal now, by the rules of Set. It changes nothing: the sticky
// Goal stays as it is.
func (s *Store) Candidate(agent, key string, now time.Time) (tasks.Task, bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return tasks.Task{}, false, err
	}
	defer tx.Rollback()
	var enabled bool
	var timeoutS int
	if err := tx.QueryRow(`SELECT goal_enabled, goal_wait_customer_timeout_s FROM agents WHERE name=?`, agent).Scan(&enabled, &timeoutS); err != nil {
		return tasks.Task{}, false, err
	}
	if !enabled {
		return tasks.Task{}, false, nil
	}
	task, waitAt, err := readGoalTask(tx, strings.TrimSpace(key), agent)
	if errors.Is(err, sql.ErrNoRows) {
		return tasks.Task{}, false, nil
	}
	if err != nil {
		return tasks.Task{}, false, err
	}
	valid, _, err := validGoal(task, waitAt, timeoutS, now)
	if err != nil || !valid {
		return tasks.Task{}, false, err
	}
	return task, true, nil
}

// GoalDeliveryAllowed suppresses another goal wake while a Goal letter to the
// agent is open (a dead one does not count) and until the agent's configured
// cooldown has elapsed since the last one: last_goal_delivery_at, or without
// it the newest Goal letter. The letters are read from the core through
// mailroom after the agents row is read; nothing is held across the calls.
func (s *Store) GoalDeliveryAllowed(ctx context.Context, mailroom tasks.Mailroom, agent string, now time.Time) (bool, error) {
	var cooldown int
	var last string
	if err := s.db.QueryRowContext(ctx, `SELECT goal_delivery_cooldown_s, last_goal_delivery_at FROM agents WHERE name=?`,
		agent).Scan(&cooldown, &last); err != nil {
		return false, err
	}
	principal := "agent:" + agent
	open, err := readGoalLetters(ctx, mailroom, modproto.MailLettersQuery{To: principal, Kinds: []string{KindGoal}, State: "open", Limit: 1})
	if err != nil || len(open) > 0 {
		return false, err
	}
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
	if last == "" {
		return true, nil
	}
	at, err := parseTimestamp(last)
	if err != nil {
		return false, err
	}
	return !now.Before(at.Add(time.Duration(cooldown) * time.Second)), nil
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

func (s *Store) MarkGoalDelivered(agent string, now time.Time) error {
	_, err := s.db.Exec(`UPDATE agents SET last_goal_delivery_at=? WHERE name=?`, basestore.FormatTime(now), agent)
	return err
}

func reconcileAgent(tx *sql.Tx, agent string, now time.Time) (Goal, tasks.Task, error) {
	var enabled, bare, goalEnabled bool
	var timeoutS int
	var current string
	// The terminal-only bare image runs no iterations, so it never takes a Goal.
	if err := tx.QueryRow(`SELECT enabled, image_ref = 'bare:latest', goal_enabled,
		goal_wait_customer_timeout_s, current_goal_task_key
		FROM agents WHERE name=?`, agent).Scan(&enabled, &bare, &goalEnabled, &timeoutS, &current); err != nil {
		return Goal{}, tasks.Task{}, err
	}
	if !goalEnabled {
		if _, err := tx.Exec(`UPDATE agents SET current_goal_task_key='' WHERE name=?`, agent); err != nil {
			return Goal{}, tasks.Task{}, err
		}
		return Goal{}, tasks.Task{}, nil
	}
	if !enabled || bare {
		return Goal{}, tasks.Task{}, nil
	}

	if current != "" {
		task, waitAt, err := readGoalTask(tx, current, agent)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return Goal{}, tasks.Task{}, err
		}
		if err == nil {
			valid, waiting, err := validGoal(task, waitAt, timeoutS, now)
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
				)`, agent, task.Priority).Scan(&higherPriority)
			}
			if err != nil {
				return Goal{}, tasks.Task{}, err
			}
			if valid && !higherPriority {
				return Goal{Agent: agent, TaskKey: task.Key, Revision: task.Revision, Reason: "selected", Waiting: waiting}, task, nil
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
			LIMIT 1`, agent).Scan(&selected, &revision)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Goal{}, tasks.Task{}, err
	}

	if _, err := tx.Exec(`UPDATE agents SET current_goal_task_key=? WHERE name=?`, selected, agent); err != nil {
		return Goal{}, tasks.Task{}, err
	}
	if selected == "" {
		return Goal{}, tasks.Task{}, nil
	}

	task, _, err := readGoalTask(tx, selected, agent)
	if err != nil {
		return Goal{}, tasks.Task{}, err
	}
	return Goal{Agent: agent, TaskKey: task.Key, Revision: task.Revision, Reason: "selected"}, task, nil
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
		requestedAt, err := parseTimestamp(waitAt)
		if err != nil {
			return false, false, fmt.Errorf("parse customer wait for %s: %w", task.Key, err)
		}
		waiting := now.Before(requestedAt.Add(time.Duration(timeoutS) * time.Second))
		return waiting, waiting, nil
	default:
		return false, false, nil
	}
}

func parseTimestamp(raw string) (time.Time, error) {
	return basestore.ParseTime(raw)
}
