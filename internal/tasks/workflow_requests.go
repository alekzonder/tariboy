package tasks

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/internal/workflowfile"
	"github.com/alekzonder/tariboy/internal/workflowimage"
)

// maxTransitionMessageBytes is the largest message an advance may carry.
const maxTransitionMessageBytes = 4 << 10

// AdvanceInput declares an outcome for a task's current workflow status.
type AdvanceInput struct {
	Outcome string `json:"outcome"`
	Message string `json:"message"`
	// From is the status the caller believes the task is in. When set and
	// different from the current status the advance is refused with
	// status_changed, so a retry or a double click cannot apply twice.
	From string `json:"from,omitempty"`
}

// Advance declares an outcome for the current status. A pool status accepts
// it from the holder; a customer status from the customer. A transition
// without checks applies in this call. A transition with checks is recorded
// as a pending request with a pending run of its first check, and applies when
// the last check passes.
func (s *WorkflowEngine) Advance(ctx context.Context, actor Actor, key string, in AdvanceInput) (TransitionRequest, error) {
	actor, err := s.actor(ctx, actor)
	if err != nil {
		return TransitionRequest{}, err
	}
	snap, err := s.snapshot(ctx)
	if err != nil {
		return TransitionRequest{}, err
	}
	return s.advance(ctx, snap, actor, key, in, 0)
}

// RetryTransitionRequest runs the checks of failed request id again as a new
// request with the same outcome, message and requester. Customer only, and
// only for the task's latest request made in its open visit: a failure is a
// broken script or environment the customer may have fixed since, while a
// rejection is the holder's to answer.
func (s *WorkflowEngine) RetryTransitionRequest(ctx context.Context, actor Actor, key string, id int64) (TransitionRequest, error) {
	actor, err := s.requireWorkflowOperator(actor)
	if err != nil {
		return TransitionRequest{}, err
	}
	snap, err := s.snapshot(ctx)
	if err != nil {
		return TransitionRequest{}, err
	}
	return s.advance(ctx, snap, actor, key, AdvanceInput{}, id)
}

