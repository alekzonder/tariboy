package tasksmodule

import (
	"context"
	"database/sql"
	"errors"

	"github.com/alekzonder/tariboy/internal/modproto"
)

// Read the frozen registry only after loading every table, with no checked-out
// connection. A ready copy awaiting confirmations can only be verified, never
// repaired from a later agent with the same name.
func (db *database) prepareHandoverPools(ctx context.Context, core handoverCore, ready bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	agents, err := core.Agents(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || agents == nil {
		return errors.New("cannot read tasks handover agents")
	}
	if !ready {
		return db.finalizeHandover(ctx, agents)
	}
	tx, err := db.reader.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("cannot verify tasks handover pool identities")
	}
	defer tx.Rollback()
	return handoverPoolIdentities(ctx, tx, agents, true)
}

func handoverPoolIdentities(ctx context.Context, tx *sql.Tx, agents []modproto.AgentView, ready bool) error {
	projected := make(map[string]string, len(agents))
	for _, view := range agents {
		ref := modproto.AgentReference{Name: view.Name, Incarnation: view.Incarnation}
		if ref.Validate() != nil || projected[ref.Name] != "" {
			return errors.New("invalid tasks handover agent projection")
		}
		projected[ref.Name] = ref.Incarnation
	}
	// A full join also exposes a saved identity without a membership. Its
	// NULL member name fails the scan. Before readiness no identity may exist.
	rows, err := tx.QueryContext(ctx, `
		SELECT m.agent,i.incarnation
		FROM (SELECT DISTINCT agent FROM task_agent_pool_members) m
		FULL JOIN pool_member_identities i ON i.agent=m.agent`)
	if err != nil {
		return errors.New("cannot read tasks handover pool identities")
	}
	defer rows.Close()
	var members []string
	for rows.Next() {
		var name string
		// Preserve the driver's storage class. Scanning as a string would
		// also accept a damaged BLOB containing the same bytes.
		var saved any
		if rows.Scan(&name, &saved) != nil || projected[name] == "" {
			return errors.New("missing tasks handover pool member")
		}
		if (ready && saved != projected[name]) || (!ready && saved != nil) {
			return errors.New("inconsistent tasks handover pool identity")
		}
		if !ready {
			members = append(members, name)
		}
	}
	if rows.Err() != nil {
		return errors.New("cannot read tasks handover pool identities")
	}
	for _, name := range members {
		if _, err := tx.ExecContext(ctx, "INSERT INTO pool_member_identities(agent,incarnation) VALUES(?,?)", name, projected[name]); err != nil {
			return errors.New("cannot save tasks handover pool identity")
		}
	}
	return nil
}
