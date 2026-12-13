package tasks

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modules/tasks/workflowimage"
	"github.com/alekzonder/tariboy/internal/workflowproto/workflowfile"
)

// workflowActor is the principal the engine acts as: it authors assignments,
// the customer-status comment, and its wait.
const workflowActor = "system:workflow"

// snapshot loads the agent snapshot of a workflow pass and overlays the
// Tasks-owned current Goal keys of task_agent_goals, read locally after remote
// work finishes. Availability always uses that authoritative key, never the
// eventually consistent AgentView.CurrentGoalTaskKey: a present local row
// (an intentionally empty key included) overrides the projection, and only a
// missing row — an old restore awaiting its lazy seed — falls back to it.
func (s *WorkflowEngine) snapshot(ctx context.Context) (AgentSnapshot, error) {
	if s.poolRefs != nil {
		var err error
		ctx, err = s.readiness.Admit(ctx)
		if err != nil {
			return AgentSnapshot{}, err
		}
		ctx, err = CaptureGoalGeneration(ctx, s.read)
		if err != nil {
			return AgentSnapshot{}, err
		}
	}
	snap, err := s.core.snapshot(ctx)
	if err != nil {
		return AgentSnapshot{}, err
	}
	snap.ownerGeneration = CapturedGoalGeneration(ctx)
	snap.admission = CapturedGoalPass(ctx)
	goals, err := s.currentGoals(ctx, snap)
	if err != nil {
		return AgentSnapshot{}, err
	}
	return snap.WithCurrentGoals(goals), nil
}

// currentGoals reads every agent's Tasks-owned current Goal key.
func (s *WorkflowEngine) currentGoals(ctx context.Context, snap AgentSnapshot) (map[string]string, error) {
	if s.poolRefs != nil {
		tx, err := s.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return nil, err
		}
		defer tx.Rollback()
		goals := make(map[string]string, len(snap.agents))
		for name := range snap.agents {
			key, err := s.privateGoalTx(ctx, tx, snap, name)
			if err != nil {
				return nil, err
			}
			goals[name] = key
		}
		return goals, nil
	}
	rows, err := s.reader().QueryContext(ctx, `SELECT agent, current_task_key FROM task_agent_goals`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	goals := map[string]string{}
	for rows.Next() {
		var agent, key string
		if err := rows.Scan(&agent, &key); err != nil {
			return nil, err
		}
		goals[agent] = key
	}
	return goals, rows.Err()
}

// Only a known owner with a missing pair may use the registry's projection.
func (c *core) privateGoalTx(ctx context.Context, tx *sql.Tx, snap AgentSnapshot, name string) (string, error) {
	view, ok := snap.View(name)
	if !ok || snap.ownerGeneration == nil {
		return "", errors.New("missing private Goal snapshot")
	}
	if err := c.readiness.Check(snap.admission.Bind(ctx)); err != nil {
		return "", err
	}
	revision, err := c.poolRefs.ownerRevision(snap.ownerGeneration.Bind(ctx), tx, view)
	if err != nil {
		return "", err
	}
	if revision != view.GoalConfigRevision {
		return "", errors.New("private Goal revision changed")
	}
	var key string
	err = tx.QueryRowContext(ctx, "SELECT current_task_key FROM task_agent_goals WHERE agent=?", name).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return view.CurrentGoalTaskKey, nil
	}
	return key, err
}

// currentStatus finds a status of the manifest by ID.
func currentStatus(manifest workflowimage.Manifest, id string) (workflowfile.Status, bool) {
	for _, status := range manifest.Definition.Statuses {
		if status.ID == id {
			return status, true
		}
	}
	return workflowfile.Status{}, false
}

// statusOutcomes lists the outcome names a status declares, in order.
func statusOutcomes(status workflowfile.Status) []string {
	out := make([]string, 0, len(status.Transitions))
	for _, transition := range status.Transitions {
		out = append(out, transition.On)
	}
	return out
}