// advance records a transition request. With retryOf set it repeats that
// failed request in place of in, on behalf of its requester.
func (s *WorkflowEngine) advance(ctx context.Context, snap AgentSnapshot, actor Actor, key string, in AdvanceInput, retryOf int64) (TransitionRequest, error) {
	in.Outcome = strings.TrimSpace(in.Outcome)
	if len(in.Message) > maxTransitionMessageBytes {
		return TransitionRequest{}, newError(http.StatusBadRequest, "invalid_message",
			"a transition message is limited to 4 KiB")
	}
	// snap is the availability snapshot the caller loaded before this
	// transaction: entering the target status may dispatch a holder.
	ctx, eager := withEagerCloses(ctx)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return TransitionRequest{}, err
	}
	defer tx.Rollback()
	task, manifest, err := artifactTaskTx(ctx, tx, actor, key)
	if err != nil {
		return TransitionRequest{}, err
	}
	if err := requireOpenWorkflow(task); err != nil {
		return TransitionRequest{}, err
	}
	requester := actor.Principal
	if retryOf != 0 {
		if in, requester, err = retriedRequestTx(ctx, tx, task, retryOf); err != nil {
			return TransitionRequest{}, err
		}
	}
	if in.From = strings.TrimSpace(in.From); in.From != "" && in.From != task.WorkflowStatus {
		return TransitionRequest{}, newError(http.StatusConflict, "status_changed",
			"task "+task.Key+" is in status "+task.WorkflowStatus+", not "+in.From).
			WithData(map[string]any{"status": task.WorkflowStatus})
	}
	status, ok := taskStatus(manifest, task)
	if !ok {
		return TransitionRequest{}, newError(http.StatusConflict, "status_unknown",
			"task "+task.Key+" is in status "+task.WorkflowStatus+", which its workflow does not declare")
	}
	if err := advanceRequireOwnerTx(ctx, tx, task, manifest, status, actor, retryOf); err != nil {
		return TransitionRequest{}, err
	}
	transition, ok := statusTransition(status, in.Outcome)
	if !ok {
		return TransitionRequest{}, newError(http.StatusBadRequest, "outcome_unknown",
			"status "+status.ID+" does not declare outcome "+in.Outcome).
			WithData(map[string]any{"outcomes": statusOutcomes(status)})
	}
	if err := advanceArtifactsTx(ctx, tx, task, transition, in.Outcome); err != nil {
		return TransitionRequest{}, err
	}
	if err := advanceChecksTx(ctx, tx, task, transition); err != nil {
		return TransitionRequest{}, err
	}
	now := s.now()
	if err := guardRevisionTx(ctx, tx, task); err != nil {
		return TransitionRequest{}, err
	}
	visitID, id, err := advanceInsertRequestTx(ctx, tx, task, in, requester, now)
	if err != nil {
		return TransitionRequest{}, err
	}
	request := TransitionRequest{ID: id, TaskKey: task.Key, Outcome: in.Outcome, Message: in.Message,
		Actor: requester, State: RequestStateApplied, CreatedAt: now, FinishedAt: now}
	if len(transition.Checks) > 0 {
		request.State, request.FinishedAt = RequestStatePending, ""
		request.WaitSeconds = checkWaitSeconds(transition)
	}
	payload := map[string]any{
		"request_id": id, "status": status.ID, "outcome": in.Outcome, "actor": requester, "state": request.State,
	}
	if retryOf != 0 {
		payload["retry_of"], payload["retried_by"] = retryOf, actor.Principal
	}
	if _, err := appendEventTx(ctx, tx, task, "workflow.transition_requested", actor, payload, now); err != nil {
		return TransitionRequest{}, err
	}
	// A transition with checks stays pending; the worker runs the first check
	// and CompleteScriptRun moves the request on.
	if len(transition.Checks) > 0 {
		check := transition.Checks[0]
		if err := insertScriptRunTx(ctx, tx, task.ID, visitID, id, RunKindCheck, check.Script, checkRunAs(check), checkHolder(check, task.Assignee), 0, now); err != nil {
			return TransitionRequest{}, err
		}
		if err := tx.Commit(); err != nil {
			return TransitionRequest{}, err
		}
		s.runEagerCloses(ctx, eager)
		s.signal()
		return request, nil
	}
	if err := s.applyTransitionTx(ctx, tx, snap, &task, manifest, id, transition, actor.Principal, in.Message); err != nil {
		return TransitionRequest{}, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT finished_at FROM task_transition_requests WHERE id = ?`, id).
		Scan(&request.FinishedAt); err != nil {
		return TransitionRequest{}, err
	}
	if err := tx.Commit(); err != nil {
		return TransitionRequest{}, err
	}
	s.runEagerCloses(ctx, eager)
	s.signal()
	return request, nil
}

// advanceRequireOwnerTx refuses a request by an actor that does not own the
// task's current status.
func advanceRequireOwnerTx(ctx context.Context, tx *sql.Tx, task Task, manifest workflowimage.Manifest, status workflowfile.Status, actor Actor, retryOf int64) error {
	// A retry is the customer's override; the requester owned the status when
	// it first asked.
	owns := retryOf != 0
	if !owns {
		var err error
		if owns, err = ownsStatusTx(ctx, tx, task, manifest, status, actor); err != nil {
			return err
		}
	}
	if !owns {
		return newError(http.StatusForbidden, "not_holder",
			actor.Principal+" does not own status "+status.ID+" of "+task.Key)
	}
	return nil
}

// advanceArtifactsTx refuses an outcome whose transition requires artifacts
// the task has no value for.
func advanceArtifactsTx(ctx context.Context, tx *sql.Tx, task Task, transition workflowfile.Transition, outcome string) error {
	artifacts, err := currentArtifactsTx(ctx, tx, task.ID)
	if err != nil {
		return err
	}
	if missing := missingArtifacts(transition, artifactNames(artifacts)); len(missing) > 0 {
		return newError(http.StatusConflict, "artifact_missing",
			"outcome "+outcome+" requires artifacts with no value: "+strings.Join(missing, ", ")).
			WithData(map[string]any{"missing": missing})
	}
	return nil
}

// advanceChecksTx refuses a request while another request of the task is
// pending or, for a transition with checks, a script run is still active.
func advanceChecksTx(ctx context.Context, tx *sql.Tx, task Task, transition workflowfile.Transition) error {
	var pending bool
	if err := tx.QueryRowContext(ctx, `
		SELECT EXISTS(SELECT 1 FROM task_transition_requests WHERE task_id = ? AND state = 'pending')`,
		task.ID).Scan(&pending); err != nil {
		return err
	}
	if pending {
		return newError(http.StatusConflict, "transition_pending",
			"another transition request of "+task.Key+" is still running")
	}
	// Runs of one task never overlap: a run cancelled when the task left its
	// previous status may still be stopping.
	if len(transition.Checks) > 0 {
		var active bool
		if err := tx.QueryRowContext(ctx, `
			SELECT EXISTS(SELECT 1 FROM task_script_runs WHERE task_id = ? AND state IN ('pending', 'running'))`,
			task.ID).Scan(&active); err != nil {
			return err
		}
		if active {
			return newError(http.StatusConflict, "script_running",
				"a script run of "+task.Key+" is still stopping; retry the request shortly")
		}
	}
	return nil
}

// advanceInsertRequestTx records a pending request in the task's current
// visit and returns the visit and the request ids.
func advanceInsertRequestTx(ctx context.Context, tx *sql.Tx, task Task, in AdvanceInput, requester, now string) (int64, int64, error) {
	var visitID int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM task_status_visits WHERE task_id = ? AND left_at = ''`,
		task.ID).Scan(&visitID); err != nil {
		return 0, 0, err
	}
	result, err := tx.ExecContext(ctx, `
		INSERT INTO task_transition_requests(task_id, visit_id, outcome, message, actor, state, created_at)
		VALUES (?, ?, ?, ?, ?, 'pending', ?)`,
		task.ID, visitID, in.Outcome, in.Message, requester, now)
	if err != nil {
		return 0, 0, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return 0, 0, err
	}
	// A request, whatever becomes of it, ends a run of idle iterations.
	if _, err := tx.ExecContext(ctx, `UPDATE task_status_visits SET idle_iterations = 0 WHERE id = ?`, visitID); err != nil {
		return 0, 0, err
	}
	return visitID, id, nil
}

