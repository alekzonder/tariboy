package tasks

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/workflowimage"
	"github.com/alekzonder/tariboy/internal/workflowproto/workflowfile"
)

// IterationEnd describes one finished iteration of an agent.
type IterationEnd struct {
	SourceSeq   int64               // sequence of the original iteration.finished event
	Recipient   *modproto.AgentView // nil when the projection could not be read
	Agent       string
	IterationID string
	GoalTaskKey string // the Goal the iteration ran with; "" when none
	StartedAt   time.Time
	FinishedAt  time.Time
	// HarnessError is set when the harness could not run or died before it
	// worked: the iteration showed its letters but handled none of them.
	HarnessError bool
}

// pauseAtLimitTx pauses the task with reason when the visit's counter for
// that reason reached its limit in the visit's status. A limit of 0 or less
// never pauses. detail is untrusted text for the pause comment.
func (s *WorkflowEngine) pauseAtLimitTx(ctx context.Context, tx *sql.Tx, task *Task, manifest workflowimage.Manifest, visitID int64, reason, detail string) error {
	var statusID string
	var idle, rejected, failures int
	if err := tx.QueryRowContext(ctx, `
		SELECT status_id, idle_iterations, rejected_requests, script_failures FROM task_status_visits WHERE id = ?`,
		visitID).Scan(&statusID, &idle, &rejected, &failures); err != nil {
		return err
	}
	limits := manifest.Definition.StatusLimits(statusID)
	var count, limit int
	switch reason {
	case PauseIdleIterations:
		count, limit = idle, limits.IdleIterations
	case PauseRejectedRequests:
		count, limit = rejected, limits.RejectedRequests
	case PauseScriptFailures:
		count, limit = failures, limits.ScriptFailures
	default:
		return fmt.Errorf("pause reason %q has no counter", reason)
	}
	if limit <= 0 || count < limit {
		return nil
	}
	return s.pauseTx(ctx, tx, task, manifest, reason, detail)
}

// staleNoticeKinds are the task letters that only announce work: an
// iteration that worked the task saw it, so they wake nobody afterwards.
var staleNoticeKinds = []string{"task.goal", "task.assigned", "task.answered"}

// closeIterationNoticesTx closes notices about the Goal task to the agent that were
// created up to the end of an iteration that ran with key as its Goal, and
// drops such notifications not sent yet. A later wake comes from the Goal
// reconciler only when the task still needs the agent. After a harness error
// it closes only the Goal letters: the reconciler sends the Goal again, and
// the other notices wait for an iteration that can handle them.
//
// The close is a call to the core made before the transaction, so the Goal
// reconciler, which runs next, sees the Goal letter closed. When the call
// fails, the transaction keeps the same close as an intent for the
// notification worker, and the call's error is returned as closeErr; err is
// a failure to record the intent or the rest of the transaction.
func (s *WorkflowEngine) closeIterationNoticesTx(ctx context.Context, end IterationEnd) (closeErr, err error) {
	req, err := IterationClose(end)
	if err != nil || req.To == "" {
		return nil, err
	}
	// A zero count says nothing about who owns unpublished notices.
	view := end.Recipient
	suppress := !end.HarnessError && view != nil && view.Name == strings.TrimSpace(end.Agent) && end.SourceSeq > view.EventAfter
	var ownerErr error
	if suppress && s.poolRefs != nil {
		var captured context.Context
		captured, ownerErr = CaptureGoalGeneration(ctx, s.read)
		if ownerErr == nil {
			ctx = captured
		} else {
			suppress = false
		}
	}
	// Recovery commits the same sequenced intent and local suppression
	// without touching the core until the publisher's first admitted pass.
	var callErr error
	admitted, blocked := s.readiness.Admit(ctx)
	if blocked == nil {
		callCtx, cancel := MailContext(admitted)
		_, callErr = s.mailroom().CloseMail(callCtx, req)
		cancel()
	}
	queue := blocked != nil || callErr != nil
	if callErr != nil {
		closeErr = fmt.Errorf("close the notices of iteration %s: %w", end.IterationID, callErr)
	}
	if !queue && !suppress {
		return nil, ownerErr
	}
	err = s.commitIterationNotices(ctx, end, req, suppress, queue)
	if err != nil && queue && suppress && s.poolRefs != nil {
		// Suppression rolled back. Retain the sequenced close independently,
		// and return the original failure so the event is retried.
		err = errors.Join(err, s.commitIterationNotices(ctx, end, req, false, true))
	}
	return closeErr, errors.Join(ownerErr, err)
}

