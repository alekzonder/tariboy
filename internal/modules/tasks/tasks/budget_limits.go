package tasks

// The budgets of tasks are spending limits of the core: Tasks registers the
// limit of every task with a budget through the module API (Ledger) as the
// module's whole set, and keeps that set true as the tree changes. A command
// whose commit can change the set marks it changed (markLimitsChanged); the
// notification worker's next pass sends the set again (SyncBudgetLimits).
// The flag starts set, so the first pass of a process always sends it.

import (
	"context"
	"errors"
	"strconv"
	"time"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// LimitsRefusedRetry is how long after the core refused the set of limits
// (it answered with an error) SyncBudgetLimits waits before it sends the set
// again: a refused set is usually refused for its size and stays refused
// until the tree shrinks, so each attempt reads and sends the whole set and
// logs once. An unreachable core is not a refusal and is called again at
// once.
const LimitsRefusedRetry = time.Minute

// LimitsResyncInterval is the age of the last successful sync after which
// SyncBudgetLimits sends the set even if no writer marked it changed.
const LimitsResyncInterval = time.Hour

// budgetLimitLabel is the lease label of the AI proxy the task limits are
// over: the key of the task a request was made for.
const budgetLimitLabel = "task_id"

// subtreeValuesQuery reads, in one statement and so from one snapshot, each
// task of the CTE roots(id, depth) that rootsCTE defines, and every value
// of its subtree: the keys of the task and of its descendants and their old
// keys, as stored and without duplicates; ordered by depth, task and value.
// The limits Tasks registers (BudgetLimits) and the spending it sums
// (budgetChain, subtreeBudget) take their values from it, so they cannot
// disagree about what a subtree is.
func subtreeValuesQuery(rootsCTE string) string {
	return `
	WITH RECURSIVE ` + rootsCTE + `,
	sub(root, id) AS (
		SELECT id, id FROM roots
		UNION ALL SELECT sub.root, t.id FROM tasks t JOIN sub ON t.parent_id = sub.id)
	SELECT r.id, r.task_key, r.budget_usd, v.value FROM (
		SELECT sub.root AS root, t.task_key AS value FROM sub JOIN tasks t ON t.id = sub.id
		UNION SELECT sub.root, a.old_key FROM sub JOIN task_key_aliases a ON a.task_id = sub.id) v
	JOIN tasks r ON r.id = v.root JOIN roots o ON o.id = r.id
	ORDER BY o.depth, r.id, v.value`
}

// budgetLimitsQuery reads each task with a budget and every value of its
// limit.
var budgetLimitsQuery = subtreeValuesQuery(`roots(id, depth) AS (SELECT id, 0 FROM tasks WHERE budget_usd > 0)`)

// subtreeLevels runs a subtreeValuesQuery and returns one level per root,
// in the query's order, with its values and no spending.
func subtreeLevels(ctx context.Context, q queryer, query string, args ...any) ([]budgetLevel, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var levels []budgetLevel
	for rows.Next() {
		var l budgetLevel
		var value string
		if err := rows.Scan(&l.ID, &l.Key, &l.BudgetUSD, &value); err != nil {
			return nil, err
		}
		if len(levels) == 0 || levels[len(levels)-1].ID != l.ID {
			levels = append(levels, l)
		}
		last := &levels[len(levels)-1]
		last.Values = append(last.Values, value)
	}
	return levels, rows.Err()
}

// BudgetLimits returns the limit of every task with budget_usd > 0: over the
// keys and old keys of its subtree, at its budget. A closed task keeps its
// limit; a task with budget 0 has none. It reads with one query and holds
// no transaction afterwards.
func (s *Service) BudgetLimits(ctx context.Context) ([]modproto.AILimit, error) {
	levels, err := subtreeLevels(ctx, s.reader(), budgetLimitsQuery)
	if err != nil {
		return nil, err
	}
	limits := make([]modproto.AILimit, 0, len(levels))
	for _, l := range levels {
		limits = append(limits, modproto.AILimit{
			ID: "task:" + strconv.FormatInt(l.ID, 10), Label: budgetLimitLabel, Values: l.Values,
			LimitUSD: l.BudgetUSD, Message: "budget exceeded: task " + l.Key, Scope: "task:" + l.Key,
		})
	}
	return limits, nil
}

// SyncBudgetLimits replaces the module's limits when the set is marked
// changed, was never sent in this process, or was last sent
// LimitsResyncInterval ago; otherwise it calls nothing. The flag is cleared
// before the set is read, so a change committed during the call marks it
// again, and set again when the read or the call fails. An unreachable core
// (MailUnreachable) is called again by the next sync; a set the core refused
// is sent again no sooner than LimitsRefusedRetry later, and the syncs in
// between call nothing and return nil. It holds no transaction while it
// calls the core.
func (s *Service) SyncBudgetLimits(ctx context.Context) error {
	s.limitsMu.Lock()
	defer s.limitsMu.Unlock()
	now := s.clock()
	if !s.limitsSyncedAt.IsZero() && now.Sub(s.limitsSyncedAt) >= LimitsResyncInterval {
		s.limitsChanged.Store(true)
	}
	if now.Before(s.limitsRetryAt) || !s.limitsChanged.Swap(false) {
		return nil
	}
	limits, err := s.BudgetLimits(ctx)
	if err == nil {
		callCtx, cancel := MailContext(ctx)
		_, err = s.ledgerOrNone().SetAILimits(callCtx, limits)
		cancel()
	}
	var answer coreAnswerError
	switch {
	case err == nil:
		s.limitsSyncedAt, s.limitsRetryAt = now, time.Time{}
	case errors.As(err, &answer):
		s.limitsChanged.Store(true)
		s.limitsRetryAt = now.Add(LimitsRefusedRetry)
	default:
		s.limitsChanged.Store(true)
	}
	return err
}

// markLimitsChanged records that a commit may have changed the set of
// limits: a task created under a parent, a move, a requeue, an import, a
// purge or a budget change. It is called after the commit, before signal, so the
// worker's pass the signal wakes sends the set.
func (s *core) markLimitsChanged() { s.limitsChanged.Store(true) }

// RegistrationsConfirmed checks the result of a full startup pass. No other
// callers can enter the private service yet. A retry skipped after a refusal
// and a change committed during a PUT both leave the set unconfirmed.
func (s *Service) RegistrationsConfirmed() bool {
	s.limitsMu.Lock()
	defer s.limitsMu.Unlock()
	return !s.queueAddressesStale.Load() && !s.limitsSyncedAt.IsZero() && !s.limitsChanged.Load()
}
