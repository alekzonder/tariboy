package tasks

import (
	"context"
	"database/sql"
	"errors"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/workflowproto/workflowfile"
)

// Why a pool member cannot work, exactly as unavailableCause returns them.
const (
	causeDeleted  = "deleted"
	causeDisabled = "disabled"
	causeBare     = "bare"
	causeHalted   = "halted"
	causeLeftPool = "left_pool"
)

// poolKey identifies one agent pool of one queue.
type poolKey struct{ Queue, Name string }

// poolMembership is the current members of pools, from the Tasks pool
// tables: pool -> agent name -> member.
type poolMembership map[poolKey]map[string]bool

// unavailableCause is the one reading of whether an agent can work on pool
// work, decided purely from a snapshot and the pool membership: it yields ""
// when it can, or one of the cause constants. A missing agent view wins
// deleted before all other causes; then come disabled, any halt, bare and
// missing current membership, in the priority the old agents SQL CASE used.
// The halt test is Halted (policy or idle), never PolicyHalted: an idle stop
// also keeps the agent from working, and an ordinary status line is no halt.
// The terminal-only bare image runs no iterations. Goal settings and the
// current Goal are not part of it; they are eligibility, not availability.
func unavailableCause(snap AgentSnapshot, members poolMembership, pool poolKey, name string) string {
	view, ok := snap.View(name)
	switch {
	case !ok:
		return causeDeleted
	case !view.Enabled:
		return causeDisabled
	case view.Halted:
		return causeHalted
	case view.Image == "bare:latest":
		return causeBare
	case !members[pool][name]:
		return causeLeftPool
	default:
		return ""
	}
}

// poolMembershipTx reads the members of one pool from the Tasks tables in tx.
func poolMembershipTx(ctx context.Context, tx *sql.Tx, queue, pool string) (poolMembership, error) {
	key := poolKey{Queue: queue, Name: pool}
	members := poolMembership{key: {}}
	rows, err := tx.QueryContext(ctx, `
		SELECT m.agent FROM task_agent_pools p
		JOIN task_agent_pool_members m ON m.pool_id = p.id
		WHERE p.queue_prefix = ? AND p.name = ?`, queue, pool)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		members[key][name] = true
	}
	return members, rows.Err()
}