// Commit the close intent and suppression together before waking the publisher.
func (s *WorkflowEngine) commitIterationNotices(ctx context.Context, end IterationEnd, req modproto.MailCloseRequest, suppress, queue bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if suppress && s.poolRefs != nil {
		// A later config event can still be queued behind this finish.
		// Only a confirmed superseded lifetime may skip suppression silently.
		_, err = s.poolRefs.ownerRevision(ctx, tx, *end.Recipient)
		if errors.Is(err, ErrGoalLifetimeChanged) {
			suppress = false
		} else if err != nil {
			return err
		}
	}
	if queue {
		if err := s.enqueueIterationCloseTx(ctx, tx, req); err != nil {
			return err
		}
	}
	if suppress {
		if _, err := tx.ExecContext(ctx, `
			UPDATE task_notification_outbox SET published_at = ?, last_error = 'seen by the iteration before delivery'
			WHERE published_at = '' AND channel = ? AND message_type IN ('task.assigned', 'task.answered')
			AND json_extract(data, '$.task_key') = ?
			AND event_sequence IN (SELECT sequence FROM task_events WHERE created_at <= ?)`,
			modkit.FormatTime(s.clock()), req.To, req.Data["task_key"], modkit.FormatTime(end.FinishedAt)); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if queue {
		s.signalOutbox()
	}
	return nil
}

// A private retry of the same end must retain a pending close's backoff.
// The serialized request includes the original source sequence.
func (s *WorkflowEngine) enqueueIterationCloseTx(ctx context.Context, tx *sql.Tx, req modproto.MailCloseRequest) error {
	if s.poolRefs == nil {
		return enqueueMailCloseTx(ctx, tx, req, s.now())
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return err
	}
	now := s.now()
	_, err = tx.ExecContext(ctx, `
		INSERT INTO task_mail_close_outbox(request,created_at,next_attempt_at)
		SELECT ?1,?2,?2 WHERE NOT EXISTS (SELECT 1 FROM task_mail_close_outbox WHERE request=?1)`, string(raw), now)
	return err
}

// staleLettersLimit is the largest page of letters the core returns
// (modproto.MailLettersQuery.Limit).
const staleLettersLimit = 500

// mailStartWait bounds retries when the core is unreachable before the
// first successful read. mailStartPoll is the pause between tries.
const (
	mailStartWait = 5 * time.Second
	mailStartPoll = 100 * time.Millisecond
)

// staleNoticeSQL selects, from the candidate notices (id, kind, task key) of
// recipient (the last two arguments), those about tasks that are not the
// recipient's work: the task of the key, or of the old key an alias names, is
// done or cancelled, is assigned to someone else, or is a workflow task that
// no pool owns or that is paused. A task.answered is chosen only when the
// recipient is the assignee.
const staleNoticeSQL = `
	SELECT c.id FROM candidate c
	WHERE EXISTS (SELECT 1 FROM tasks t
		WHERE (t.task_key = c.task_key
			OR t.id = (SELECT task_id FROM task_key_aliases WHERE old_key = c.task_key))
		AND (c.kind <> 'task.answered' OR t.assignee = ?)
		AND (t.status IN ('done', 'cancelled') OR t.assignee <> ?
			OR (t.workflow_digest IS NOT NULL AND (t.workflow_owner_kind <> 'pool' OR t.workflow_paused_reason <> ''))))`

// CloseStaleTaskLetters closes the agent's open notices about tasks that are
// not its work now: closed, assigned to someone else, paused, or in a
// workflow status a pool does not own. It returns how many it closed. A
// task.question stays open: the agent still answers it on the task. A
// task.answered closes only for the assignee: an agent that asked on a task it
// does not work, such as its customer, still needs the answer. The letters
// are read from the core, decided on the task tables, and closed with one
// call; no database handle is held across a call. An error for which
// MailUnreachable is true means the core is not listening.
//
// The core returns at most staleLettersLimit letters a read and has no
// cursor, and an agent's open inbox cap (messages_max_queue) has no upper
// bound. When the oldest page is full, the newest page is read too, so at
// most twice staleLettersLimit notices are decided in one call; notices
// between the two pages wait for a later call, which reads again once the
// closed ones have left the open inbox.
func (s *Service) CloseStaleTaskLetters(ctx context.Context, agentName string) (int, error) {
	recipient := "agent:" + strings.TrimSpace(agentName)
	room := s.mailroom()
	letters, err := s.openNotices(ctx, room, recipient)
	if err != nil {
		return 0, fmt.Errorf("close stale task letters of %s: %w", agentName, err)
	}
	candidates := make([]StaleCandidate, 0, len(letters))
	for _, l := range letters {
		// A letter whose data has no string task_key is about no task.
		if key, ok := l.Data["task_key"].(string); ok {
			candidates = append(candidates, StaleCandidate{ID: l.ID, Kind: l.Kind, TaskKey: key})
		}
	}
	ids, err := s.staleLetterIDs(ctx, recipient, candidates)
	if err != nil {
		return 0, fmt.Errorf("close stale task letters of %s: %w", agentName, err)
	}
	if len(ids) == 0 {
		return 0, nil
	}
	n, err := closeStaleLetters(ctx, room, ids)
	if err != nil {
		return 0, fmt.Errorf("close stale task letters of %s: %w", agentName, err)
	}
	return n, nil
}

// StaleCandidate is a letter of an agent a caller already has, as
// CloseStaleAmong decides it: its id, kind and data.task_key.
type StaleCandidate struct{ ID, Kind, TaskKey string }

// CloseStaleAmong applies the stale-notice rule of CloseStaleTaskLetters to
// letters the caller already has and closes the stale ones with one call to
// the core. It returns the ids it closed; when the close fails it returns no
// ids and the error, for which MailUnreachable is true when the core is not
// listening. The task tables are read before the call; no database handle is
// held across it.
func (s *Service) CloseStaleAmong(ctx context.Context, agent string, letters []StaleCandidate) ([]string, error) {
	recipient := "agent:" + strings.TrimSpace(agent)
	ids, err := s.staleLetterIDs(ctx, recipient, letters)
	if err != nil {
		return nil, fmt.Errorf("close stale task letters of %s: %w", agent, err)
	}
	if len(ids) == 0 {
		return nil, nil
	}
	if _, err := closeStaleLetters(ctx, s.mailroom(), ids); err != nil {
		return nil, fmt.Errorf("close stale task letters of %s: %w", agent, err)
	}
	return ids, nil
}

// closeStaleLetters closes the stale notices ids with one call to the core.
func closeStaleLetters(ctx context.Context, room Mailroom, ids []string) (int, error) {
	closeCtx, cancel := MailContext(ctx)
	defer cancel()
	return room.CloseMail(closeCtx, modproto.MailCloseRequest{IDs: ids, Note: "task-not-assigned-work"})
}

// openNotices reads recipient's open notices: the oldest page and, when it is
// full, the newest page too.
func (s *Service) openNotices(ctx context.Context, room Mailroom, recipient string) ([]modproto.Letter, error) {
	q := modproto.MailLettersQuery{To: recipient, Kinds: staleNoticeKinds, State: "open", Limit: staleLettersLimit}
	letters, err := s.readLetters(ctx, room, q)
	if err != nil || len(letters) < staleLettersLimit {
		return letters, err
	}
	q.Newest = true
	newest, err := s.readLetters(ctx, room, q)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(letters))
	for _, l := range letters {
		seen[l.ID] = true
	}
	for _, l := range newest {
		if !seen[l.ID] {
			letters = append(letters, l)
		}
	}
	return letters, nil
}

