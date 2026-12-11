package tasks

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

func (s *TaskService) MoveTask(ctx context.Context, actor Actor, key string, in MoveInput) (Task, error) {
	actor, err := s.actor(ctx, actor)
	if err != nil {
		return Task{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Task{}, err
	}
	defer tx.Rollback()
	task, err := taskByKey(ctx, tx, strings.TrimSpace(key))
	if err != nil {
		return Task{}, err
	}
	if err := requireWrite(ctx, tx, actor, task); err != nil {
		return Task{}, err
	}
	if in.Revision <= 0 || in.Revision != task.Revision {
		return Task{}, &Error{Status: http.StatusConflict, Code: "revision_conflict",
			Msg: "task was changed by another actor", Data: map[string]any{
				"current_revision": task.Revision, "current": task,
			}}
	}

	target, err := moveTaskTargetTx(ctx, tx, actor, task, in)
	if err != nil {
		return Task{}, err
	}
	targetParentID, targetParentKey := target.parentID, target.parentKey
	insertAt, err := moveTaskReorderTx(ctx, tx, task, target)
	if err != nil {
		return Task{}, err
	}
	now := s.now()
	if _, err := tx.ExecContext(ctx, `
		UPDATE tasks SET parent_id = ?, position = ?, revision = revision + 1, updated_at = ?
		WHERE id = ?`, targetParentID, insertAt, now, task.ID); err != nil {
		return Task{}, err
	}
	payload, _ := json.Marshal(map[string]any{
		"parent_key": targetParentKey, "before_key": strings.TrimSpace(in.BeforeKey), "position": insertAt,
	})
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO task_events(event_id, task_id, queue_prefix, kind, actor, task_revision, payload, created_at)
		VALUES (?, ?, ?, 'task.moved', ?, ?, ?, ?)`,
		newID("te"), task.ID, task.Queue, actor.Principal, task.Revision+1, string(payload), now); err != nil {
		return Task{}, err
	}
	if err := tx.Commit(); err != nil {
		return Task{}, err
	}
	s.markLimitsChanged()
	s.signal()
	moved, err := taskByKey(ctx, s.db, task.Key)
	if err == nil {
		moved.Access = "write"
	}
	return moved, err
}

// moveTaskTarget is where MoveTask places a task: its new parent, if any, and
// the sibling it goes before, if any.
type moveTaskTarget struct {
	parentID  any
	parentKey string
	beforeID  int64
}

// moveTaskTargetTx resolves and validates the parent and before task a move
// names. A before task without a parent key moves the task under the before
// task's parent.
func moveTaskTargetTx(ctx context.Context, tx *sql.Tx, actor Actor, task Task, in MoveInput) (moveTaskTarget, error) {
	var target moveTaskTarget
	setTargetParent := func(parent Task) error {
		if err := moveTaskCheckParentTx(ctx, tx, actor, task, parent); err != nil {
			return err
		}
		target.parentID, target.parentKey = parent.ID, parent.Key
		return nil
	}
	if strings.TrimSpace(in.ParentKey) != "" {
		targetParent, err := taskByKey(ctx, tx, strings.TrimSpace(in.ParentKey))
		if err != nil {
			return moveTaskTarget{}, err
		}
		if err := setTargetParent(targetParent); err != nil {
			return moveTaskTarget{}, err
		}
	}

	if strings.TrimSpace(in.BeforeKey) != "" {
		before, err := taskByKey(ctx, tx, strings.TrimSpace(in.BeforeKey))
		if err != nil {
			return moveTaskTarget{}, err
		}
		if err := requireWrite(ctx, tx, actor, before); err != nil {
			return moveTaskTarget{}, err
		}
		if before.ID == task.ID {
			return moveTaskTarget{}, newError(http.StatusConflict, "invalid_before",
				"a task cannot be ordered before itself")
		}
		// Order is kept per queue under a parent, so a before task is a sibling of the same queue.
		if before.Queue != task.Queue {
			return moveTaskTarget{}, newError(http.StatusConflict, "invalid_before",
				"before task must be in the moved task's queue")
		}
		if before.Priority != task.Priority {
			return moveTaskTarget{}, newError(http.StatusConflict, "priority_bucket_mismatch",
				"before task must have the same priority")
		}
		if in.ParentKey == "" {
			if before.ParentKey != "" {
				parent, err := taskByKey(ctx, tx, before.ParentKey)
				if err != nil {
					return moveTaskTarget{}, err
				}
				if err := setTargetParent(parent); err != nil {
					return moveTaskTarget{}, err
				}
			}
		} else if before.ParentKey != target.parentKey {
			return moveTaskTarget{}, newError(http.StatusConflict, "invalid_before",
				"before task must be a child of the target parent")
		}
		target.beforeID = before.ID
	}
	if target.parentID == nil && task.ParentKey != "" {
		if err := moveTaskCheckDetachTx(ctx, tx, actor, task); err != nil {
			return moveTaskTarget{}, err
		}
	}
	return target, nil
}

// moveTaskCheckDetachTx requires write access on a parent in another queue
// before its child becomes a root, so the child's owner cannot take ordered
// work out of a tree it does not run.
func moveTaskCheckDetachTx(ctx context.Context, tx *sql.Tx, actor Actor, task Task) error {
	parent, err := taskByKey(ctx, tx, task.ParentKey)
	if err != nil {
		return err
	}
	if parent.Queue == task.Queue {
		return nil
	}
	return requireWrite(ctx, tx, actor, parent)
}

// moveTaskCheckParentTx rejects a parent the task cannot move beneath.
func moveTaskCheckParentTx(ctx context.Context, tx *sql.Tx, actor Actor, task, parent Task) error {
	if err := requireWrite(ctx, tx, actor, parent); err != nil {
		return err
	}
	if parent.ID == task.ID {
		return newError(http.StatusConflict, "hierarchy_cycle", "a task cannot parent itself")
	}
	// A parent in another queue keeps the task in its own queue and group;
	// only the customer is shared by the whole tree.
	if parent.Customer != task.Customer || (parent.Queue == task.Queue && parent.Group != task.Group) {
		return newError(http.StatusConflict, "scope_change", "move would change inherited task scope")
	}
	var descendant bool
	if err := tx.QueryRowContext(ctx, `
		WITH RECURSIVE descendants(id) AS (
			SELECT id FROM tasks WHERE parent_id = ?
			UNION ALL
			SELECT t.id FROM tasks t JOIN descendants d ON t.parent_id = d.id
		)
		SELECT EXISTS(SELECT 1 FROM descendants WHERE id = ?)`,
		task.ID, parent.ID).Scan(&descendant); err != nil {
		return err
	}
	if descendant {
		return newError(http.StatusConflict, "hierarchy_cycle",
			"a task cannot move beneath its own descendant")
	}
	return nil
}

// moveTaskReorderTx moves the task under the target parent and renumbers the
// source and target siblings. It returns the task's new position.
func moveTaskReorderTx(ctx context.Context, tx *sql.Tx, task Task, target moveTaskTarget) (int, error) {
	targetParentID := target.parentID
	sourceParentID := any(nil)
	if task.ParentKey != "" {
		parent, err := taskByKey(ctx, tx, task.ParentKey)
		if err != nil {
			return 0, err
		}
		sourceParentID = parent.ID
	}
	targetIDs, err := siblingIDs(ctx, tx, task.Queue, targetParentID, task.Priority, task.ID)
	if err != nil {
		return 0, err
	}
	insertAt := len(targetIDs)
	if target.beforeID != 0 {
		for i, id := range targetIDs {
			if id == target.beforeID {
				insertAt = i
				break
			}
		}
	}
	targetIDs = append(targetIDs, 0)
	copy(targetIDs[insertAt+1:], targetIDs[insertAt:])
	targetIDs[insertAt] = task.ID

	if _, err := tx.ExecContext(ctx,
		`UPDATE tasks SET parent_id = ?, position = 1000000000 WHERE id = ?`,
		targetParentID, task.ID); err != nil {
		return 0, err
	}
	if !sameNullableID(sourceParentID, targetParentID) {
		sourceIDs, err := siblingIDs(ctx, tx, task.Queue, sourceParentID, task.Priority, task.ID)
		if err != nil {
			return 0, err
		}
		if err := applySiblingOrder(ctx, tx, task.Queue, sourceParentID, task.Priority, sourceIDs); err != nil {
			return 0, err
		}
	}
	if err := applySiblingOrder(ctx, tx, task.Queue, targetParentID, task.Priority, targetIDs); err != nil {
		return 0, err
	}
	return insertAt, nil
}

func sameNullableID(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.(int64) == b.(int64)
}

func siblingIDs(ctx context.Context, tx *sql.Tx, queue string, parentID any, priority Priority, exclude int64) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT id FROM tasks
		WHERE queue_prefix = ? AND parent_id IS ? AND priority = ? AND id <> ?
		ORDER BY position, task_key`, queue, parentID, priority, exclude)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func applySiblingOrder(ctx context.Context, tx *sql.Tx, queue string, parentID any, priority Priority, ids []int64) error {
	if _, err := tx.ExecContext(ctx, `
		UPDATE tasks SET position = position + 1000000
		WHERE queue_prefix = ? AND parent_id IS ? AND priority = ?`, queue, parentID, priority); err != nil {
		return err
	}
	for position, id := range ids {
		if _, err := tx.ExecContext(ctx,
			`UPDATE tasks SET position = ? WHERE id = ?`, position, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *TaskService) Ready(ctx context.Context, actor Actor, filter ReadyFilter) ([]Task, error) {
	actor, err := s.actor(ctx, actor)
	if err != nil {
		return nil, err
	}
	return readyWith(ctx, s.db, actor, filter)
}

func readyWith(ctx context.Context, q queryer, actor Actor, filter ReadyFilter) ([]Task, error) {
	cte, args := visibleCTE(actor)
	query := cte + visibleTaskSelect + `
		WHERE v.access_rank = 2 AND t.status = 'open' AND t.assignee = '' AND t.manual_block_reason = ''
		  AND t.workflow_digest IS NULL
		  AND t.open_blockers = 0`
	if filter.Queue != "" {
		query += ` AND t.queue_prefix = ?`
		args = append(args, strings.ToUpper(strings.TrimSpace(filter.Queue)))
	}
	query += ` ORDER BY t.queue_prefix, t.priority, t.position, t.task_key`
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	query += ` LIMIT ?`
	args = append(args, limit)
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Task{}
	for rows.Next() {
		task, err := scanVisibleTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, task)
	}
	return out, rows.Err()
}

func (s *TaskService) ClaimReady(ctx context.Context, actor Actor, filter ReadyFilter, idempotencyKey string) (Task, error) {
	actor, err := s.actor(ctx, actor)
	if err != nil {
		return Task{}, err
	}
	if actor.IsCustomer || !strings.HasPrefix(actor.Principal, "agent:") {
		return Task{}, newError(http.StatusForbidden, "forbidden", "only an agent can claim ready work")
	}
	idempotencyKey = strings.TrimSpace(idempotencyKey)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Task{}, err
	}
	defer tx.Rollback()
	if idempotencyKey != "" {
		var raw string
		err := tx.QueryRowContext(ctx, `
			SELECT response FROM task_idempotency
			WHERE actor = ? AND action = 'claim_ready' AND idempotency_key = ?`,
			actor.Principal, idempotencyKey).Scan(&raw)
		if err == nil {
			var replay Task
			if json.Unmarshal([]byte(raw), &replay) != nil {
				return Task{}, newError(http.StatusInternalServerError, "invalid_replay", "stored claim result is invalid")
			}
			return replay, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return Task{}, err
		}
	}
	ready, err := readyWith(ctx, tx, actor, ReadyFilter{Queue: filter.Queue, Limit: 1})
	if err != nil {
		return Task{}, err
	}
	if len(ready) == 0 {
		return Task{}, notFound("no_ready_task", "no ready task is available")
	}
	task := ready[0]
	now := s.now()
	result, err := tx.ExecContext(ctx, `
		UPDATE tasks
		SET assignee = ?, status = 'in_progress', revision = revision + 1, updated_at = ?
		WHERE id = ? AND status = 'open' AND assignee = ''`,
		actor.Principal, now, task.ID)
	if err != nil {
		return Task{}, err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return Task{}, newError(http.StatusConflict, "claim_conflict", "task was claimed by another actor")
	}
	task.Assignee = actor.Principal
	task.Status = StatusInProgress
	if task.StartedAt == "" {
		task.StartedAt = now
	}
	task.Revision++
	task.UpdatedAt = now
	task.Access = "write"
	payload, _ := json.Marshal(map[string]any{"assignee": actor.Principal})
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO task_events(event_id, task_id, queue_prefix, kind, actor, task_revision, payload, created_at)
		VALUES (?, ?, ?, 'task.claimed', ?, ?, ?, ?)`,
		newID("te"), task.ID, task.Queue, actor.Principal, task.Revision, string(payload), now); err != nil {
		return Task{}, err
	}
	if idempotencyKey != "" {
		raw, _ := json.Marshal(task)
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO task_idempotency(actor, action, idempotency_key, response, created_at)
			VALUES (?, 'claim_ready', ?, ?, ?)`,
			actor.Principal, idempotencyKey, string(raw), now); err != nil {
			return Task{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Task{}, err
	}
	s.signal()
	return task, nil
}