// poolMembershipAll reads the members of every pool from the Tasks tables
// through q, for one pass that checks holders of many pools.
func poolMembershipAll(ctx context.Context, q queryer) (poolMembership, error) {
	members := poolMembership{}
	rows, err := q.QueryContext(ctx, `
		SELECT p.queue_prefix, p.name, m.agent FROM task_agent_pools p
		JOIN task_agent_pool_members m ON m.pool_id = p.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var key poolKey
		var name string
		if err := rows.Scan(&key.Queue, &key.Name, &name); err != nil {
			return nil, err
		}
		if members[key] == nil {
			members[key] = map[string]bool{}
		}
		members[key][name] = true
	}
	return members, rows.Err()
}

// Why pickHolderTx chose its agent, as the workflow.dispatched event names it.
const (
	dispatchSticky         = "sticky"
	dispatchPreviousHolder = "previous_holder"
	dispatchFreeMember     = "free_member"
)

// holderPick is the result of pickHolderTx. Agent is "" when nobody was chosen.
type holderPick struct {
	Agent               string
	Reason              string // dispatchSticky, dispatchPreviousHolder, or dispatchFreeMember
	PreviousHolder      string // the pool's previous holder: a member, not released; or ""
	HolderFree          bool   // the chosen agent is a free member
	FreeMemberAvailable bool   // a free member other than the chosen agent exists
}

// pickHolderTx chooses the agent for a task entering or waiting in a status
// owned by pool. A member is free when it can work, has Goal enabled, has no
// current Goal other than this task, has no other assigned task that Goal
// could select, and is not in busy. The pool's previous holder, while it is
// still a member and not released, wins when sticky is set, whatever it is
// doing, and otherwise only when it is free. Without it the first free member
// wins: ties go to the member dispatched least recently in this queue, then to
// pool order. A released holder is neither sticky nor free for this task and
// pool until another agent replaces its row or an operator move clears it.
// Agent is "" when nobody is chosen; a later DispatchPending pass applies the
// same rule again.
func (s *WorkflowEngine) pickHolderTx(ctx context.Context, tx *sql.Tx, snap AgentSnapshot, task Task, pool string, sticky bool, busy map[string]bool) (holderPick, error) {
	var pick holderPick
	err := tx.QueryRowContext(ctx, `
		SELECT h.agent FROM task_workflow_holders h
		JOIN task_agent_pools p ON p.queue_prefix = ? AND p.name = h.pool
		JOIN task_agent_pool_members m ON m.pool_id = p.id AND m.agent = h.agent
		WHERE h.task_id = ? AND h.pool = ? AND h.released = 0`, task.Queue, task.ID, pool).Scan(&pick.PreviousHolder)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return holderPick{}, err
	}
	// Recalculate eligibility for this pool in the writer, including members
	// that were busy when the pass began. Never mutate the pass's snapshot.
	if s.poolRefs != nil {
		snap.goals = map[string]string{}
	}
	free, err := s.freeMembersTx(ctx, tx, snap, task, pool, busy)
	if err != nil {
		return holderPick{}, err
	}
	isFree := func(name string) bool {
		for _, f := range free {
			if f == name {
				return true
			}
		}
		return false
	}
	switch {
	case pick.PreviousHolder != "" && sticky:
		pick.Agent, pick.Reason = pick.PreviousHolder, dispatchSticky
	case pick.PreviousHolder != "" && isFree(pick.PreviousHolder):
		pick.Agent, pick.Reason = pick.PreviousHolder, dispatchPreviousHolder
	case len(free) > 0:
		pick.Agent, pick.Reason = free[0], dispatchFreeMember
	}
	pick.HolderFree = pick.Agent != "" && isFree(pick.Agent)
	for _, f := range free {
		if f != pick.Agent {
			pick.FreeMemberAvailable = true
		}
	}
	if pick.Agent != "" {
		if err := s.checkPoolIdentityTx(ctx, tx, snap, pick.Agent); err != nil {
			return holderPick{}, err
		}
	}
	return pick, nil
}

// freeMembersTx returns the free members of pool for task in dispatch order.
// The member rows, the released-holder test, the other-assigned-work test and
// the least-recently-dispatched order are read from the Tasks tables in this
// transaction. Private dispatch fills the local Goal overlay in that same
// transaction. The assigned-work test matches Goal selection
// in tasksmodule. The current Goal key is filled only after the reconciler
// runs, so without the assigned-work test one free agent would collect
// every new task. A current Goal on this task itself does not make its
// holder busy. The holder asked for a move between two statuses of one pool.
func (s *WorkflowEngine) freeMembersTx(ctx context.Context, tx *sql.Tx, snap AgentSnapshot, task Task, pool string, busy map[string]bool) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT m.agent,
		  EXISTS (
			SELECT 1 FROM task_workflow_holders r
			WHERE r.task_id = ? AND r.pool = p.name AND r.agent = m.agent AND r.released = 1
		  ),
		  EXISTS (
			SELECT 1 FROM tasks t
			WHERE t.assignee = 'agent:' || m.agent AND t.id <> ?
			  AND t.status IN ('in_progress', 'open')
			  AND t.manual_block_reason = ''
			  AND t.open_blockers = 0
		  )
		FROM task_agent_pools p
		JOIN task_agent_pool_members m ON m.pool_id = p.id
		WHERE p.queue_prefix = ? AND p.name = ?
		ORDER BY COALESCE((
			SELECT MAX(h.dispatched_at) FROM task_workflow_holders h
			JOIN tasks ht ON ht.id = h.task_id
			WHERE h.agent = m.agent AND ht.queue_prefix = p.queue_prefix
		), ''), m.position`,
		task.ID, task.ID, task.Queue, pool)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type candidate struct {
		name           string
		released, busy bool
	}
	var candidates []candidate
	key := poolKey{Queue: task.Queue, Name: pool}
	members := poolMembership{key: {}}
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.name, &c.released, &c.busy); err != nil {
			return nil, err
		}
		candidates = append(candidates, c)
		members[key][c.name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var free []string
	for _, c := range candidates {
		if s.poolRefs != nil {
			goal, err := s.privateGoalTx(ctx, tx, snap, c.name)
			if err != nil {
				return nil, err
			}
			snap.goals[c.name] = goal
		}
		if c.released || c.busy || busy[c.name] {
			continue
		}
		if unavailableCause(snap, members, key, c.name) != "" {
			continue
		}
		view, _ := snap.View(c.name)
		if !view.GoalEnabled {
			continue
		}
		if goal := snap.CurrentGoal(c.name); goal != "" && goal != task.Key {
			continue
		}
		free = append(free, c.name)
	}
	return free, nil
}