// workflowManagedErrorFor is workflowManagedError for a workflow task, with the
// current workflow status and its outcomes in Data.
func workflowManagedErrorFor(ctx context.Context, q queryer, task Task) error {
	manifest, err := loadManifestTx(ctx, q, task.WorkflowDigest)
	if err != nil {
		return err
	}
	outcomes := []string{}
	if status, ok := taskStatus(manifest, task); ok {
		outcomes = statusOutcomes(status)
	}
	return workflowManagedError().WithData(map[string]any{"status": task.WorkflowStatus, "outcomes": outcomes})
}

// enterStatusTx closes the current visit, opens a visit for statusID, sets
// tasks.workflow_status, derives the category and assignee, and records the
// workflow.transitioned event and notification intents. via is the actor.
func (s *WorkflowEngine) enterStatusTx(ctx context.Context, tx *sql.Tx, snap AgentSnapshot, task *Task, manifest workflowimage.Manifest, statusID, via, outcome, message string) error {
	next, ok := currentStatus(manifest, statusID)
	if !ok {
		return fmt.Errorf("workflow %s:%s has no status %q", manifest.Name, manifest.Version, statusID)
	}
	ownerPool := ""
	if !next.Terminal && next.Owner.Kind == workflowfile.OwnerCustomer {
		var err error
		if ownerPool, err = customerAgentPoolTx(ctx, tx, task.Queue); err != nil {
			return err
		}
	}
	now := s.now()
	from := task.WorkflowStatus
	if from != "" {
		// Leaving any status by any route answers the workflow's own wait (a
		// customer status's question); leaving a pool status makes the holder's
		// questions to the customer moot.
		holder := ""
		if previous, ok := taskStatus(manifest, *task); ok && !previous.Terminal && previous.Owner.Kind == workflowfile.OwnerPool {
			holder = task.Assignee
		}
		if err := resolveWorkflowWaitsTx(ctx, tx, *task, holder, now); err != nil {
			return err
		}
	}
	var last int64
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(sequence), 0) FROM task_status_visits WHERE task_id = ?`, task.ID).Scan(&last); err != nil {
		return err
	}
	if err := stopVisitScriptsTx(ctx, tx, *task, "the task entered status "+statusID, now); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE task_status_visits SET left_at = ?, outcome = ?, message = ?
		WHERE task_id = ? AND left_at = ''`, now, outcome, message, task.ID); err != nil {
		return err
	}
	// A script status runs its watch at once after it is entered.
	nextWatch := ""
	if !next.Terminal && next.Owner.Kind == workflowfile.OwnerScript && next.Watch != nil {
		nextWatch = modkit.FormatTime(s.clock())
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO task_status_visits(task_id, sequence, status_id, entered_at, entered_by, next_watch_at, workflow_digest, owner_pool)
		VALUES (?, ?, ?, ?, ?, ?, COALESCE((SELECT workflow_digest FROM tasks WHERE id = ?), ''), ?)`,
		task.ID, last+1, statusID, now, via, nextWatch, task.ID, ownerPool); err != nil {
		return err
	}

	previousAssignee, previousCategory := task.Assignee, task.Status
	task.WorkflowStatus, task.workflowOwnerPool = statusID, ownerPool
	next = withOwnerPool(next, ownerPool)
	task.CompletedAt = ""
	if next.Terminal {
		task.CompletedAt = now
	}
	state := stateIn(*task, next)
	if err := s.pickStateHolderTx(ctx, tx, snap, *task, &state); err != nil {
		return err
	}
	if err := applyState(task, state); err != nil {
		return err
	}
	if _, err := saveTaskStateTx(ctx, tx, task, previousCategory, now, false); err != nil {
		return err
	}
	if _, err := appendEventTx(ctx, tx, *task, "workflow.transitioned", Actor{Principal: via}, map[string]any{
		"from": from, "to": statusID, "outcome": outcome, "actor": via, "message": message,
	}, now); err != nil {
		return err
	}
	if !next.Terminal && next.Owner.Kind == workflowfile.OwnerCustomer {
		if err := s.openStatusWaitTx(ctx, tx, *task, next, now); err != nil {
			return err
		}
	}
	return recordAssignmentTx(ctx, tx, *task, previousAssignee, now)
}

// resolveWorkflowWaitsTx resolves open waits of a workflow task without an
// answering comment: always the workflow's own wait, and with holder set the
// questions holder asked the task's customer. Waits requested by anyone else,
// or expecting another principal, stay open.
func resolveWorkflowWaitsTx(ctx context.Context, tx *sql.Tx, task Task, holder, now string) error {
	if _, err := tx.ExecContext(ctx, `
		UPDATE task_waiting_for SET resolved_at = ?
		WHERE task_id = ? AND resolved_at = '' AND (
			requesting_principal = ? OR
			(? <> '' AND requesting_principal = ? AND expected_principal = ?))`,
		now, task.ID, workflowActor, holder, holder, task.Customer); err != nil {
		return err
	}
	// The workflow asks only the customer, so the letters these waits sent
	// are the customer's questions from the workflow and from holder.
	askers := []string{workflowActor}
	if holder != "" {
		askers = append(askers, holder)
	}
	return closeQuestionLettersTx(ctx, tx, task, task.Customer, askers, "task-outcome:"+task.WorkflowStatus, now)
}

// openStatusWaitTx asks the customer for an outcome the way a comment with a
// mention does: a comment by the workflow, an open wait, and a question
// notification.
func (s *WorkflowEngine) openStatusWaitTx(ctx context.Context, tx *sql.Tx, task Task, status workflowfile.Status, now string) error {
	body := fmt.Sprintf("@%s The task is waiting for you in workflow status %q.\nOutcomes: %s.",
		task.Customer, status.ID, strings.Join(statusOutcomes(status), ", "))
	if instructions := strings.TrimSpace(status.Instructions); instructions != "" {
		body += "\n\n" + instructions
	}
	return s.askCustomerTx(ctx, tx, task, body, now)
}

// askCustomerTx posts body as a comment by the workflow and opens the
// workflow's wait on the customer with a question notification.
func (s *WorkflowEngine) askCustomerTx(ctx context.Context, tx *sql.Tx, task Task, body, now string) error {
	result, err := tx.ExecContext(ctx, `
		INSERT INTO task_comments(task_id, author, body, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?)`, task.ID, workflowActor, body, now, now)
	if err != nil {
		return err
	}
	commentID, err := result.LastInsertId()
	if err != nil {
		return err
	}
	if _, err := upsertWait(ctx, tx, task, task.Customer, workflowActor, commentID, now); err != nil {
		return err
	}
	sequence, err := appendEventTx(ctx, tx, task, "task.comment_added", Actor{Principal: workflowActor},
		map[string]any{"comment_id": commentID, "mentions": []string{task.Customer}, "resolved": []string{}}, now)
	if err != nil {
		return err
	}
	return enqueueNotificationTx(ctx, tx, sequence, task.Customer, workflowActor,
		"task.question", task, workflowActor+" asked for an answer on "+task.Key+"\n\n"+body, now)
}

// recordAssignmentTx writes what a manual assignment writes, by the workflow:
// the task.updated event and the assignment notification.
func recordAssignmentTx(ctx context.Context, tx *sql.Tx, task Task, previousAssignee, now string) error {
	if task.Assignee == "" || task.Assignee == previousAssignee {
		return nil
	}
	sequence, err := appendEventTx(ctx, tx, task, "task.updated", Actor{Principal: workflowActor},
		map[string]any{"status": task.Status, "pull_request": task.PullRequest, "assignee": task.Assignee, "priority": task.Priority}, now)
	if err != nil {
		return err
	}
	return enqueueNotificationTx(ctx, tx, sequence, task.Assignee, workflowActor,
		"task.assigned", task, "Task assigned: "+task.Key+" "+task.Title, now)
}