// readLetters reads letters through room. Until a read first succeeds, a
// read that finds the core unreachable is tried again for up to
// mailStartWait; after that, or with no Mailroom set, it is not.
func (s *Service) readLetters(ctx context.Context, room Mailroom, q modproto.MailLettersQuery) ([]modproto.Letter, error) {
	deadline := time.Now().Add(s.mailStartWait)
	for {
		callCtx, cancel := MailContext(ctx)
		letters, err := room.Letters(callCtx, q)
		cancel()
		if err == nil {
			s.mailAnswered.Store(true)
			return letters, nil
		}
		if s.mail == nil || s.mailAnswered.Load() || !MailUnreachable(err) || time.Now().Add(mailStartPoll).After(deadline) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(mailStartPoll):
		}
	}
}

// staleLetterIDs returns the ids of the letters to recipient staleNoticeSQL
// chooses. A letter of a kind outside staleNoticeKinds is never chosen.
func (s *Service) staleLetterIDs(ctx context.Context, recipient string, letters []StaleCandidate) ([]string, error) {
	values := make([]string, 0, len(letters))
	args := make([]any, 0, 3*len(letters)+2)
	for _, l := range letters {
		if !slices.Contains(staleNoticeKinds, l.Kind) {
			continue
		}
		values = append(values, "(?, ?, ?)")
		args = append(args, l.ID, l.Kind, l.TaskKey)
	}
	if len(values) == 0 {
		return nil, nil
	}
	args = append(args, recipient, recipient)
	rows, err := s.db.QueryContext(ctx, `WITH candidate(id, kind, task_key) AS (VALUES `+
		strings.Join(values, ", ")+`)`+staleNoticeSQL, args...)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return ids, rows.Err()
}