// appendDispatchedEventTx records the workflow.dispatched event of pick: the
// agent dispatched into a pool status and why.
func appendDispatchedEventTx(ctx context.Context, tx *sql.Tx, task Task, statusID, pool string, sticky bool, pick holderPick, now string) error {
	_, err := appendEventTx(ctx, tx, task, "workflow.dispatched", Actor{Principal: workflowActor}, map[string]any{
		"status": statusID, "pool": pool, "agent": pick.Agent, "reason": pick.Reason, "sticky_holder": sticky,
		"previous_holder": pick.PreviousHolder, "holder_free": pick.HolderFree,
		"free_member_available": pick.FreeMemberAvailable,
	}, now)
	return err
}

// recordHolderTx records name as the task's holder for pool, dispatched now,
// replacing a released holder. It is the only writer of
// task_workflow_holders.dispatched_at; a dispatch starts the holder's
// availability afresh, so it clears unavailable_since.
func (s *WorkflowEngine) recordHolderTx(ctx context.Context, tx *sql.Tx, task Task, pool, name string) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO task_workflow_holders(task_id, pool, agent, dispatched_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(task_id, pool) DO UPDATE SET agent = excluded.agent, dispatched_at = excluded.dispatched_at,
			released = 0, unavailable_since = ''`,
		task.ID, pool, name, modkit.FormatTime(s.clock()))
	return err
}

// DispatchPending assigns holders to workflow tasks waiting in a pool status
// without one. It returns how many tasks it assigned.
func (s *WorkflowEngine) DispatchPending(ctx context.Context) (int, error) {
	snap, err := s.snapshot(ctx)
	if err != nil {
		return 0, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT t.id FROM tasks t
		WHERE t.workflow_digest IS NOT NULL AND t.status = 'open' AND t.workflow_paused_reason = ''
		  AND t.manual_block_reason = '' AND t.open_blockers = 0
		ORDER BY t.priority, t.created_at, t.id`)
	if err != nil {
		return 0, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	// An agent assigned in this pass has work now and is not eligible again.
	busy := map[string]bool{}
	assigned := 0
	var errs []error
	for _, id := range ids {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			break
		}
		name, err := s.dispatchTask(ctx, snap, id, busy)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if name != "" {
			busy[name] = true
			assigned++
		}
	}
	if assigned > 0 {
		s.signal()
	}
	return assigned, errors.Join(errs...)
}

// dispatchTask assigns one waiting workflow task in its own transaction and
// returns the agent it assigned, or "" when the task needs nobody or nobody is
// eligible.
func (s *WorkflowEngine) dispatchTask(ctx context.Context, snap AgentSnapshot, id int64, busy map[string]bool) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	task, err := taskByID(ctx, tx, id)
	if err != nil {
		return "", err
	}
	if task.WorkflowDigest == "" || task.Status != StatusOpen || task.WorkflowPausedReason != "" || task.Blocked {
		return "", nil
	}
	manifest, err := loadManifestTx(ctx, tx, task.WorkflowDigest)
	if err != nil {
		return "", err
	}
	status, ok := taskStatus(manifest, task)
	if !ok || status.Terminal || status.Owner.Kind != workflowfile.OwnerPool {
		return "", nil
	}
	sticky := manifest.Definition.StatusStickyHolder(status.ID)
	pick, err := s.pickHolderTx(ctx, tx, snap, task, status.Owner.Pool, sticky, busy)
	if err != nil || pick.Agent == "" {
		return "", err
	}
	now := s.now()
	if err := s.recordHolderTx(ctx, tx, task, status.Owner.Pool, pick.Agent); err != nil {
		return "", err
	}
	previousAssignee, previousCategory := task.Assignee, task.Status
	state := stateIn(task, status)
	state.Holder = agentPrincipal(pick.Agent)
	if err := applyState(&task, state); err != nil {
		return "", err
	}
	if saved, err := saveTaskStateTx(ctx, tx, &task, previousCategory, now, true); err != nil || !saved {
		return "", err
	}
	if err := recordAssignmentTx(ctx, tx, task, previousAssignee, now); err != nil {
		return "", err
	}
	if err := appendDispatchedEventTx(ctx, tx, task, status.ID, status.Owner.Pool, sticky, pick, now); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return pick.Agent, nil
}
