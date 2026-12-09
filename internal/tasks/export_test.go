package tasks

import (
	"context"
	"database/sql"
)

// The external tests in this directory (package tasks_test) import taskgoal,
// which imports tasks; these hooks give them the internal fixtures.

// RequestFixture is requestFixture: DEV bound to requestDefinition and one
// task held by dev-1 in "develop".
var RequestFixture = requestFixture

// ServiceDB is the service's database handle.
func ServiceDB(s *Service) *sql.DB { return s.db }

// SetAgent is setAgent: SQL assignments to one agent's registry row.
var SetAgent = setAgent

// AgentGoalTaskKey is agentGoalTaskKey: the agent's current Goal task key.
var AgentGoalTaskKey = agentGoalTaskKey

// OldExhaustedBudget is the task budget check in SQL on ai_requests that
// Tasks ran before it read the spending through the module API
// (oracleExhaustedBudget), over the service's database.
func OldExhaustedBudget(ctx context.Context, s *Service, key string) (BudgetBlock, bool, error) {
	return oracleExhaustedBudget(ctx, s.db, key)
}

// OldSubtreeSpend is the sum of a subtree's AI spending in SQL on
// ai_requests that Tasks ran before it read the spending through the module
// API (oracleSubtreeSpend), over the service's database.
func OldSubtreeSpend(ctx context.Context, s *Service, id int64) (float64, error) {
	return oracleSubtreeSpend(ctx, s.db, id)
}

// CheckBudget is the decision the service makes now for key, its spending
// read through its ledger (checkBudget).
var CheckBudget = checkBudget
