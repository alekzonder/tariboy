package tasks

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/alekzonder/tariboy/internal/modules/tasks/workflowimage"
	"github.com/alekzonder/tariboy/internal/taskproto"
)

type AgentPool = taskproto.AgentPool

func (c *core) requireWorkflowAdmin(actor Actor) error {
	if err := validateActor(actor); err != nil {
		return err
	}
	if !actor.IsCustomer || actor.Principal != userPrincipal(c.customer) {
		return newError(http.StatusForbidden, "forbidden", "only the daemon customer can administer workflows")
	}
	return nil
}

func (s *WorkflowEngine) RebindAgentPool(
	ctx context.Context,
	actor Actor,
	queue string,
	poolName string,
	agents []string,
	revision int64,
	idempotencyKey string,
) (AgentPool, error) {
	if err := s.requireWorkflowAdmin(actor); err != nil {
		return AgentPool{}, err
	}
	queue = strings.ToUpper(strings.TrimSpace(queue))
	poolName = strings.TrimSpace(poolName)
	if poolName == "" {
		return AgentPool{}, newError(http.StatusBadRequest, "missing_pool", "agent pool name is required")
	}
	agents = normalizePoolAgents(agents)
	snap, err := s.core.snapshot(ctx)
	if err != nil {
		return AgentPool{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return AgentPool{}, err
	}
	defer tx.Rollback()
	if replayed, ok, err := readTaskIdempotency[AgentPool](
		ctx, tx, actor.Principal, "rebind_agent_pool", idempotencyKey,
	); err != nil {
		return AgentPool{}, err
	} else if ok {
		return replayed, nil
	}
	if err := requireQueueExists(ctx, tx, queue); err != nil {
		return AgentPool{}, err
	}
	if err := requireAgentsExist(snap, agents); err != nil {
		return AgentPool{}, err
	}
	if len(agents) == 0 {
		if err := requirePoolUnused(ctx, tx, queue, poolName); err != nil {
			return AgentPool{}, err
		}
	}
	current, found, err := agentPoolByName(ctx, tx, queue, poolName)
	if err != nil {
		return AgentPool{}, err
	}
	now := s.now()
	pool, err := rebindPoolTx(ctx, tx, queue, poolName, agents, revision, now, current, found)
	if err != nil {
		return AgentPool{}, err
	}
	if err := rebindPoolMembersTx(ctx, tx, pool.ID, agents); err != nil {
		return AgentPool{}, err
	}
	if _, err := appendQueueEventTx(ctx, tx, Queue{Prefix: queue, Revision: pool.Revision},
		"task.agent_pool_rebound", actor, map[string]any{
			"pool": pool.Name, "agents": pool.Agents,
		}, now); err != nil {
		return AgentPool{}, err
	}
	if err := writeTaskIdempotency(
		ctx, tx, actor.Principal, "rebind_agent_pool", idempotencyKey, pool, now,
	); err != nil {
		return AgentPool{}, err
	}
	if err := tx.Commit(); err != nil {
		return AgentPool{}, err
	}
	s.signal()
	return pool, nil
}

// rebindPoolTx upserts the pool row of a rebind: an existing pool is
// revision-checked and bumped, a new one is inserted at revision 1. The
// members are rebound by the caller.
func rebindPoolTx(ctx context.Context, tx *sql.Tx, queue, poolName string, agents []string, revision int64, now string, current AgentPool, found bool) (AgentPool, error) {
	if found {
		if revision <= 0 || revision != current.Revision {
			return AgentPool{}, poolRevisionConflict(current)
		}
		result, err := tx.ExecContext(ctx, `
			UPDATE task_agent_pools SET revision = revision + 1, updated_at = ?
			WHERE id = ? AND revision = ?`, now, current.ID, revision)
		if err != nil {
			return AgentPool{}, err
		}
		if affected, err := result.RowsAffected(); err != nil {
			return AgentPool{}, err
		} else if affected != 1 {
			fresh, _, loadErr := agentPoolByName(ctx, tx, queue, poolName)
			if loadErr != nil {
				return AgentPool{}, loadErr
			}
			return AgentPool{}, poolRevisionConflict(fresh)
		}
		pool := current
		pool.Revision++
		pool.UpdatedAt = now
		pool.Agents = agents
		return pool, nil
	}
	if revision != 0 {
		return AgentPool{}, poolRevisionConflict(AgentPool{Queue: queue, Name: poolName})
	}
	result, err := tx.ExecContext(ctx, `
		INSERT INTO task_agent_pools(queue_prefix, name, revision, created_at, updated_at)
		VALUES (?, ?, 1, ?, ?)`, queue, poolName, now, now)
	if err != nil {
		return AgentPool{}, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return AgentPool{}, err
	}
	return AgentPool{
		ID: id, Queue: queue, Name: poolName, Agents: agents,
		Revision: 1, CreatedAt: now, UpdatedAt: now,
	}, nil
}

// AgentPoolDeleted is the result of DeleteAgentPool.
type AgentPoolDeleted struct {
	Deleted bool   `json:"deleted"`
	Queue   string `json:"queue"`
	Name    string `json:"name"`
}

// DeleteAgentPool deletes a pool of queue at revision. It refuses a pool that
// the bound workflow, the version of an unfinished task, CUSTOMER_AGENT_POOL
// or an open visit of the queue still needs.
func (s *WorkflowEngine) DeleteAgentPool(
	ctx context.Context,
	actor Actor,
	queue string,
	poolName string,
	revision int64,
	idempotencyKey string,
) (AgentPoolDeleted, error) {
	if err := s.requireWorkflowAdmin(actor); err != nil {
		return AgentPoolDeleted{}, err
	}
	queue = strings.ToUpper(strings.TrimSpace(queue))
	poolName = strings.TrimSpace(poolName)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return AgentPoolDeleted{}, err
	}
	defer tx.Rollback()
	if replayed, ok, err := readTaskIdempotency[AgentPoolDeleted](
		ctx, tx, actor.Principal, "delete_agent_pool", idempotencyKey,
	); err != nil || ok {
		return replayed, err
	}
	current, found, err := agentPoolByName(ctx, tx, queue, poolName)
	if err != nil {
		return AgentPoolDeleted{}, err
	}
	if !found {
		return AgentPoolDeleted{}, notFound("workflow_pool_not_found", "workflow agent pool not found")
	}
	if revision != current.Revision {
		return AgentPoolDeleted{}, poolRevisionConflict(current)
	}
	if err := requirePoolUnused(ctx, tx, queue, poolName); err != nil {
		return AgentPoolDeleted{}, err
	}
	var visits int
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM task_status_visits v JOIN tasks t ON t.id = v.task_id
		WHERE t.queue_prefix = ? AND v.left_at = '' AND v.owner_pool = ?`, queue, poolName).Scan(&visits); err != nil {
		return AgentPoolDeleted{}, err
	}
	if visits > 0 {
		return AgentPoolDeleted{}, poolsEmptyError([]string{poolName})
	}
	if err := rebindPoolMembersTx(ctx, tx, current.ID, nil); err != nil {
		return AgentPoolDeleted{}, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM task_agent_pools WHERE id = ?`, current.ID); err != nil {
		return AgentPoolDeleted{}, err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE task_workflow_holders SET released = 1
		WHERE pool = ? AND task_id IN (SELECT id FROM tasks WHERE queue_prefix = ?)`, poolName, queue); err != nil {
		return AgentPoolDeleted{}, err
	}
	now := s.now()
	if _, err := appendQueueEventTx(ctx, tx, Queue{Prefix: queue, Revision: current.Revision},
		"task.agent_pool_deleted", actor, map[string]any{"pool": poolName}, now); err != nil {
		return AgentPoolDeleted{}, err
	}
	result := AgentPoolDeleted{Deleted: true, Queue: queue, Name: poolName}
	if err := writeTaskIdempotency(
		ctx, tx, actor.Principal, "delete_agent_pool", idempotencyKey, result, now,
	); err != nil {
		return AgentPoolDeleted{}, err
	}
	if err := tx.Commit(); err != nil {
		return AgentPoolDeleted{}, err
	}
	s.signal()
	return result, nil
}

// rebindPoolMembersTx replaces the members of pool poolID with agents, in
// order.
func rebindPoolMembersTx(ctx context.Context, tx *sql.Tx, poolID int64, agents []string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM task_agent_pool_members WHERE pool_id = ?`, poolID); err != nil {
		return err
	}
	for position, agent := range agents {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO task_agent_pool_members(pool_id, agent, position)
			VALUES (?, ?, ?)`, poolID, agent, position); err != nil {
			return err
		}
	}
	return nil
}

func (s *WorkflowEngine) GetAgentPool(ctx context.Context, actor Actor, queue, pool string) (AgentPool, error) {
	if err := s.requireWorkflowAdmin(actor); err != nil {
		return AgentPool{}, err
	}
	item, found, err := agentPoolByName(ctx, s.db, strings.ToUpper(strings.TrimSpace(queue)), strings.TrimSpace(pool))
	if err != nil {
		return AgentPool{}, err
	}
	if !found {
		return AgentPool{}, notFound("workflow_pool_not_found", "workflow agent pool not found")
	}
	return item, nil
}

func (s *WorkflowEngine) ListAgentPools(ctx context.Context, actor Actor, queue string) ([]AgentPool, error) {
	if err := s.requireWorkflowAdmin(actor); err != nil {
		return nil, err
	}
	queue = strings.ToUpper(strings.TrimSpace(queue))
	rows, err := s.db.QueryContext(ctx, `SELECT name FROM task_agent_pools WHERE queue_prefix=? ORDER BY name`, queue)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	items := make([]AgentPool, 0, len(names))
	for _, name := range names {
		item, _, err := agentPoolByName(ctx, s.db, queue, name)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, nil
}

// WorkflowResolver turns a workflow ref, NAME, NAME:TAG, or NAME:<digest>,
// into a published digest. A bare digest is not a ref.
type WorkflowResolver func(ref string) (digest string, err error)

// SetWorkflowResolver installs the resolver SetQueueWorkflow uses to turn a
// workflow ref into a digest. Without one, binding is unavailable. It must be
// called before the service handles requests.
func (s *WorkflowEngine) SetWorkflowResolver(resolve WorkflowResolver) { s.workflowResolver = resolve }

func queueWorkflowRevisionConflict(current int64) error {
	return &Error{
		Status: http.StatusConflict, Code: "revision_conflict",
		Msg:  "queue workflow binding was changed by another actor",
		Data: map[string]any{"current_revision": current},
	}
}

func errQueueWorkflowNotFound() error {
	return notFound("queue_workflow_not_found", "queue has no workflow binding")
}

// queueWorkflowTx reads the binding of a queue; found is false when unbound.
func queueWorkflowTx(ctx context.Context, q queryer, queue string) (QueueWorkflow, bool, error) {
	var b QueueWorkflow
	err := q.QueryRowContext(ctx, `
		SELECT qw.queue_prefix, qw.workflow_digest, qw.workflow_tag, qw.revision, qw.updated_at, wi.name, wi.version
		FROM task_queue_workflows qw
		JOIN task_workflow_images wi ON wi.digest = qw.workflow_digest
		WHERE qw.queue_prefix = ?`, queue).Scan(&b.Queue, &b.Digest, &b.Tag, &b.Revision, &b.UpdatedAt, &b.Name, &b.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return QueueWorkflow{}, false, nil
	}
	if err != nil {
		return QueueWorkflow{}, false, err
	}
	return b, true, nil
}

// emptyPools returns the sorted names among pools that are missing from the
// queue or have no member.
func emptyPools(ctx context.Context, q queryer, queue string, pools []string) ([]string, error) {
	missing := []string{}
	for _, name := range pools {
		var members int
		err := q.QueryRowContext(ctx, `
			SELECT COUNT(m.agent) FROM task_agent_pools p
			LEFT JOIN task_agent_pool_members m ON m.pool_id = p.id
			WHERE p.queue_prefix = ? AND p.name = ?
			GROUP BY p.id`, queue, name).Scan(&members)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if members == 0 {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	return missing, nil
}

// requirePoolUnused rejects emptying a pool that the queue's bound workflow
// uses, or that the workflow version an unfinished task of the queue is pinned
// to uses: such a task would have nobody to assign.
func requirePoolUnused(ctx context.Context, q queryer, queue, pool string) error {
	binding, bound, err := queueWorkflowTx(ctx, q, queue)
	if err != nil {
		return err
	}
	var digests []string
	if bound {
		digests = append(digests, binding.Digest)
	}
	rows, err := q.QueryContext(ctx, `
		SELECT DISTINCT workflow_digest FROM tasks
		WHERE queue_prefix = ? AND workflow_digest IS NOT NULL AND status NOT IN ('done', 'cancelled')`, queue)
	if err != nil {
		return err
	}
	for rows.Next() {
		var digest string
		if err := rows.Scan(&digest); err != nil {
			rows.Close()
			return err
		}
		if !bound || digest != binding.Digest {
			digests = append(digests, digest)
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, digest := range digests {
		manifest, err := loadManifestTx(ctx, q, digest)
		if err != nil {
			return err
		}
		used, err := workflowPoolsTx(ctx, q, queue, manifest)
		if err != nil {
			return err
		}
		if slices.Contains(used, pool) {
			return poolsEmptyError([]string{pool})
		}
	}
	return nil
}

func poolsEmptyError(pools []string) error {
	return &Error{
		Status: http.StatusConflict, Code: "workflow_pool_empty",
		Msg:  "workflow pools are missing or have no agents: " + strings.Join(pools, ", "),
		Data: map[string]any{"pools": pools},
	}
}

func (s *WorkflowEngine) resolveWorkflowRef(ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", newError(http.StatusBadRequest, "missing_workflow", "workflow reference is required")
	}
	if s.workflowResolver == nil {
		return "", newError(http.StatusServiceUnavailable, "workflow_unavailable", "workflow images are unavailable")
	}
	digest, err := s.workflowResolver(ref)
	switch {
	case err == nil:
		return digest, nil
	case errors.Is(err, workflowimage.ErrNotFound):
		return "", notFound("not_found", err.Error())
	case errors.Is(err, workflowimage.ErrInvalid):
		return "", newError(http.StatusBadRequest, "invalid_workflow_ref", err.Error())
	default:
		return "", err
	}
}

// workflowRefTag returns the tag a workflow ref names: "latest" for a bare
// name, and empty for a digest, which pins the binding.
func workflowRefTag(ref string) string {
	i := strings.LastIndex(ref, ":")
	if i < 0 || ref[i+1:] == "" {
		return "latest"
	}
	if workflowimage.IsDigest(ref[i+1:]) {
		return ""
	}
	return ref[i+1:]
}

// SetQueueWorkflow binds a queue to the workflow image ref names. revision is
// the current binding revision, 0 for a first binding. Binding the digest and
// tag that are already bound changes nothing and keeps the revision. A binding
// made by a tag follows it; see FollowQueueWorkflows.
func (s *WorkflowEngine) SetQueueWorkflow(ctx context.Context, actor Actor, queue, ref string, revision int64) (QueueWorkflow, error) {
	if err := s.requireWorkflowAdmin(actor); err != nil {
		return QueueWorkflow{}, err
	}
	queue = strings.ToUpper(strings.TrimSpace(queue))
	tag := workflowRefTag(strings.TrimSpace(ref))
	digest, err := s.resolveWorkflowRef(ref)
	if err != nil {
		return QueueWorkflow{}, err
	}
	global, err := s.admin.globalEnvNames(ctx)
	if err != nil {
		return QueueWorkflow{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return QueueWorkflow{}, err
	}
	defer tx.Rollback()
	if err := requireQueueExists(ctx, tx, queue); err != nil {
		return QueueWorkflow{}, err
	}
	current, bound, err := queueWorkflowTx(ctx, tx, queue)
	if err != nil {
		return QueueWorkflow{}, err
	}
	// The binding already in force is a no-op whatever the revision, so a
	// retry of a bind that applied succeeds.
	if bound && current.Digest == digest && current.Tag == tag {
		return current, nil
	}
	if revision != current.Revision {
		return QueueWorkflow{}, queueWorkflowRevisionConflict(current.Revision)
	}
	manifest, err := loadManifestTx(ctx, tx, digest)
	if err != nil {
		if ErrorCode(err) == "workflow_not_found" {
			return QueueWorkflow{}, notFound("not_found", "workflow image "+digest+" is not published")
		}
		return QueueWorkflow{}, err
	}
	pools, err := workflowPoolsTx(ctx, tx, queue, manifest)
	if err != nil {
		return QueueWorkflow{}, err
	}
	if missing, err := emptyPools(ctx, tx, queue, pools); err != nil {
		return QueueWorkflow{}, err
	} else if len(missing) > 0 {
		return QueueWorkflow{}, poolsEmptyError(missing)
	}
	if missing, err := missingQueueSecrets(ctx, tx, queue, manifest.Definition.RequiresSecrets, global); err != nil {
		return QueueWorkflow{}, err
	} else if len(missing) > 0 {
		return QueueWorkflow{}, queueSecretsMissingError(missing)
	}
	now := s.now()
	next := QueueWorkflow{
		Queue: queue, Name: manifest.Name, Version: manifest.Version,
		Digest: digest, Tag: tag, Revision: current.Revision + 1, UpdatedAt: now,
	}
	if bound {
		result, err := tx.ExecContext(ctx, `
			UPDATE task_queue_workflows SET workflow_digest = ?, workflow_tag = ?, revision = ?, updated_at = ?
			WHERE queue_prefix = ? AND revision = ?`, digest, tag, next.Revision, now, queue, current.Revision)
		if err != nil {
			return QueueWorkflow{}, err
		}
		if affected, err := result.RowsAffected(); err != nil {
			return QueueWorkflow{}, err
		} else if affected != 1 {
			return QueueWorkflow{}, queueWorkflowRevisionConflict(current.Revision)
		}
	} else if _, err := tx.ExecContext(ctx, `
		INSERT INTO task_queue_workflows(queue_prefix, workflow_digest, workflow_tag, revision, updated_at)
		VALUES (?, ?, ?, ?, ?)`, queue, digest, tag, next.Revision, now); err != nil {
		return QueueWorkflow{}, err
	}
	if _, err := appendQueueEventTx(ctx, tx, Queue{Prefix: queue, Revision: next.Revision},
		"queue.workflow_bound", actor, map[string]any{
			"workflow": manifest.Name, "version": manifest.Version, "digest": digest, "tag": tag,
		}, now); err != nil {
		return QueueWorkflow{}, err
	}
	if err := tx.Commit(); err != nil {
		return QueueWorkflow{}, err
	}
	s.signal()
	return next, nil
}

// FollowQueueWorkflows moves every binding made by a tag of the workflow
// image name, or of any image when name is empty, to the digest its tag names
// now. Tasks already created keep the digest they are pinned to.
func (s *WorkflowEngine) FollowQueueWorkflows(ctx context.Context, name string) error {
	rows, err := s.db.QueryContext(ctx, `
		SELECT qw.queue_prefix FROM task_queue_workflows qw
		JOIN task_workflow_images wi ON wi.digest = qw.workflow_digest
		WHERE qw.workflow_tag != '' AND (? = '' OR wi.name = ?)
		ORDER BY qw.queue_prefix`, name, name)
	if err != nil {
		return err
	}
	var queues []string
	for rows.Next() {
		var queue string
		if err := rows.Scan(&queue); err != nil {
			rows.Close()
			return err
		}
		queues = append(queues, queue)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	var errs []error
	for _, queue := range queues {
		moved, err := s.followQueueWorkflow(ctx, queue, name)
		if err != nil {
			errs = append(errs, fmt.Errorf("follow workflow of queue %s: %w", queue, err))
		} else if moved {
			s.signal()
		}
	}
	return errors.Join(errs...)
}

func (s *WorkflowEngine) followQueueWorkflow(ctx context.Context, queue, name string) (bool, error) {
	return writeWithWorkflowEnv(ctx, s.admin, func(global map[string]bool) (bool, error) {
		return s.followQueueWorkflowAttempt(ctx, queue, name, global)
	})
}

func (s *WorkflowEngine) followQueueWorkflowAttempt(ctx context.Context, queue, name string, global map[string]bool) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	current, bound, err := queueWorkflowTx(ctx, tx, queue)
	if err != nil || !bound || (name != "" && current.Name != name) {
		return false, err
	}
	next, err := s.followQueueWorkflowTx(ctx, tx, current, global)
	if err != nil {
		return false, err
	}
	return next.Digest != current.Digest, tx.Commit()
}

// followQueueWorkflowTx moves a binding made by a tag to the digest the tag
// names now and returns the binding in force. A tag that no longer resolves
// keeps the binding. When a pool of the new version is empty or a secret it
// requires is missing, the binding stays and a queue.workflow_follow_blocked
// event records why; the next task, publication or daemon start retries.
func (s *WorkflowEngine) followQueueWorkflowTx(ctx context.Context, tx *sql.Tx, current QueueWorkflow, global map[string]bool) (QueueWorkflow, error) {
	if current.Tag == "" || s.workflowResolver == nil {
		return current, nil
	}
	digest, err := s.workflowResolver(current.Name + ":" + current.Tag)
	if err != nil || digest == current.Digest {
		return current, nil
	}
	manifest, err := loadManifestTx(ctx, tx, digest)
	if ErrorCode(err) == "workflow_not_found" {
		// Published but not recorded yet; Reconcile records it.
		return current, nil
	} else if err != nil {
		return QueueWorkflow{}, err
	}
	if global == nil {
		// The retry signal consumes the whole transaction, including earlier source items.
		if err := tx.Rollback(); err != nil {
			if errors.Is(err, sql.ErrTxDone) && ctx.Err() != nil {
				return QueueWorkflow{}, ctx.Err()
			}
			return QueueWorkflow{}, err
		}
		return QueueWorkflow{}, errNeedGlobalEnv
	}
	pools, err := workflowPoolsTx(ctx, tx, current.Queue, manifest)
	if err != nil {
		return QueueWorkflow{}, err
	}
	reason, names := "", []string(nil)
	if missing, err := emptyPools(ctx, tx, current.Queue, pools); err != nil {
		return QueueWorkflow{}, err
	} else if len(missing) > 0 {
		reason, names = "workflow_pool_empty", missing
	} else if missing, err := missingQueueSecrets(ctx, tx, current.Queue, manifest.Definition.RequiresSecrets, global); err != nil {
		return QueueWorkflow{}, err
	} else if len(missing) > 0 {
		reason, names = "workflow_secret_missing", missing
	}
	now := s.now()
	actor := Actor{Principal: workflowActor}
	payload := map[string]any{
		"workflow": manifest.Name, "version": manifest.Version, "digest": digest, "tag": current.Tag,
	}
	if reason != "" {
		payload["reason"], payload["names"] = reason, names
		_, err := appendQueueEventTx(ctx, tx, Queue{Prefix: current.Queue, Revision: current.Revision},
			"queue.workflow_follow_blocked", actor, payload, now)
		return current, err
	}
	next := current
	next.Digest, next.Version, next.Revision, next.UpdatedAt = digest, manifest.Version, current.Revision+1, now
	result, err := tx.ExecContext(ctx, `
		UPDATE task_queue_workflows SET workflow_digest = ?, revision = ?, updated_at = ?
		WHERE queue_prefix = ? AND revision = ?`, digest, next.Revision, now, current.Queue, current.Revision)
	if err != nil {
		return QueueWorkflow{}, err
	}
	if affected, err := result.RowsAffected(); err != nil {
		return QueueWorkflow{}, err
	} else if affected != 1 {
		return QueueWorkflow{}, queueWorkflowRevisionConflict(current.Revision)
	}
	payload["followed"] = true
	if _, err := appendQueueEventTx(ctx, tx, Queue{Prefix: current.Queue, Revision: next.Revision},
		"queue.workflow_bound", actor, payload, now); err != nil {
		return QueueWorkflow{}, err
	}
	return next, nil
}

// ClearQueueWorkflow removes the binding of a queue. Tasks already created
// keep the digest they are pinned to.
func (s *WorkflowEngine) ClearQueueWorkflow(ctx context.Context, actor Actor, queue string, revision int64) error {
	if err := s.requireWorkflowAdmin(actor); err != nil {
		return err
	}
	queue = strings.ToUpper(strings.TrimSpace(queue))
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := requireQueueExists(ctx, tx, queue); err != nil {
		return err
	}
	current, bound, err := queueWorkflowTx(ctx, tx, queue)
	if err != nil {
		return err
	}
	if !bound {
		return errQueueWorkflowNotFound()
	}
	if revision != current.Revision {
		return queueWorkflowRevisionConflict(current.Revision)
	}
	result, err := tx.ExecContext(ctx, `
		DELETE FROM task_queue_workflows WHERE queue_prefix = ? AND revision = ?`, queue, revision)
	if err != nil {
		return err
	}
	if affected, err := result.RowsAffected(); err != nil {
		return err
	} else if affected != 1 {
		return queueWorkflowRevisionConflict(current.Revision)
	}
	if _, err := appendQueueEventTx(ctx, tx, Queue{Prefix: queue, Revision: current.Revision + 1},
		"queue.workflow_cleared", actor, map[string]any{
			"workflow": current.Name, "version": current.Version, "digest": current.Digest,
		}, s.now()); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.signal()
	return nil
}

// GetQueueWorkflow returns the workflow image a queue is bound to.
func (s *WorkflowEngine) GetQueueWorkflow(ctx context.Context, actor Actor, queue string) (QueueWorkflow, error) {
	if err := s.requireWorkflowAdmin(actor); err != nil {
		return QueueWorkflow{}, err
	}
	binding, bound, err := queueWorkflowTx(ctx, s.db, strings.ToUpper(strings.TrimSpace(queue)))
	if err != nil {
		return QueueWorkflow{}, err
	}
	if !bound {
		return QueueWorkflow{}, errQueueWorkflowNotFound()
	}
	return binding, nil
}

func requireQueueExists(ctx context.Context, q queryer, queue string) error {
	var exists int
	if err := q.QueryRowContext(ctx, `SELECT 1 FROM task_queues WHERE prefix = ?`, queue).Scan(&exists); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return notFound("queue_not_found", "queue not found")
		}
		return err
	}
	return nil
}

func requireAgentsExist(snap AgentSnapshot, agents []string) error {
	for _, agent := range agents {
		if !snap.Exists(agent) {
			return &Error{
				Status: http.StatusBadRequest, Code: "agent_not_found",
				Msg: "agent pool member does not exist", Data: map[string]any{"agent": agent},
			}
		}
	}
	return nil
}

func agentPoolByName(ctx context.Context, q queryer, queue string, name string) (AgentPool, bool, error) {
	var pool AgentPool
	err := q.QueryRowContext(ctx, `
		SELECT id, queue_prefix, name, revision, created_at, updated_at
		FROM task_agent_pools WHERE queue_prefix = ? AND name = ?`, queue, name).Scan(
		&pool.ID, &pool.Queue, &pool.Name, &pool.Revision, &pool.CreatedAt, &pool.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return AgentPool{}, false, nil
	}
	if err != nil {
		return AgentPool{}, false, err
	}
	rows, err := q.QueryContext(ctx, `
		SELECT agent FROM task_agent_pool_members
		WHERE pool_id = ? ORDER BY position`, pool.ID)
	if err != nil {
		return AgentPool{}, false, err
	}
	defer rows.Close()
	pool.Agents = []string{}
	for rows.Next() {
		var agent string
		if err := rows.Scan(&agent); err != nil {
			return AgentPool{}, false, err
		}
		pool.Agents = append(pool.Agents, agent)
	}
	if err := rows.Err(); err != nil {
		return AgentPool{}, false, err
	}
	return pool, true, nil
}

func normalizePoolAgents(agents []string) []string {
	return normalizeOwners(agents)
}

func poolRevisionConflict(current AgentPool) error {
	return &Error{
		Status: http.StatusConflict, Code: "revision_conflict",
		Msg:  "agent pool was changed by another actor",
		Data: map[string]any{"current_revision": current.Revision, "current": current},
	}
}
