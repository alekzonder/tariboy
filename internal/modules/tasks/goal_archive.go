package tasksmodule

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

type goalArchive struct {
	store  *GoalStore
	agents *modkit.Client
}

// Only the two-store fixture installs these hooks. Embedded Tasks backs up
// its shared table through the core table registry.
func (r *Runtime) privateGoalHooks() (map[string]modkit.HookFunc, error) {
	if r.goalStore == nil || !r.goalStore.private || r.goalStore.readiness == nil || r.iterationEvents == nil {
		return nil, modkit.ErrCoreNotReady
	}
	agents, err := modkit.NewStrictGoalReader(r.iterationEvents.Core)
	if err != nil {
		return nil, err
	}
	a := goalArchive{r.goalStore, agents}
	return a.hooks(), nil
}

func (a goalArchive) hooks() map[string]modkit.HookFunc {
	return map[string]modkit.HookFunc{
		modproto.HookAgentExport: a.export,
		modproto.HookAgentImport: a.importAgent,
	}
}

type archivedGoal struct {
	Key      string `json:"current_task_key"`
	Delivery string `json:"last_delivery_at"`
}

func (a goalArchive) export(ctx context.Context, body json.RawMessage) (any, error) {
	var req modproto.ExportRequest
	if json.Unmarshal(body, &req) != nil || !modproto.ValidAgentName(req.Agent) {
		return nil, errors.New("invalid Goal export request")
	}
	ctx, err := a.store.captureOwner(ctx)
	if err != nil {
		return nil, err
	}
	v, err := a.agents.Agent(ctx, req.Agent)
	if err != nil {
		return nil, err
	}
	if v.Name != req.Agent {
		return nil, errGoalOwnerChanged
	}
	tx, err := a.store.beginGoalTx(ctx, v, true)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	state, found, err := readGoalState(ctx, tx, v)
	if err != nil {
		return nil, err
	}
	if !found {
		return modproto.ExportResponse{Data: json.RawMessage(`{}`)}, nil
	}
	data, err := json.Marshal(archivedGoal{state.CurrentTaskKey, state.LastDeliveryAt})
	return modproto.ExportResponse{Data: data}, err
}

func decodeArchivedGoal(data json.RawMessage) (*archivedGoal, error) {
	invalid := errors.New("invalid archived Goal")
	if !json.Valid(data) {
		return nil, invalid
	}
	fields := modproto.ExactJSONFields(data, "current_task_key", "last_delivery_at")
	if fields == nil {
		return nil, invalid
	}
	if len(fields) == 0 {
		return nil, nil
	}
	var pair archivedGoal
	if len(fields) != 2 || json.Unmarshal(data, &pair) != nil {
		return nil, invalid
	}
	if pair.Delivery != "" {
		if _, err := modkit.ParseStoredTime(pair.Delivery); err != nil {
			return nil, invalid
		}
	}
	return &pair, nil
}

func (a goalArchive) importAgent(ctx context.Context, body json.RawMessage) (any, error) {
	var req modproto.ImportRequest
	if json.Unmarshal(body, &req) != nil || !modproto.ValidAgentName(req.Agent) || !modproto.ValidAgentIncarnation(req.Incarnation) {
		return nil, errors.New("invalid Goal import request")
	}
	pair, err := decodeArchivedGoal(req.Data)
	if err != nil {
		return nil, err
	}
	ctx, err = a.store.readiness.Admit(ctx)
	if err != nil {
		return nil, err
	}
	before, err := a.store.snapshot(ctx)
	if err != nil {
		return nil, err
	}
	v, err := a.agents.Agent(ctx, req.Agent)
	if err != nil {
		return nil, err
	}
	if v.Name != req.Agent || v.Incarnation != req.Incarnation || v.RestoreRevision == nil {
		return nil, errGoalOwnerChanged
	}
	if err := a.store.bindArchive(ctx, before, v, pair); err != nil {
		return nil, err
	}
	a.store.enqueue(v.Name)
	return struct{}{}, nil
}

func (s *GoalStore) bindArchive(ctx context.Context, before goalSnapshot, v modproto.AgentView, pair *archivedGoal) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.readiness.Check(ctx); err != nil {
		return err
	}
	current, err := goalSnapshotTx(ctx, tx)
	if err != nil {
		return err
	}
	// Valid bindings always have a nonempty incarnation. The zero value
	// represents absence, and the epoch fences removal back to absence.
	owner := current.bindings[v.Name]
	if current.epoch != before.epoch || owner != before.bindings[v.Name] || owner.incarnation == v.Incarnation {
		return errGoalOwnerChanged
	}
	if err := replaceArchivedGoal(ctx, tx, v, pair); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE goal_owner_epoch SET generation=generation+1 WHERE singleton=1"); err != nil {
		return err
	}
	if err := s.readiness.Check(ctx); err != nil {
		return err
	}
	return tx.Commit()
}

func replaceArchivedGoal(ctx context.Context, tx *sql.Tx, v modproto.AgentView, pair *archivedGoal) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO goal_owners(agent,incarnation,event_after,applied_revision) VALUES (?,?,?,?)
 ON CONFLICT(agent) DO UPDATE SET incarnation=excluded.incarnation,event_after=excluded.event_after,
 applied_revision=excluded.applied_revision,completion_seq=0,completion_id=''`, v.Name, v.Incarnation, v.EventAfter, *v.RestoreRevision)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM task_agent_goals WHERE agent=?", v.Name); err != nil {
		return err
	}
	if pair != nil {
		_, err = tx.ExecContext(ctx, `INSERT INTO task_agent_goals(agent,current_task_key,last_delivery_at) VALUES (?,?,?)`, v.Name, pair.Key, pair.Delivery)
	}
	return err
}