// Only a remote failure with a durable intent is safe to advance past.
type deferredIterationClose struct{ error }

func (e deferredIterationClose) Unwrap() error { return e.error }

// IterationCloseDeferred reports whether only the remote close remains pending.
func IterationCloseDeferred(err error) bool {
	_, ok := err.(deferredIterationClose)
	return ok
}

// RecordIterationEnd closes the agent's notices about its Goal task that the
// iteration already covered. It counts the iteration as idle for that task when the
// agent is the holder of a pool status it already held when the iteration
// started, the status did not change, and the agent made no transition
// request during the iteration. It pauses the task at the limit.
func (s *WorkflowEngine) RecordIterationEnd(ctx context.Context, end IterationEnd) error {
	key := strings.TrimSpace(end.GoalTaskKey)
	if key == "" || strings.TrimSpace(end.Agent) == "" {
		return nil
	}
	// A failed close of the notices is left to its intent: the iteration
	// still counts, and the close error is returned with the result.
	closeErr, err := s.closeIterationNoticesTx(ctx, end)
	if s.poolRefs == nil {
		if err != nil {
			return errors.Join(closeErr, err)
		}
		if end.HarnessError {
			return closeErr
		}
		return errors.Join(closeErr, s.countIdleIteration(ctx, end, key))
	}
	// A failed private owner check holds progress but never loses accounting.
	if !end.HarnessError {
		err = errors.Join(err, s.countIdleIteration(ctx, end, key))
	}
	if err == nil && closeErr != nil {
		return deferredIterationClose{closeErr}
	}
	return errors.Join(closeErr, err)
}

