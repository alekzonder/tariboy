package tasks

import (
	"context"
	"database/sql"
)

// The external tests in package tasks_test import tasksmodule, which imports
// tasks. These hooks give them the internal fixtures.

// RequestFixture is requestFixture: DEV bound to requestDefinition and one
// task held by dev-1 in "develop".
var RequestFixture = requestFixture

// ServiceDB is the service's database handle.
func ServiceDB(s *Service) *sql.DB { return s.db }

// SetAgent is setAgent: SQL assignments to one agent's registry row.
var SetAgent = setAgent

// OldExhaustedBudget is the task budget check in SQL on ai_requests that
// Tasks ran before it read the spending through the module API
// (oracleExhaustedBudget), with a separate core usage store.
func OldExhaustedBudget(ctx context.Context, s *Service, core *sql.DB, key string) (BudgetBlock, bool, error) {
	return oracleExhaustedBudget(ctx, s.db, core, key)
}

// OldSubtreeSpend is the sum of a subtree's AI spending in SQL on
// ai_requests that Tasks ran before it read the spending through the module
// API (oracleSubtreeSpend), with a separate core usage store.
func OldSubtreeSpend(ctx context.Context, s *Service, core *sql.DB, id int64) (float64, error) {
	return oracleSubtreeSpend(ctx, s.db, core, id)
}

// CheckBudget is the decision the service makes now for key, its spending
// read through its ledger (checkBudget).
var CheckBudget = checkBudget
