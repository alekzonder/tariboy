package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

var (
	ErrReferenceConflict = errors.New("agent reference version changed")
	ErrAgentChanged      = errors.New("agent missing or incarnation changed")
	ErrAgentRemoving     = errors.New("agent removal in progress")
)

// AgentReferences coordinates module holds with destructive operations.
// Share one instance across the store's writers, removal and restore paths.
type AgentReferences struct {
	st *Store

	mu       sync.Mutex
	removing map[string]*removalMarker
}

type removalMarker struct {
	done        chan struct{}
	incarnation string
	revision    uint64
}

func NewAgentReferences(st *Store) *AgentReferences {
	return &AgentReferences{st: st, removing: make(map[string]*removalMarker)}
}

// BeginRemoval serializes destructive operations for name. The caller defers
// the returned function through teardown. No lock is held during that work.
func (r *AgentReferences) BeginRemoval(ctx context.Context, name string) (func(), error) {
	for {
		r.mu.Lock()
		if err := ctx.Err(); err != nil {
			r.mu.Unlock()
			return nil, err
		}
		marker := r.removing[name]
		if marker == nil {
			marker = &removalMarker{done: make(chan struct{})}
			r.removing[name] = marker
			r.mu.Unlock()
			return sync.OnceFunc(func() {
				r.mu.Lock()
				delete(r.removing, name)
				close(marker.done)
				r.mu.Unlock()
			}), nil
		}
		r.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-marker.done:
		}
	}
}

// BindRestore records the destination while the caller owns BeginRemoval.
// The new incarnation becomes visible to registry readers only at commit.
func (r *AgentReferences) BindRestore(name, incarnation string, revision uint64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	marker := r.removing[name]
	if marker == nil || marker.incarnation != "" || !modproto.ValidAgentIncarnation(incarnation) {
		return errors.New("invalid agent restore reservation")
	}
	marker.incarnation, marker.revision = incarnation, revision
	return nil
}

// RestoreRevision returns the initial Goal revision only for a registry
// row created by this restore. An ordinary removal has no incarnation.
func (r *AgentReferences) RestoreRevision(name, incarnation string) *uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	marker := r.removing[name]
	if marker == nil || incarnation == "" || marker.incarnation != incarnation {
		return nil
	}
	revision := marker.revision
	return &revision
}

// Removing never waits for a removal's hooks, which may themselves be
// waiting for a patch to finish.
func (r *AgentReferences) Removing(name string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.removing[name] != nil
}

// CheckRemoval checks the durable holds after BeginRemoval has marked name.
// Removal checks the providers first. Forced restore only needs this check.
func (r *AgentReferences) CheckRemoval(ctx context.Context, name string) error {
	owner, err := r.FirstOwner(ctx, name)
	if err != nil {
		return err
	}
	if owner != "" {
		return fmt.Errorf("agent %s is referenced by module %s", name, owner)
	}
	return nil
}

// FirstOwner returns the first module holding name, or "" if there is none.
// After marking, use the single writer so a hold that passed Removing before
// the marker must commit or roll back before we decide to stop the agent.
func (r *AgentReferences) FirstOwner(ctx context.Context, name string) (string, error) {
	var owner string
	err := r.st.DB.QueryRowContext(ctx, `SELECT module FROM module_agent_references
		WHERE agent=? ORDER BY module COLLATE BINARY LIMIT 1`, name).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err == nil && owner == "" {
		return "", errors.New("invalid stored agent reference owner")
	}
	return owner, err
}

func referenceVersion(ctx context.Context, tx *sql.Tx, module string) (string, error) {
	// Scanning directly into a string would also accept a SQLite BLOB.
	var raw any
	var held bool
	err := tx.QueryRowContext(ctx, `SELECT
		(SELECT version FROM module_agent_reference_versions WHERE module=?),
		EXISTS(SELECT 1 FROM module_agent_references WHERE module=?)`, module, module).Scan(&raw, &held)
	if err != nil {
		return "", err
	}
	if raw == nil && !held {
		return "0", nil
	}
	version, ok := raw.(string)
	if !ok || !modproto.ValidAgentIncarnation(version) {
		return "", errors.New("missing or invalid stored agent reference version")
	}
	return version, nil
}