// countIdleIteration counts an iteration that ended without a transition
// request on the visit of the task key it worked, and pauses the task at the
// limit.
func (s *WorkflowEngine) countIdleIteration(ctx context.Context, end IterationEnd, key string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	task, err := taskByKey(ctx, tx, key)
	if ErrorCode(err) == "not_found" {
		return nil
	}
	if err != nil {
		return err
	}
	if !iterationEndTaskCounts(task, end.Agent) {
		return nil
	}
	manifest, err := loadManifestTx(ctx, tx, task.WorkflowDigest)
	if err != nil {
		return err
	}
	status, ok := taskStatus(manifest, task)
	if !ok || status.Terminal || status.Owner.Kind != workflowfile.OwnerPool {
		return nil
	}
	var holds bool
	if err := tx.QueryRowContext(ctx, `
		SELECT EXISTS(SELECT 1 FROM task_workflow_holders WHERE task_id = ? AND pool = ? AND agent = ? AND released = 0)`,
		task.ID, status.Owner.Pool, strings.TrimPrefix(task.Assignee, "agent:")).Scan(&holds); err != nil {
		return err
	}
	if !holds {
		return nil
	}
	visitID, idle, inVisit, err := iterationEndVisitTx(ctx, tx, task, end)
	if err != nil || !inVisit {
		return err
	}
	requested, err := requestedDuringTx(ctx, tx, visitID, end.StartedAt, end.FinishedAt)
	if err != nil || requested {
		return err
	}
	asked, err := askedCustomerDuringTx(ctx, tx, task, end.StartedAt, end.FinishedAt)
	if err != nil || asked {
		return err
	}
	// The visit keeps the id of the iteration it counted last: the same end
	// recorded again counts nothing more and pauses nothing. An end without an
	// id cannot be told from another and counts as before.
	res, err := tx.ExecContext(ctx, `
		UPDATE task_status_visits SET idle_iterations = idle_iterations + 1, idle_last_iteration = ?
		WHERE id = ? AND (? = '' OR idle_last_iteration <> ?)`, end.IterationID, visitID, end.IterationID, end.IterationID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	idle++
	if err := s.pauseAtLimitTx(ctx, tx, &task, manifest, visitID, PauseIdleIterations,
		fmt.Sprintf("%d iterations in a row ended without a transition request.", idle)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if task.WorkflowPausedReason != "" {
		s.signal()
	}
	return nil
}

// iterationEndTaskCounts reports whether an iteration of agent can count as
// idle for task: an open workflow task assigned to the agent that is neither
// paused nor waiting on its customer.
func iterationEndTaskCounts(task Task, agent string) bool {
	// In a pool status an unpaused task waits on its customer only while the
	// holder's own question is open: waiting for the answer is not idleness.
	return !(task.WorkflowDigest == "" || task.Status == StatusDone || task.Status == StatusCancelled ||
		task.Status == StatusWaitCustomer || task.WorkflowPausedReason != "" || task.Assignee != agentPrincipal(agent))
}

// iterationEndVisitTx returns the task's current visit and its idle count,
// and whether the iteration started within that visit and after its last
// resume.
func iterationEndVisitTx(ctx context.Context, tx *sql.Tx, task Task, end IterationEnd) (int64, int, bool, error) {
	var visitID int64
	var enteredAt, resumedAt string
	var idle int
	if err := tx.QueryRowContext(ctx, `
		SELECT id, entered_at, resumed_at, idle_iterations FROM task_status_visits WHERE task_id = ? AND left_at = ''`,
		task.ID).Scan(&visitID, &enteredAt, &resumedAt, &idle); err != nil {
		return 0, 0, false, err
	}
	entered, err := modkit.ParseStoredTime(enteredAt)
	if err != nil {
		return 0, 0, false, fmt.Errorf("visit %d entered_at: %w", visitID, err)
	}
	if entered.After(end.StartedAt) {
		return 0, 0, false, nil
	}
	// An iteration that started while the task was paused belongs to the
	// pause, not to the resumed visit.
	if resumedAt != "" {
		resumed, err := modkit.ParseStoredTime(resumedAt)
		if err != nil {
			return 0, 0, false, fmt.Errorf("visit %d resumed_at: %w", visitID, err)
		}
		if end.StartedAt.Before(resumed) {
			return 0, 0, false, nil
		}
	}
	return visitID, idle, true, nil
}

// requestedDuringTx reports whether a transition request of the visit kept
// the iteration from start to finish (both included) busy: a request was made
// during it, was still pending at its finish, or was cancelled or applied
// during it. Stored times are canonical UTC text, so they compare in time
// order as strings.
func requestedDuringTx(ctx context.Context, tx *sql.Tx, visitID int64, start, finish time.Time) (bool, error) {
	from, to := modkit.FormatTime(start), modkit.FormatTime(finish)
	var busy bool
	err := tx.QueryRowContext(ctx, `
		SELECT EXISTS(SELECT 1 FROM task_transition_requests
		WHERE visit_id = ? AND created_at <= ? AND (created_at >= ? OR state = 'pending' OR finished_at > ?
			OR (state IN ('cancelled', 'applied') AND finished_at >= ?)))`,
		visitID, to, from, to, from).Scan(&busy)
	return busy, err
}

// askedCustomerDuringTx reports whether the task's assignee asked the
// customer a question, or had such a question answered, from start to finish,
// both included.
func askedCustomerDuringTx(ctx context.Context, tx *sql.Tx, task Task, start, finish time.Time) (bool, error) {
	from, to := modkit.FormatTime(start), modkit.FormatTime(finish)
	var asked bool
	err := tx.QueryRowContext(ctx, `
		SELECT EXISTS(SELECT 1 FROM task_waiting_for
		WHERE expected_principal = ? AND task_id = ? AND requesting_principal = ?
		  AND ((requested_at >= ? AND requested_at <= ?) OR (resolved_at >= ? AND resolved_at <= ?)))`,
		task.Customer, task.ID, task.Assignee, from, to, from, to).Scan(&asked)
	return asked, err
}

// holderUnavailableText says why agent cannot work on pool work, for the
// pause comment.
func holderUnavailableText(name, pool, cause string) string {
	switch cause {
	case causeDeleted:
		return "agent " + name + " no longer exists"
	case causeDisabled:
		return "agent " + name + " is disabled"
	case causeBare:
		return "agent " + name + " uses the bare image and runs no iterations"
	case causeHalted:
		return "agent " + name + " is halted"
	case causeLeftPool:
		return "agent " + name + " is no longer a member of pool " + pool
	default:
		return "agent " + name + " cannot work (" + cause + ")"
	}
}

// CheckHolders records since when each holder of an active pool status cannot
// work and pauses tasks whose holder has been unavailable for the grace.
// Only the tasks unavailableHolderTasks selects get a transaction of their own.
func (s *WorkflowEngine) CheckHolders(ctx context.Context, now time.Time) (int, error) {
	snap, err := s.snapshot(ctx)
	if err != nil {
		return 0, err
	}
	members, err := poolMembershipAll(ctx, s.db)
	if err != nil {
		return 0, err
	}
	ids, err := s.unavailableHolderTasks(ctx, snap, members)
	if err != nil {
		return 0, err
	}
	paused := 0
	for _, id := range ids {
		if ctx.Err() != nil {
			break
		}
		ok, err := s.checkHolder(ctx, snap, id, now)
		if errors.Is(err, errWorkflowGoalChanged) {
			fresh, loadErr := s.snapshot(snap.admission.Bind(snap.ownerGeneration.Bind(ctx)))
			if loadErr != nil {
				err = loadErr
			} else {
				snap = fresh
				ok, err = s.checkHolder(ctx, snap, id, now)
			}
		}
		if err != nil {
			if ctx.Err() == nil && s.firstHolderFailure(id, err) {
				s.logger().Warn("check workflow holder", "task_id", id, "err", err)
			}
			continue
		}
		s.forgetHolderFailure(id)
		if ok {
			paused++
		}
	}
	if paused > 0 {
		s.signal()
	}
	return paused, ctx.Err()
}

// unavailableHolderTasks selects the candidate Tasks rows — the open
// unpaused workflow tasks whose agent assignee has an unreleased holder row —
// and keeps those whose holder either cannot work by unavailableCause or is
// marked unavailable_since: the only tasks checkHolder may change. A task
// whose holder can work and carries no mark is left alone.
func (s *WorkflowEngine) unavailableHolderTasks(ctx context.Context, snap AgentSnapshot, members poolMembership) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT t.id, t.queue_prefix, h.pool, h.agent, h.unavailable_since FROM tasks t
		JOIN task_workflow_holders h ON h.task_id = t.id AND t.assignee = 'agent:' || h.agent AND h.released = 0
		WHERE t.workflow_digest IS NOT NULL AND t.status NOT IN ('done', 'cancelled')
		  AND t.workflow_paused_reason = '' AND t.assignee LIKE 'agent:%'
		ORDER BY t.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	seen := map[int64]bool{}
	for rows.Next() {
		var id int64
		var key poolKey
		var name, since string
		if err := rows.Scan(&id, &key.Queue, &key.Name, &name, &since); err != nil {
			return nil, err
		}
		if seen[id] {
			continue
		}
		if since != "" || unavailableCause(snap, members, key, name) != "" {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids, rows.Err()
}

// manifestLoadError is a holder check that could not load the task's
// workflow manifest; it repeats on every pass until the image is fixed.
type manifestLoadError struct{ err error }

func (e manifestLoadError) Error() string { return "load workflow manifest: " + e.err.Error() }
func (e manifestLoadError) Unwrap() error { return e.err }

// firstHolderFailure reports whether err of the holder check of task id
// should be logged: a manifest that cannot be loaded is logged once per task
// and error text, every other error every time.
func (s *WorkflowEngine) firstHolderFailure(id int64, err error) bool {
	var load manifestLoadError
	if !errors.As(err, &load) {
		return true
	}
	s.holderFailuresMu.Lock()
	defer s.holderFailuresMu.Unlock()
	if s.holderFailures == nil {
		s.holderFailures = map[int64]string{}
	}
	if s.holderFailures[id] == err.Error() {
		return false
	}
	s.holderFailures[id] = err.Error()
	return true
}

// forgetHolderFailure clears the logged manifest failure of task id after a
// check that loaded its manifest.
func (s *WorkflowEngine) forgetHolderFailure(id int64) {
	s.holderFailuresMu.Lock()
	defer s.holderFailuresMu.Unlock()
	delete(s.holderFailures, id)
}

func (s *WorkflowEngine) holderUnavailableCauseTx(ctx context.Context, tx *sql.Tx, snap AgentSnapshot, pool poolKey, name string) (string, error) {
	members, err := poolMembershipTx(ctx, tx, pool.Queue, pool.Name)
	if err != nil {
		return "", err
	}
	// A holder that left this pool can still be paused for that reason.
	if members[pool][name] {
		if err := s.checkPoolIdentityTx(ctx, tx, snap, name); err != nil {
			return "", err
		}
	}
	return unavailableCause(snap, members, pool, name), nil
}

// checkHolder checks the holder of one task in its own transaction and
// reports whether it paused the task.
func (s *WorkflowEngine) checkHolder(ctx context.Context, snap AgentSnapshot, id int64, now time.Time) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	task, err := taskByID(ctx, tx, id)
	if err != nil {
		return false, err
	}
	name, isAgent := strings.CutPrefix(task.Assignee, "agent:")
	if task.WorkflowDigest == "" || task.Status == StatusDone || task.Status == StatusCancelled ||
		task.WorkflowPausedReason != "" || !isAgent {
		return false, nil
	}
	manifest, err := loadManifestTx(ctx, tx, task.WorkflowDigest)
	if err != nil {
		if ctx.Err() != nil {
			return false, err
		}
		return false, manifestLoadError{err}
	}
	status, ok := taskStatus(manifest, task)
	if !ok || status.Terminal || status.Owner.Kind != workflowfile.OwnerPool {
		return false, nil
	}
	var since string
	err = tx.QueryRowContext(ctx, `
		SELECT h.unavailable_since FROM task_workflow_holders h
		WHERE h.task_id = ? AND h.pool = ? AND h.agent = ? AND h.released = 0`,
		task.ID, status.Owner.Pool, name).Scan(&since)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	pool := poolKey{Queue: task.Queue, Name: status.Owner.Pool}
	cause, err := s.holderUnavailableCauseTx(ctx, tx, snap, pool, name)
	if err != nil {
		return false, rollbackGoalChange(ctx, tx, err)
	}
	const setSince = `UPDATE task_workflow_holders SET unavailable_since = ? WHERE task_id = ? AND pool = ?`
	if cause == "" {
		if since == "" {
			return false, nil
		}
		if _, err := tx.ExecContext(ctx, setSince, "", task.ID, status.Owner.Pool); err != nil {
			return false, err
		}
		return false, tx.Commit()
	}
	start := now
	if since == "" {
		since = modkit.FormatTime(now)
		if _, err := tx.ExecContext(ctx, setSince, since, task.ID, status.Owner.Pool); err != nil {
			return false, err
		}
	} else if start, err = modkit.ParseStoredTime(since); err != nil {
		return false, fmt.Errorf("holder unavailable_since: %w", err)
	}
	if now.Sub(start) >= manifest.Definition.StatusLimits(status.ID).UnavailableGrace {
		detail := holderUnavailableText(name, status.Owner.Pool, cause) + " since " + since + "."
		if err := s.pauseTx(ctx, tx, &task, manifest, PauseHolderUnavailable, detail); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return task.WorkflowPausedReason != "", nil
}
