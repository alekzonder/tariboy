package store

import "database/sql"

// Phase says which agent removal step deletes a table's rows.
type Phase int

const (
	// PhaseNone rows are not deleted by agent removal: they are kept or
	// removed by ON DELETE CASCADE.
	PhaseNone Phase = iota
	// PhaseCore rows are deleted by agent.Store.Delete.
	PhaseCore
	// PhaseData rows are deleted by agent.Store.PurgeAgentData.
	PhaseData
)

// AgentTable describes one table whose rows belong to a single agent.
type AgentTable struct {
	Name string
	// Where scopes rows to the agent with exactly one ? placeholder.
	Where string
	// DeleteWhere, when set, scopes the rows agent removal deletes instead of
	// Where, for a table whose backup holds more rows than removal deletes.
	DeleteWhere string
	// Scope prefixes the agent name bound to Where, e.g. "agent:" for budgets.
	Scope string
	// AgentCol is the direct agent column, "" when scoped indirectly.
	AgentCol string
	// OrderBy is the stable sort key of a backup dump.
	OrderBy string
	// MaskCols are blanked in a backup unless secrets are included.
	MaskCols []string
	Phase    Phase
	// Legacy marks a table whose rows belong to a module after handover; the
	// core only deletes them with the agent.
	Legacy bool
	// KeepOnRemove keeps the rows when agent rm runs without --purge: they
	// are the agent's history.
	KeepOnRemove bool
	// DeletedPart and KeptPart name the rows DeleteWhere deletes and the rows
	// it keeps, in a removal report.
	DeletedPart, KeptPart string
	// BackupOrder is the 1-based position in an agent backup; 0 = not backed up.
	BackupOrder int
}

// AgentTables is the single registry of agent-owned tables, in deletion order.
// A new table keyed by an agent needs a row here (or an exemption with a reason
// in the schema test).
var AgentTables = []AgentTable{
	{Name: "iterations", Where: "agent = ?", AgentCol: "agent", OrderBy: "id", Phase: PhaseCore, KeepOnRemove: true, BackupOrder: 2},
	{Name: "secrets", Where: "agent = ?", AgentCol: "agent", OrderBy: "key", MaskCols: []string{"value"}, Phase: PhaseCore, BackupOrder: 4},
	{Name: "agent_budgets", Where: "agent_name = ?", AgentCol: "agent_name", Phase: PhaseCore},
	{Name: "agents", Where: "name = ?", AgentCol: "name", OrderBy: "name", Phase: PhaseCore, BackupOrder: 1},
	{Name: "task_agent_goals", Where: "agent = ?", AgentCol: "agent", OrderBy: "agent", Phase: PhaseCore, BackupOrder: 5},
	{Name: "schedules", Where: "agent = ?", AgentCol: "agent", OrderBy: "id", Phase: PhaseData, BackupOrder: 6},
	// The scripts module owns the three script tables (store.LegacyModuleTables):
	// it imports their rows once, and backs up and removes its own data. The
	// core only deletes their rows with the agent; a backup holds them in the
	// module's section.
	{Name: "scripts", Where: "agent = ?", AgentCol: "agent", OrderBy: "id", Phase: PhaseData, Legacy: true},
	{Name: "script_result_outbox", Where: "agent = ?", AgentCol: "agent", OrderBy: "idempotency_key", Phase: PhaseData, Legacy: true},
	{Name: "ai_requests", Where: "agent = ?", AgentCol: "agent", OrderBy: "id", Phase: PhaseData, KeepOnRemove: true, BackupOrder: 3},
	{Name: "retention_policies", Where: "agent = ?", AgentCol: "agent", Phase: PhaseData},
	{Name: "budgets", Where: "scope = ?", Scope: "agent:", Phase: PhaseData},
	// script_runs go with their scripts by ON DELETE CASCADE.
	{Name: "script_runs", Where: "agent = ?", AgentCol: "agent", OrderBy: "id", Legacy: true},
	// A backup holds the agent's inbox, archive and sent letters; removal
	// deletes the letters to the agent and keeps the ones it sent, which sit
	// in other mailboxes.
	{Name: "mail", Where: "('agent:' || ?) IN (recipient, sender)", DeleteWhere: "recipient = 'agent:' || ?",
		OrderBy: "seq", Phase: PhaseData, BackupOrder: 10, DeletedPart: "inbox", KeptPart: "sent"},
}

// DeleteAgentRows deletes the agent's rows from every registry table of phase,
// in registry order, and returns the rows deleted per table.
func DeleteAgentRows(tx *sql.Tx, name string, phase Phase) (map[string]int64, error) {
	deleted := map[string]int64{}
	for _, at := range AgentTables {
		if at.Phase != phase || phase == PhaseNone {
			continue
		}
		n, err := deleteAgentTableRows(tx, at, name)
		if err != nil {
			return nil, err
		}
		deleted[at.Name] = n
	}
	return deleted, nil
}

func deleteAgentTableRows(tx *sql.Tx, at AgentTable, name string) (int64, error) {
	where := at.Where
	if at.DeleteWhere != "" {
		where = at.DeleteWhere
	}
	res, err := tx.Exec(`DELETE FROM `+at.Name+` WHERE `+where, at.Scope+name)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// CountAgentRows counts the agent's rows that agent removal can delete, in
// every PhaseCore and PhaseData table.
func CountAgentRows(db *sql.DB, name string) (int64, error) {
	var total int64
	for _, at := range AgentTables {
		if at.Phase == PhaseNone {
			continue
		}
		where := at.Where
		if at.DeleteWhere != "" {
			where = at.DeleteWhere
		}
		var n int64
		if err := db.QueryRow(`SELECT COUNT(*) FROM `+at.Name+` WHERE `+where, at.Scope+name).Scan(&n); err != nil {
			return 0, err
		}
		total += n
	}
	return total, nil
}

// IterationTable is a table whose rows retention prunes with one iteration.
type IterationTable struct {
	Name string
	// Where scopes rows to the iteration id with exactly one ? placeholder.
	Where string
}

// IterationTables are pruned per iteration, in deletion order.
var IterationTables = []IterationTable{
	{Name: "ai_requests", Where: "iteration = ?"},
	{Name: "iterations", Where: "id = ?"},
}