// retriedRequestTx returns the outcome, message and requester of failed
// request id, refusing a request that is not the task's latest or was made in
// an earlier visit.
func retriedRequestTx(ctx context.Context, tx *sql.Tx, task Task, id int64) (AdvanceInput, string, error) {
	var in AdvanceInput
	var requester string
	var state RequestState
	var latest, current bool
	err := tx.QueryRowContext(ctx, `
		SELECT r.outcome, r.message, r.actor, r.state,
			r.id = (SELECT MAX(id) FROM task_transition_requests WHERE task_id = r.task_id),
			v.left_at = ''
		FROM task_transition_requests r JOIN task_status_visits v ON v.id = r.visit_id
		WHERE r.task_id = ? AND r.id = ?`, task.ID, id).
		Scan(&in.Outcome, &in.Message, &requester, &state, &latest, &current)
	if errors.Is(err, sql.ErrNoRows) {
		return in, "", newError(http.StatusNotFound, "not_found",
			fmt.Sprintf("transition request %d of %s not found", id, task.Key))
	}
	if err != nil {
		return in, "", err
	}
	if state != RequestStateFailed {
		return in, "", newError(http.StatusConflict, "request_not_failed",
			fmt.Sprintf("transition request %d of %s is %s; only a failed request can be retried", id, task.Key, state))
	}
	if !latest || !current {
		return in, "", newError(http.StatusConflict, "request_superseded",
			fmt.Sprintf("transition request %d of %s is no longer the task's latest request in its current status", id, task.Key))
	}
	return in, requester, nil
}

// applyTransitionTx applies a transition request: it marks request requestID
// applied and enters the transition's target status with its outcome and
// message. It is the one place a request becomes a status change; a caller
// that applies a pending request later must first confirm the request's visit
// is still the task's open visit.
func (s *WorkflowEngine) applyTransitionTx(ctx context.Context, tx *sql.Tx, snap AgentSnapshot, task *Task, manifest workflowimage.Manifest, requestID int64, transition workflowfile.Transition, actor, message string) error {
	if _, err := tx.ExecContext(ctx, `
		UPDATE task_transition_requests SET state = 'applied', finished_at = ? WHERE id = ?`,
		s.now(), requestID); err != nil {
		return err
	}
	return s.enterStatusTx(ctx, tx, snap, task, manifest, transition.To, actor, transition.On, message)
}

