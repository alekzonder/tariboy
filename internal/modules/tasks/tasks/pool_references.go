package tasks

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

// PoolReferenceClient reads the complete set and conditionally updates it
// one batch at a time. Both calls run without a checked-out SQL connection.
type PoolReferenceClient interface {
	AgentReferences(context.Context) (modproto.AgentReferencePage, error)
	PatchAgentReferences(context.Context, modproto.AgentReferencePatch) (modproto.AgentReferenceResult, error)
}

// GoalOwnerRevision validates the captured generation and agent lifetime in
// the supplied transaction. No core call or new connection is allowed.
type GoalOwnerRevision func(context.Context, *sql.Tx, modproto.AgentView) (uint64, error)

// ErrGoalLifetimeChanged indicates a superseded recipient. Operational errors
// and missing metadata are returned separately and must be retried.
var ErrGoalLifetimeChanged = errors.New("private Goal lifetime changed")

type poolReferenceState struct {
	ownerRevision GoalOwnerRevision
	client        PoolReferenceClient
	membership    chan struct{}
	version       string
	repair        bool
}

func (r *poolReferenceState) lock(ctx context.Context) error {
	select {
	case r.membership <- struct{}{}:
		if err := ctx.Err(); err != nil {
			r.unlock()
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *poolReferenceState) unlock() { <-r.membership }

func (r *poolReferenceState) invalidate() { r.version, r.repair = "", true }

// InitPoolReferences binds a fresh private service before use. Do not serve
// from it unless the initial reconciliation succeeds.
func (s *Service) InitPoolReferences(ctx context.Context, client PoolReferenceClient, ownerRevision GoalOwnerRevision) error {
	if s.agentSource == nil {
		return errNoAgentSource
	}
	if s.db == nil || s.read == nil || client == nil || s.poolRefs != nil || ownerRevision == nil {
		return errors.New("invalid tasks pool reference configuration")
	}
	if _, err := CaptureGoalGeneration(ctx, s.read); err != nil {
		return err
	}
	s.poolRefs = &poolReferenceState{client: client, ownerRevision: ownerRevision, membership: make(chan struct{}, 1), repair: true}
	return s.ReconcilePoolReferences(ctx)
}

// ReconcilePoolReferences establishes a new confirmed version, including
// when no membership changed since the previous start.
func (s *Service) ReconcilePoolReferences(ctx context.Context) error {
	if s.poolRefs == nil {
		return errors.New("tasks pool references not configured")
	}
	if err := s.poolRefs.lock(ctx); err != nil {
		return err
	}
	defer s.poolRefs.unlock()
	return s.reconcilePoolReferencesLocked(ctx)
}

func (c *core) reconcilePoolReferencesLocked(ctx context.Context) error {
	r := c.poolRefs
	r.invalidate()
	for attempt := 1; ; attempt++ {
		err := c.reconcilePoolPass(ctx)
		if err == nil {
			r.repair = false
			return nil
		}
		r.invalidate()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Only a definite version conflict permits another attempt. Rebuild
		// both sets from scratch, never reuse a release with a new version.
		var ce *modkit.CoreError
		if attempt == 3 || !errors.As(err, &ce) || ce.Status != http.StatusConflict || ce.Code != modproto.CodeReferenceConflict {
			return err
		}
	}
}

func (c *core) reconcilePoolPass(ctx context.Context) error {
	members, err := c.poolMemberIdentities(ctx)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	views, err := c.agentSource.Agents(ctx)
	if err != nil {
		return errors.New("cannot read tasks pool agents")
	}
	projected, err := PoolAgentIdentities(views)
	if err != nil {
		return err
	}
	for _, ref := range members {
		if projected[ref.Name] != ref.Incarnation {
			return errors.New("tasks pool agent missing or replaced")
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	r := c.poolRefs
	set, err := r.client.AgentReferences(ctx)
	if err != nil {
		return err
	}
	hold, release, err := poolReferenceDelta(members, set, projected)
	if err != nil {
		return err
	}
	r.version = set.Version
	// An empty patch fences an older release that may still be in flight.
	if len(release) == 0 {
		return r.patchLocked(ctx, hold, nil)
	}
	if len(hold) > 0 {
		if err := r.patchLocked(ctx, hold, nil); err != nil {
			return err
		}
	}
	return r.patchLocked(ctx, nil, release)
}

// One statement gives a single snapshot. A full join exposes both missing
// identities and orphaned ones. Read the driver's original storage classes
// so a BLOB with identical bytes cannot pass as a name or incarnation.
func (c *core) poolMemberIdentities(ctx context.Context) ([]modproto.AgentReference, error) {
	rows, err := c.read.QueryContext(ctx, `
		SELECT m.agent,i.incarnation
		FROM (SELECT DISTINCT agent FROM task_agent_pool_members) m
		FULL JOIN pool_member_identities i ON i.agent=m.agent
		ORDER BY m.agent COLLATE BINARY`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var members []modproto.AgentReference
	for rows.Next() {
		var name, id any
		if err := rows.Scan(&name, &id); err != nil {
			return nil, err
		}
		var ref modproto.AgentReference
		ref.Name, _ = name.(string)
		ref.Incarnation, _ = id.(string)
		if ref.Validate() != nil {
			return nil, errors.New("invalid tasks pool member identity")
		}
		members = append(members, ref)
	}
	return members, rows.Err()
}

// PoolAgentIdentities validates the raw registry before reconciliation.
// Indexing the snapshot first would hide duplicate agents.
func PoolAgentIdentities(views []modproto.AgentView) (map[string]string, error) {
	if views == nil {
		return nil, errors.New("missing tasks pool agents")
	}
	projected := make(map[string]string, len(views))
	for _, view := range views {
		ref := modproto.AgentReference{Name: view.Name, Incarnation: view.Incarnation}
		if ref.Validate() != nil || projected[ref.Name] != "" {
			return nil, errors.New("invalid tasks pool agent projection")
		}
		projected[ref.Name] = ref.Incarnation
	}
	return projected, nil
}

// Merge the two sorted sets by name. A changed incarnation is never a
// release followed by a hold, even if other rows could be repaired.
func poolReferenceDelta(members []modproto.AgentReference, set modproto.AgentReferencePage, projected map[string]string) (hold, release []modproto.AgentReference, err error) {
	if !modproto.ValidAgentReferenceVersion(set.Version) || set.Version == "0" && set.Total != 0 ||
		set.References == nil || set.Total != int64(len(set.References)) {
		return nil, nil, errors.New("incomplete tasks pool references")
	}
	for i, ref := range set.References {
		if projected[ref.Name] != ref.Incarnation || ref.Validate() != nil || i > 0 && set.References[i-1].Name >= ref.Name {
			return nil, nil, errors.New("invalid tasks pool references")
		}
		for len(members) > 0 && members[0].Name < ref.Name {
			hold = append(hold, members[0])
			members = members[1:]
		}
		if len(members) == 0 || members[0].Name != ref.Name {
			release = append(release, ref)
			continue
		}
		if members[0] != ref {
			return nil, nil, errors.New("tasks pool reference identity mismatch")
		}
		members = members[1:]
	}
	return append(hold, members...), release, nil
}

// patchLocked applies one direction (or an empty confirmation), advancing
// only from synchronous, confirmed replies while holding membership.
func (r *poolReferenceState) patchLocked(ctx context.Context, hold, release []modproto.AgentReference) (err error) {
	defer func() {
		if err != nil {
			r.invalidate()
		}
	}()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		batch, err := modkit.AgentReferenceBatch(modproto.AgentReferencePatch{Version: r.version, Hold: hold, Release: release})
		if err != nil {
			return err
		}
		res, err := r.client.PatchAgentReferences(ctx, batch)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		if !modproto.ValidAgentReferenceVersion(res.Version) || res.Version == "0" || res.Version == r.version {
			return errors.New("unconfirmed tasks pool reference patch")
		}
		r.version = res.Version
		hold, release = hold[len(batch.Hold):], release[len(batch.Release):]
		if len(hold)+len(release) == 0 {
			return nil
		}
	}
}

// One parameter keeps these indexed lookups independent of pool and batch
// sizes. Check both storage classes so damage cannot hide a live membership
// from a text lookup. Only an absent member and absent ID return ("", nil).
func poolIdentityTx(ctx context.Context, tx *sql.Tx, name string) (string, error) {
	var member, blob bool
	var raw any
	err := tx.QueryRowContext(ctx, `SELECT
		EXISTS(SELECT 1 FROM task_agent_pool_members WHERE agent=?1),
		(SELECT incarnation FROM pool_member_identities WHERE agent=?1),
		EXISTS(SELECT 1 FROM task_agent_pool_members WHERE agent=CAST(?1 AS BLOB)) OR
		EXISTS(SELECT 1 FROM pool_member_identities WHERE agent=CAST(?1 AS BLOB))`, name).Scan(&member, &raw, &blob)
	if err != nil {
		return "", err
	}
	if !blob && !member && raw == nil {
		return "", nil
	}
	id, _ := raw.(string)
	ref := modproto.AgentReference{Name: name, Incarnation: id}
	if blob || !member || ref.Validate() != nil {
		return "", errors.New("invalid tasks pool member identity")
	}
	return id, nil
}

var errWorkflowGoalChanged = errors.New("workflow Goal changed during holder selection")

// Only pre-write checks can signal a retry. The caller must release the
// writer successfully before a new registry load.
func rollbackGoalChange(ctx context.Context, tx *sql.Tx, err error) error {
	if errors.Is(err, errWorkflowGoalChanged) {
		if rollbackErr := tx.Rollback(); rollbackErr != nil {
			if errors.Is(rollbackErr, sql.ErrTxDone) && ctx.Err() != nil {
				return ctx.Err()
			}
			return rollbackErr
		}
	}
	return err
}

// A pool may have been rebound to a replacement between snapshot capture
// and this transaction. Historical holders are preferences by name only.
func (c *core) checkPoolIdentityTx(ctx context.Context, tx *sql.Tx, snap AgentSnapshot, name string) error {
	if c.poolRefs == nil {
		return nil
	}
	saved, err := poolIdentityTx(ctx, tx, name)
	if err != nil {
		return err
	}
	view, ok := snap.View(name)
	if !ok || saved == "" || saved != view.Incarnation {
		return errors.New("tasks pool agent identity mismatch")
	}
	key, err := c.privateGoalTx(ctx, tx, snap, name)
	if err != nil {
		return err
	}
	if key != snap.CurrentGoal(name) {
		return errWorkflowGoalChanged
	}
	return nil
}

func (c *core) releaseUnusedPoolReferencesLocked(ctx context.Context, affected []modproto.AgentReference) error {
	if len(affected) == 0 {
		return nil
	}
	tx, err := c.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var release []modproto.AgentReference
	for _, ref := range affected {
		saved, err := poolIdentityTx(ctx, tx, ref.Name)
		if err != nil {
			return err
		}
		if saved == "" {
			release = append(release, ref)
		} else if saved != ref.Incarnation {
			return errors.New("tasks pool member identity changed")
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if len(release) == 0 {
		return nil
	}
	return c.poolRefs.patchLocked(ctx, nil, release)
}
