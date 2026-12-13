package tasks

import (
	"context"
	"math"
)

// The task budget check as Tasks ran it in SQL on ai_requests before it read
// the spending through the module API. The tests keep it as an independent
// oracle: the limits Tasks registers and the spending it reads through the
// core must decide as it did.

// oracleSubtreeSpend sums the cost of every AI request of the task, its
// descendants, and their old keys.
func oracleSubtreeSpend(ctx context.Context, q, core queryer, taskID int64) (float64, error) {
	// Keep both halves independent of the service and ailimits. Pass the
	// recursive query's set across in one value even for very large trees.
	var keys string
	err := q.QueryRowContext(ctx, `
		WITH RECURSIVE sub(id) AS (
			SELECT ? UNION ALL SELECT t.id FROM tasks t JOIN sub ON t.parent_id = sub.id)
		SELECT json_group_array(task_key) FROM (
			SELECT t.task_key FROM tasks t JOIN sub ON sub.id = t.id
			UNION SELECT a.old_key FROM task_key_aliases a JOIN sub ON sub.id = a.task_id)`, taskID).Scan(&keys)
	if err != nil {
		return 0, err
	}
	var spent float64
	err = core.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(cost_usd), 0) FROM ai_requests
		WHERE task_id IN (SELECT value FROM json_each(?))`, keys).Scan(&spent)
	return math.Round(spent*1e6) / 1e6, err
}

// oracleExhaustedBudget returns the nearest task, from the task of key up to
// its root, whose limit its subtree spent.
func oracleExhaustedBudget(ctx context.Context, q, core queryer, key string) (BudgetBlock, bool, error) {
	key = NormalizeKey(key)
	rows, err := q.QueryContext(ctx, `
		WITH RECURSIVE up(id, depth) AS (
			SELECT id, 0 FROM tasks
			WHERE task_key = ? OR id = (SELECT task_id FROM task_key_aliases WHERE old_key = ?)
			UNION ALL SELECT t.parent_id, up.depth + 1 FROM tasks t JOIN up ON t.id = up.id
			WHERE t.parent_id IS NOT NULL)
		SELECT t.id, t.task_key, t.budget_usd FROM up JOIN tasks t ON t.id = up.id
		WHERE t.budget_usd > 0 ORDER BY up.depth`, key, key)
	if err != nil {
		return BudgetBlock{}, false, err
	}
	type limited struct {
		id    int64
		block BudgetBlock
	}
	var limits []limited
	for rows.Next() {
		var l limited
		if err := rows.Scan(&l.id, &l.block.Key, &l.block.BudgetUSD); err != nil {
			rows.Close()
			return BudgetBlock{}, false, err
		}
		limits = append(limits, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return BudgetBlock{}, false, err
	}
	for _, l := range limits {
		if l.block.SpentUSD, err = oracleSubtreeSpend(ctx, q, core, l.id); err != nil {
			return BudgetBlock{}, false, err
		}
		if l.block.SpentUSD >= l.block.BudgetUSD {
			return l.block, true, nil
		}
	}
	return BudgetBlock{}, false, nil
}

// checkBudget is the decision the service makes now for key: the chain read
// on the reader, its spending read through the ledger, the pure check.
func checkBudget(ctx context.Context, svc *Service, key string) (BudgetBlock, bool, error) {
	levels, err := svc.budgetChain(ctx, key)
	if err == nil {
		err = svc.spendOf(ctx, levels)
	}
	if err != nil {
		return BudgetBlock{}, false, err
	}
	block, over := exhaustedBudget(levels)
	return block, over, nil
}