// checkWaitMargin is added to the check timeouts of a transition to bound how
// long a caller waits for its request: time to schedule the runs and apply.
const checkWaitMargin = 30 * time.Second

// checkWaitSeconds is the sum of the timeouts of the transition's checks, each
// defaulting to workflowfile.DefaultCheckTimeout, plus checkWaitMargin.
func checkWaitSeconds(transition workflowfile.Transition) int {
	total := checkWaitMargin
	for _, check := range transition.Checks {
		total += scriptTimeout(check.Timeout, workflowfile.DefaultCheckTimeout)
	}
	return int(total / time.Second)
}

// GetTransitionRequest returns one transition request of a task the actor may
// read. A pending request carries WaitSeconds.
func (s *WorkflowEngine) GetTransitionRequest(ctx context.Context, actor Actor, key string, id int64) (TransitionRequest, error) {
	actor, err := s.actor(ctx, actor)
	if err != nil {
		return TransitionRequest{}, err
	}
	task, manifest, err := workflowReadTaskTx(ctx, s.db, actor, key)
	if err != nil {
		return TransitionRequest{}, err
	}
	request := TransitionRequest{TaskKey: task.Key}
	var visitID int64
	err = s.db.QueryRowContext(ctx, `
		SELECT id, outcome, message, actor, state, result_message, created_at, finished_at, visit_id
		FROM task_transition_requests WHERE task_id = ? AND id = ?`, task.ID, id).Scan(
		&request.ID, &request.Outcome, &request.Message, &request.Actor, &request.State,
		&request.ResultMessage, &request.CreatedAt, &request.FinishedAt, &visitID)
	if errors.Is(err, sql.ErrNoRows) {
		return TransitionRequest{}, newError(http.StatusNotFound, "not_found",
			fmt.Sprintf("transition request %d of %s not found", id, task.Key))
	}
	if err != nil {
		return TransitionRequest{}, err
	}
	if request.State == RequestStatePending {
		var statusID string
		if err := s.db.QueryRowContext(ctx, `SELECT status_id FROM task_status_visits WHERE id = ?`, visitID).
			Scan(&statusID); err != nil {
			return TransitionRequest{}, err
		}
		if status, ok := currentStatus(manifest, statusID); ok {
			if transition, ok := statusTransition(status, request.Outcome); ok {
				request.WaitSeconds = checkWaitSeconds(transition)
			}
		}
	}
	return request, nil
}

// MoveWorkflow moves a task to any status without checks. Customer only.
func (s *WorkflowEngine) MoveWorkflow(ctx context.Context, actor Actor, key, to, reason string) (Task, error) {
	actor, err := s.requireWorkflowOperator(actor)
	if err != nil {
		return Task{}, err
	}
	to, reason = strings.TrimSpace(to), strings.TrimSpace(reason)
	snap, err := s.snapshot(ctx)
	if err != nil {
		return Task{}, err
	}
	ctx, eager := withEagerCloses(ctx)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Task{}, err
	}
	defer tx.Rollback()
	task, manifest, err := artifactTaskTx(ctx, tx, actor, key)
	if err != nil {
		return Task{}, err
	}
	if _, ok := currentStatus(manifest, to); !ok {
		ids := make([]string, 0, len(manifest.Definition.Statuses))
		for _, status := range manifest.Definition.Statuses {
			ids = append(ids, status.ID)
		}
		return Task{}, newError(http.StatusBadRequest, "status_unknown",
			"workflow "+manifest.Name+" does not declare status "+to).
			WithData(map[string]any{"statuses": ids})
	}
	now := s.now()
	pausedReason, err := overrideWorkflowTx(ctx, tx, &task, "moved by "+actor.Principal, now)
	if err != nil {
		return Task{}, err
	}
	from := task.WorkflowStatus
	if err := s.enterStatusTx(ctx, tx, snap, &task, manifest, to, actor.Principal, "", reason); err != nil {
		return Task{}, err
	}
	if err := recordOverrideResumeTx(ctx, tx, task, actor, from, "move", pausedReason, now); err != nil {
		return Task{}, err
	}
	if _, err := appendEventTx(ctx, tx, task, "workflow.moved", actor, map[string]any{
		"from": from, "to": to, "actor": actor.Principal, "reason": reason,
	}, now); err != nil {
		return Task{}, err
	}
	moved, err := taskByID(ctx, tx, task.ID)
	if err != nil {
		return Task{}, err
	}
	if err := tx.Commit(); err != nil {
		return Task{}, err
	}
	s.runEagerCloses(ctx, eager)
	s.signal()
	moved.Access = "write"
	return moved, nil
}

