package tasksmodule

import (
	"context"
	"database/sql"
	"errors"

	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// NewPrivateGoalStore requires both local pools. Shared mode uses NewGoalStore.
func NewPrivateGoalStore(db, read *sql.DB) (*GoalStore, error) {
	if db == nil || read == nil {
		return nil, errors.New("missing private Goal store dependency")
	}
	return &GoalStore{db: db, read: read, private: true}, nil
}

var errGoalRestoring = errors.New("private Goal restore in progress")
var errGoalOwnerChanged = errors.New("private Goal owner changed")

// A delayed operation takes its generation before fetching any remote views.
// Reuse that token on every transaction, even if a restore retained the ID.
func (s *GoalStore) captureOwner(ctx context.Context) (context.Context, error) {
	if s == nil || !s.private {
		return ctx, nil
	}
	ctx, err := s.readiness.Admit(ctx)
	if err != nil {
		return ctx, err
	}
	return s.captureEvent(ctx)
}

// Check the binding separately from the revision so an ordered event can
// precede a later toggle. Missing metadata is never proof of replacement.
func (s *GoalStore) ownerRevisionTx(ctx context.Context, tx *sql.Tx, v modproto.AgentView) (uint64, error) {
	// Leave marked events at the cursor. An independent retry must read
	// a fresh view instead of forcing an immediate recovery loop.
	if v.RestoreRevision != nil {
		return 0, errGoalRestoring
	}
	epoch := tasks.CapturedGoalGeneration(ctx)
	if epoch == nil || !s.private || !modproto.ValidAgentName(v.Name) || !modproto.ValidAgentIncarnation(v.Incarnation) || v.EventAfter < 0 {
		return 0, errGoalOwnerChanged
	}
	var generation tasks.GoalGeneration
	var incarnation string
	var boundary int64
	var revision uint64
	err := tx.QueryRowContext(ctx, `SELECT generation,incarnation,event_after,applied_revision FROM goal_owners,goal_owner_epoch
		WHERE singleton=1 AND agent=?`, v.Name).Scan(&generation, &incarnation, &boundary, &revision)
	if err != nil {
		return 0, err
	}
	if !modproto.ValidAgentIncarnation(incarnation) || boundary < 0 || generation < 0 {
		return 0, errors.New("invalid private Goal owner metadata")
	}
	if incarnation != v.Incarnation || boundary != v.EventAfter {
		return 0, tasks.ErrGoalLifetimeChanged
	}
	// Another agent may have changed. Retry with a new snapshot without
	// concluding that this recipient is obsolete.
	if generation != *epoch {
		return 0, errGoalOwnerChanged
	}
	return revision, nil
}

func (s *GoalStore) checkOwnerTx(ctx context.Context, tx *sql.Tx, v modproto.AgentView) error {
	if err := s.readiness.Check(ctx); err != nil {
		return err
	}
	revision, err := s.ownerRevisionTx(ctx, tx, v)
	if err != nil {
		return err
	}
	if revision != v.GoalConfigRevision {
		return errGoalOwnerChanged
	}
	return nil
}

// beginGoalTx also fences a standalone operation that waited for the writer.
func (s *GoalStore) beginGoalTx(ctx context.Context, v modproto.AgentView, readOnly bool) (*sql.Tx, error) {
	ctx, err := s.captureOwner(ctx)
	if err != nil {
		return nil, err
	}
	db := s.db
	if readOnly {
		db = s.read
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: readOnly})
	if err != nil {
		return nil, err
	}
	if s.private {
		if err := s.checkOwnerTx(ctx, tx, v); err != nil {
			tx.Rollback()
			return nil, err
		}
	}
	return tx, nil
}

// Do not accept a successful remote result from a superseded operation.
func (s *GoalStore) recheckOwner(ctx context.Context, v modproto.AgentView) error {
	if s == nil || !s.private {
		return nil
	}
	tx, err := s.beginGoalTx(ctx, v, true)
	if err != nil {
		return err
	}
	return tx.Rollback()
}
