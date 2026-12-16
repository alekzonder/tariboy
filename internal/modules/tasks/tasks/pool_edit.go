package tasks

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const (
	rebindAgentPool = "rebind_agent_pool"
	deleteAgentPool = "delete_agent_pool"
)

type poolEdit struct {
	actor       Actor
	action, key string
	queue, name string
	agents      []string
	revision    int64
	snap        AgentSnapshot
}

func (e poolEdit) check(ctx context.Context, tx *sql.Tx) (AgentPool, error) {
	if e.action == deleteAgentPool {
		return e.checkDelete(ctx, tx)
	}
	return e.checkRebind(ctx, tx)
}

type poolWrite[T any] func(poolEdit, context.Context, *sql.Tx, AgentPool, string) (T, error)

// Both modes use the same local transaction. Only a private service needs
// reservations, serialized from snapshot capture through final cleanup.
func runPoolEdit[T any](ctx context.Context, c *core, e poolEdit, write poolWrite[T]) (T, error) {
	var zero T
	r := c.poolRefs
	if r != nil {
		if err := r.lock(ctx); err != nil {
			return zero, err
		}
		defer r.unlock()
	}
	if e.action == rebindAgentPool {
		snap, err := c.snapshot(ctx)
		if err != nil {
			if r != nil {
				r.invalidate()
			}
			return zero, err
		}
		e.snap = snap
	}
	if r == nil {
		return writePoolEdit(ctx, c, e, write, nil)
	}
	replayed, ok, affected, err := preflightPoolEdit[T](ctx, c, e)
	if err != nil || ok {
		var domain *Error
		if err != nil && !errors.As(err, &domain) {
			r.invalidate()
		}
		return replayed, err
	}
	if r.repair {
		if err := c.reconcilePoolReferencesLocked(ctx); err != nil {
			return zero, err
		}
	}
	if len(e.agents) > 0 {
		if err := r.patchLocked(ctx, affected[:len(e.agents)], nil); err != nil {
			return zero, err
		}
	}
	result, err := writePoolEdit(ctx, c, e, write, affected)
	// A failed commit or rollback leaves the outcome unknown. Leave every
	// hold in place until the next complete reconciliation.
	if r.version != "" && ctx.Err() == nil {
		if cleanupErr := c.releaseUnusedPoolReferencesLocked(ctx, affected); cleanupErr != nil {
			r.invalidate()
		}
	}
	if err != nil || ctx.Err() != nil {
		r.invalidate()
	}
	return result, err
}

func preflightPoolEdit[T any](ctx context.Context, c *core, e poolEdit) (T, bool, []modproto.AgentReference, error) {
	var zero T
	tx, err := c.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return zero, false, nil, err
	}
	defer tx.Rollback()
	if replayed, ok, err := readTaskIdempotency[T](ctx, tx, e.actor.Principal, e.action, e.key); err != nil || ok {
		return replayed, ok, nil, err
	}
	current, err := e.check(ctx, tx)
	if err != nil {
		return zero, false, nil, err
	}
	refs, err := e.references(ctx, tx, current)
	return zero, false, refs, err
}

func writePoolEdit[T any](ctx context.Context, c *core, e poolEdit, write poolWrite[T], affected []modproto.AgentReference) (T, error) {
	var zero T
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return zero, err
	}
	committed := false
	defer func() {
		if !committed {
			if err := tx.Rollback(); err != nil && c.poolRefs != nil {
				c.poolRefs.invalidate()
			}
		}
	}()
	if replayed, ok, err := readTaskIdempotency[T](ctx, tx, e.actor.Principal, e.action, e.key); err != nil || ok {
		return replayed, err
	}
	current, err := e.check(ctx, tx)
	if err != nil {
		return zero, err
	}
	if c.poolRefs != nil {
		refs, err := e.references(ctx, tx, current)
		if err != nil {
			return zero, err
		}
		if !slices.Equal(refs, affected) {
			return zero, errors.New("tasks pool identities changed during edit")
		}
	}
	now := c.now()
	result, err := write(e, ctx, tx, current, now)
	if err != nil {
		return zero, err
	}
	if c.poolRefs != nil {
		if err := savePoolIdentities(ctx, tx, affected, len(e.agents)); err != nil {
			return zero, err
		}
	}
	if err := writeTaskIdempotency(ctx, tx, e.actor.Principal, e.action, e.key, result, now); err != nil {
		return zero, err
	}
	if err := tx.Commit(); err != nil {
		if c.poolRefs != nil {
			c.poolRefs.invalidate()
		}
		return zero, err
	}
	committed = true
	c.signal()
	return result, nil
}

// Requested agents are normalized and distinct. Keep them first for the
// hold, then add only the remaining old names for deletion and cleanup.
func (e poolEdit) references(ctx context.Context, tx *sql.Tx, current AgentPool) ([]modproto.AgentReference, error) {
	requested := make(map[string]bool, len(e.agents))
	refs := make([]modproto.AgentReference, 0, len(e.agents)+len(current.Agents))
	for _, name := range e.agents {
		requested[name] = true
		view, _ := e.snap.View(name)
		ref := modproto.AgentReference{Name: name, Incarnation: view.Incarnation}
		saved, err := poolIdentityTx(ctx, tx, name)
		if err != nil {
			return nil, err
		}
		if ref.Validate() != nil || saved != "" && saved != ref.Incarnation {
			return nil, errors.New("tasks pool agent identity mismatch")
		}
		refs = append(refs, ref)
	}
	for _, name := range current.Agents {
		if requested[name] {
			continue
		}
		saved, err := poolIdentityTx(ctx, tx, name)
		if err != nil {
			return nil, err
		}
		if saved == "" {
			return nil, errors.New("missing tasks pool member identity")
		}
		refs = append(refs, modproto.AgentReference{Name: name, Incarnation: saved})
	}
	return refs, nil
}

func savePoolIdentities(ctx context.Context, tx *sql.Tx, affected []modproto.AgentReference, requested int) error {
	for _, ref := range affected[:requested] {
		if _, err := tx.ExecContext(ctx, `INSERT INTO pool_member_identities(agent,incarnation) VALUES (?,?)
			ON CONFLICT(agent) DO NOTHING`, ref.Name, ref.Incarnation); err != nil {
			return err
		}
	}
	for _, ref := range affected[requested:] {
		if _, err := tx.ExecContext(ctx, `DELETE FROM pool_member_identities WHERE agent=? AND NOT EXISTS
			(SELECT 1 FROM task_agent_pool_members WHERE agent=?)`, ref.Name, ref.Name); err != nil {
			return err
		}
	}
	return nil
}