// Page reads the version, count and ordered slice in the same WAL snapshot.
// The byte limit can end a page before the requested row limit.
func (r *AgentReferences) Page(ctx context.Context, module string, offset int64, limit int, version string) (modproto.AgentReferencePage, error) {
	var page modproto.AgentReferencePage
	if module == "" || offset < 0 || limit < 1 || limit > modproto.MaxAgentReferences ||
		(offset > 0 || version != "") && !modproto.ValidAgentReferenceVersion(version) {
		return page, modproto.ErrInvalidAgentReference
	}
	tx, err := r.st.Reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return page, err
	}
	defer tx.Rollback()
	current, err := referenceVersion(ctx, tx, module)
	if err != nil {
		return page, err
	}
	if version != "" && current != version {
		return page, ErrReferenceConflict
	}
	var total int64
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM module_agent_references WHERE module=?`, module).Scan(&total); err != nil {
		return page, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT r.agent, i.incarnation FROM module_agent_references r
		LEFT JOIN agent_identities i ON i.name=r.agent AND typeof(i.incarnation)='text'
		WHERE r.module=? ORDER BY r.agent COLLATE BINARY LIMIT ? OFFSET ?`, module, limit, offset)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	pairs := make([]modproto.AgentReference, 0, limit)
	budget := modproto.AgentReferencePageBudget(current, total)
	for rows.Next() {
		var pair modproto.AgentReference
		if err := rows.Scan(&pair.Name, &pair.Incarnation); err != nil {
			return page, err
		}
		if pair.Validate() != nil {
			return page, errors.New("invalid stored agent reference")
		}
		if len(pairs) > 0 {
			budget-- // comma
		}
		budget -= pair.JSONSize()
		if budget < 0 {
			break
		}
		pairs = append(pairs, pair)
	}
	if err := rows.Err(); err != nil {
		return page, err
	}
	if offset < total && len(pairs) == 0 {
		return page, errors.New("agent reference page did not advance")
	}
	return modproto.AgentReferencePage{Version: current, Total: total, References: pairs}, nil
}

// Patch takes the single writer before calling admit. The admission callback
// may check a token lifetime but must release any locks before returning.
func (r *AgentReferences) Patch(ctx context.Context, module string, req modproto.AgentReferencePatch, admit func() error) (modproto.AgentReferenceResult, error) {
	var result modproto.AgentReferenceResult
	if module == "" {
		return result, modproto.ErrInvalidAgentReference
	}
	if err := req.Validate(); err != nil {
		return result, err
	}
	tx, err := r.st.DB.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	if admit != nil {
		if err := admit(); err != nil {
			return result, err
		}
	}
	version, err := referenceVersion(ctx, tx, module)
	if err != nil {
		return result, err
	}
	if req.Version != version {
		return result, ErrReferenceConflict
	}
	for _, pair := range req.Hold {
		if r.Removing(pair.Name) {
			return result, ErrAgentRemoving
		}
	}
	for _, pair := range req.Hold {
		if err := changeReference(ctx, tx, module, pair, true); err != nil {
			return result, err
		}
	}
	for _, pair := range req.Release {
		if err := changeReference(ctx, tx, module, pair, false); err != nil {
			return result, err
		}
	}

	// Even a no-op fences delayed patches against the previous version.
	var token [16]byte
	rand.Read(token[:])
	next := hex.EncodeToString(token[:])
	if _, err := tx.ExecContext(ctx, `INSERT INTO module_agent_reference_versions(module,version) VALUES (?,?)
		ON CONFLICT(module) DO UPDATE SET version=excluded.version`, module, next); err != nil {
		return result, err
	}
	if err := tx.Commit(); err != nil {
		return result, err
	}
	return modproto.AgentReferenceResult{Version: next}, nil
}

func changeReference(ctx context.Context, tx *sql.Tx, module string, pair modproto.AgentReference, hold bool) error {
	var id string
	err := tx.QueryRowContext(ctx, `SELECT i.incarnation FROM agents a
		LEFT JOIN agent_identities i ON i.name=a.name AND typeof(i.incarnation)='text'
		WHERE a.name=?`, pair.Name).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAgentChanged
	}
	if err != nil {
		return err
	}
	if !modproto.ValidAgentIncarnation(id) {
		return errors.New("invalid stored agent incarnation")
	}
	if id != pair.Incarnation {
		return ErrAgentChanged
	}
	if hold {
		_, err = tx.ExecContext(ctx, `INSERT INTO module_agent_references(module,agent) VALUES (?,?)
			ON CONFLICT(module,agent) DO NOTHING`, module, pair.Name)
	} else {
		_, err = tx.ExecContext(ctx, `DELETE FROM module_agent_references WHERE module=? AND agent=?`, module, pair.Name)
	}
	return err
}