// overrideWorkflowTx prepares a task for the customer's override of its
// workflow, a move or an upgrade: it confirms the revision, cancels a pending
// request, clears a pause, and hands the task back to holders the customer
// released. It returns the pause reason it cleared.
func overrideWorkflowTx(ctx context.Context, tx *sql.Tx, task *Task, why, now string) (string, error) {
	if err := guardRevisionTx(ctx, tx, *task); err != nil {
		return "", err
	}
	if err := cancelPendingRequestTx(ctx, tx, *task, why, now); err != nil {
		return "", err
	}
	// The override is the customer's decision on a paused task; enterStatusTx
	// dispatches only an unpaused one, and answers the pause wait when it
	// leaves the visit.
	pausedReason := task.WorkflowPausedReason
	if pausedReason != "" {
		task.WorkflowPausedReason = ""
		if _, err := tx.ExecContext(ctx, `UPDATE tasks SET workflow_paused_reason = '' WHERE id = ?`, task.ID); err != nil {
			return "", err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM task_workflow_holders WHERE task_id = ? AND released = 1`, task.ID); err != nil {
		return "", err
	}
	return pausedReason, nil
}

// recordOverrideResumeTx records the workflow.resumed event of an override
// that cleared pausedReason; it does nothing for an unpaused task.
func recordOverrideResumeTx(ctx context.Context, tx *sql.Tx, task Task, actor Actor, from, decision, pausedReason, now string) error {
	if pausedReason == "" {
		return nil
	}
	_, err := appendEventTx(ctx, tx, task, "workflow.resumed", actor, map[string]any{
		"status": from, "decision": decision, "actor": actor.Principal, "reason": pausedReason,
	}, now)
	return err
}

// CancelWorkflowTask closes a workflow task as cancelled. Customer only.
func (s *WorkflowEngine) CancelWorkflowTask(ctx context.Context, actor Actor, key string) (Task, error) {
	actor, err := s.requireWorkflowOperator(actor)
	if err != nil {
		return Task{}, err
	}
	ctx, eager := withEagerCloses(ctx)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Task{}, err
	}
	defer tx.Rollback()
	task, _, err := artifactTaskTx(ctx, tx, actor, key)
	if err != nil {
		return Task{}, err
	}
	if task.Status == StatusDone || task.Status == StatusCancelled {
		return Task{}, newError(http.StatusConflict, "workflow_closed", "task "+task.Key+" is closed")
	}
	if err := cancelWorkflowTaskTx(ctx, tx, actor, task, s.now()); err != nil {
		return Task{}, err
	}
	cancelled, err := taskByID(ctx, tx, task.ID)
	if err != nil {
		return Task{}, err
	}
	if err := tx.Commit(); err != nil {
		return Task{}, err
	}
	s.runEagerCloses(ctx, eager)
	s.signal()
	cancelled.Access = "write"
	return cancelled, nil
}

// cancelWorkflowTaskTx closes an open workflow task as cancelled: it stops the
// scripts of its visit, closes the visit, and resolves its waits.
func cancelWorkflowTaskTx(ctx context.Context, tx *sql.Tx, actor Actor, task Task, now string) error {
	if err := guardRevisionTx(ctx, tx, task); err != nil {
		return err
	}
	if err := stopVisitScriptsTx(ctx, tx, task, "task cancelled by "+actor.Principal, now); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE task_status_visits SET left_at = ?, outcome = '', message = 'cancelled'
		WHERE task_id = ? AND left_at = ''`, now, task.ID); err != nil {
		return err
	}
	// The current assignee is the holder whose questions the cancel makes moot.
	if err := resolveWorkflowWaitsTx(ctx, tx, task, task.Assignee, now); err != nil {
		return err
	}
	// The workflow status stays as the record of where the task stopped.
	previousCategory := task.Status
	task.Status, task.CompletedAt, task.WorkflowPausedReason = StatusCancelled, now, ""
	if _, err := saveTaskStateTx(ctx, tx, &task, previousCategory, now, false); err != nil {
		return err
	}
	_, err := appendEventTx(ctx, tx, task, "workflow.cancelled", actor, map[string]any{
		"status": task.WorkflowStatus, "actor": actor.Principal,
	}, now)
	return err
}

// requireWorkflowOperator admits the customer and the operator, who act as the
// customer; agents cannot override a workflow.
func (c *core) requireWorkflowOperator(actor Actor) (Actor, error) {
	if err := validateActor(actor); err != nil {
		return Actor{}, err
	}
	if !actor.IsCustomer {
		return Actor{}, newError(http.StatusForbidden, "forbidden", "only the customer can override a workflow")
	}
	return actor, nil
}

// requireOpenWorkflow refuses a closed or paused workflow task.
func requireOpenWorkflow(task Task) error {
	if task.Status == StatusDone || task.Status == StatusCancelled {
		return newError(http.StatusConflict, "workflow_closed", "task "+task.Key+" is closed")
	}
	if task.WorkflowPausedReason != "" {
		return newError(http.StatusConflict, "workflow_paused",
			"task "+task.Key+" is paused and waits for the customer: "+task.WorkflowPausedReason)
	}
	return nil
}

// ownsStatusTx reports whether the actor owns the task's current status: the
// holder of a pool status, the customer of a customer status, and nobody for a
// script or terminal status. The customer keeps a customer status that a pool
// owns in its place.
func ownsStatusTx(ctx context.Context, q queryer, task Task, manifest workflowimage.Manifest, status workflowfile.Status, actor Actor) (bool, error) {
	if status.Terminal {
		return false, nil
	}
	switch status.Owner.Kind {
	case workflowfile.OwnerPool:
		if task.workflowOwnerPool != "" && actor.IsCustomer {
			return true, nil
		}
		return holdsPoolStatusTx(ctx, q, task, manifest, actor)
	case workflowfile.OwnerCustomer:
		return actor.IsCustomer, nil
	default:
		return false, nil
	}
}

func statusTransition(status workflowfile.Status, outcome string) (workflowfile.Transition, bool) {
	for _, transition := range status.Transitions {
		if transition.On == outcome {
			return transition, true
		}
	}
	return workflowfile.Transition{}, false
}

// missingArtifacts lists the artifacts a transition requires that have no
// value, sorted by name.
func missingArtifacts(transition workflowfile.Transition, present map[string]bool) []string {
	var missing []string
	for _, name := range transition.Requires {
		if !present[name] {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	return missing
}

// artifactNames is the set of names in artifacts.
func artifactNames(artifacts []Artifact) map[string]bool {
	names := make(map[string]bool, len(artifacts))
	for _, artifact := range artifacts {
		names[artifact.Name] = true
	}
	return names
}

// guardRevisionTx confirms the task row still has the revision the caller
// read. Where the task was read in the same transaction it cannot fail; it is
// defence for a caller that reads the task outside the transaction.
func guardRevisionTx(ctx context.Context, tx *sql.Tx, task Task) error {
	result, err := tx.ExecContext(ctx, `UPDATE tasks SET revision = revision WHERE id = ? AND revision = ?`,
		task.ID, task.Revision)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return newError(http.StatusConflict, "revision_conflict", "task was changed by another actor")
	}
	return nil
}

// cancelPendingRequestTx closes the task's pending transition request, if any,
// as cancelled.
func cancelPendingRequestTx(ctx context.Context, tx *sql.Tx, task Task, why, now string) error {
	_, err := tx.ExecContext(ctx, `
		UPDATE task_transition_requests SET state = 'cancelled', result_message = ?, finished_at = ?
		WHERE task_id = ? AND state = 'pending'`, why, now, task.ID)
	return err
}
