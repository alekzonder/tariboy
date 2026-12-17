package tasks

// Task budgets: a customer's USD limit on the AI spending of a task and its
// subtree. Each budget is a spending limit of the core (budget_limits.go);
// the AI proxy refuses a request of a task under an exhausted limit and
// writes the event ai.limit.exhausted, and the tasks module's follower calls
// HandleBudgetExhausted, which pauses a workflow task or blocks a flexible
// one.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// PauseBudgetExhausted is the pause reason of a workflow task whose budget,
// or the budget of an ancestor, is spent.
const PauseBudgetExhausted = "budget_exhausted"

// budgetActor authors the comment that tells the customer a flexible task
// was blocked by its budget.
const budgetActor = "system:budget"

// BudgetBlock is the task whose limit refuses a request: its key, its limit
// and what its subtree spent.
type BudgetBlock struct {
	Key       string
	BudgetUSD float64
	SpentUSD  float64
}

// TaskBudget is the limit of a task and what the task and its subtree spent.
type TaskBudget struct {
	Key       string  `json:"key"`
	BudgetUSD float64 `json:"budget_usd" jsonschema:"description=The limit in USD; 0 means no limit"`
	SpentUSD  float64 `json:"spent_usd" jsonschema:"description=The AI spending of the task and its subtree in USD"`
	Exhausted bool    `json:"exhausted" jsonschema:"description=True when the limit is set and the spending reached it"`
}

// budgetBlockPrefix starts the block reason that names key; a raised limit of
// key lifts exactly the blocks that start with it.
func budgetBlockPrefix(key string) string { return "budget exhausted: task " + key + " spent " }

func (b BudgetBlock) text() string {
	return fmt.Sprintf("%s$%.2f of $%.2f", budgetBlockPrefix(b.Key), b.SpentUSD, b.BudgetUSD)
}

func isBudgetBlock(reason string) bool { return strings.HasPrefix(reason, "budget exhausted: task ") }

func validBudget(v float64) error {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return newError(http.StatusBadRequest, "invalid_budget", "a task budget is a finite USD amount of 0 or more")
	}
	return nil
}

// budgetLevel is a task and the AI spending of its subtree: Values are the
// keys and old keys of the subtree (the values of its limit), SpentUSD what
// they spent, rounded to 6 decimals, once spendOf filled it.
type budgetLevel struct {
	ID        int64
	Key       string
	BudgetUSD float64
	Values    []string
	SpentUSD  float64
}

// upFromKeyCTE is up(id, depth): the task whose key or old key is the
// argument (given twice) and its ancestors, the task at depth 0.
const upFromKeyCTE = `up(id, depth) AS (
		SELECT id, 0 FROM tasks
		WHERE task_key = ? OR id = (SELECT task_id FROM task_key_aliases WHERE old_key = ?)
		UNION ALL SELECT t.parent_id, up.depth + 1 FROM tasks t JOIN up ON t.id = up.id
		WHERE t.parent_id IS NOT NULL)`

// budgetChainQuery reads the tasks with a limit from the task of a key up
// to its root, nearest first, each with the values of its subtree.
var budgetChainQuery = subtreeValuesQuery(upFromKeyCTE + `,
	roots(id, depth) AS (SELECT up.id, up.depth FROM up JOIN tasks t ON t.id = up.id WHERE t.budget_usd > 0)`)

// subtreeQuery reads the task of an id with the values of its subtree.
var subtreeQuery = subtreeValuesQuery(`roots(id, depth) AS (SELECT id, 0 FROM tasks WHERE id = ?)`)

// chainLimitsQuery reads the tasks with a limit from the task of a key up to
// its root, nearest first, without values: what a transaction re-reads.
const chainLimitsQuery = `WITH RECURSIVE ` + upFromKeyCTE + `
	SELECT t.id, t.task_key, t.budget_usd FROM up JOIN tasks t ON t.id = up.id
	WHERE t.budget_usd > 0 ORDER BY up.depth`

// budgetChain returns the tasks with a limit from the task of key (or an
// old key) up to its root, nearest first, each with its key, limit and
// values, read on the reader connection; none for an unknown key. SpentUSD
// is not filled: spendOf does that.
func (s *core) budgetChain(ctx context.Context, key string) ([]budgetLevel, error) {
	key = NormalizeKey(key)
	return subtreeLevels(ctx, s.reader(), budgetChainQuery, key, key)
}

// spendOf fills SpentUSD of levels with what the core's ledger sums for
// their values: one AIUsageSum call for up to maxUsageSets levels, none for
// no levels. It must not run while a transaction is open: the module API
// handler needs the write connection. An error is the error of the call.
func (s *core) spendOf(ctx context.Context, levels []budgetLevel) error {
	if len(levels) == 0 {
		return nil
	}
	sets := make([]modproto.AIUsageSet, len(levels))
	for i, l := range levels {
		sets[i] = modproto.AIUsageSet{ID: strconv.FormatInt(l.ID, 10), Values: l.Values}
	}
	sums, err := sumUsageSets(ctx, s.ledgerOrNone(), sets, maxUsageSets)
	if err != nil {
		return err
	}
	for i := range levels {
		levels[i].SpentUSD = sums[sets[i].ID]
	}
	return nil
}

// maxUsageSets is the most sets POST ai/usage/sum takes in one request.
const maxUsageSets = 1000

// sumUsageSets sums sets over the task_id label with ledger, in calls of at
// most chunk sets, and returns the sum of each set by its id. An error is the
// error of the call that failed, as it is, or an ordinary error when an
// answer lacks the sum of a set it was sent: reading such a set as $0 would
// under-read the spending.
func sumUsageSets(ctx context.Context, ledger Ledger, sets []modproto.AIUsageSet, chunk int) (map[string]float64, error) {
	out := make(map[string]float64, len(sets))
	for len(sets) > 0 {
		n := min(chunk, len(sets))
		callCtx, cancel := MailContext(ctx)
		sums, err := ledger.AIUsageSum(callCtx, budgetLimitLabel, sets[:n])
		cancel()
		if err != nil {
			return nil, err
		}
		for _, set := range sets[:n] {
			sum, ok := sums[set.ID]
			if !ok {
				return nil, fmt.Errorf("the core answered no AI usage sum for set %s", set.ID)
			}
			out[set.ID] = sum
		}
		sets = sets[n:]
	}
	return out, nil
}

// exhaustedBudget returns the first of levels, nearest first, with a limit
// its subtree spent: SpentUSD >= BudgetUSD.
func exhaustedBudget(levels []budgetLevel) (BudgetBlock, bool) {
	for _, l := range levels {
		if l.BudgetUSD > 0 && l.SpentUSD >= l.BudgetUSD {
			return BudgetBlock{Key: l.Key, BudgetUSD: l.BudgetUSD, SpentUSD: l.SpentUSD}, true
		}
	}
	return BudgetBlock{}, false
}

// exhaustedBudgetTx decides in tx whether a limit from the task of key up to
// its root is spent, with read, the chain budgetChain and spendOf read
// before tx opened. It re-reads the chain's tasks and limits in tx; a level
// is matched to read by task id and decided with the current limit and key
// and the spending read. A level read did not cover (a budget set, or the
// task moved under another budget, in between) is not exhausted in this
// attempt: the next refusal or resume reads it.
func exhaustedBudgetTx(ctx context.Context, tx *sql.Tx, key string, read []budgetLevel) (BudgetBlock, bool, error) {
	if len(read) == 0 {
		return BudgetBlock{}, false, nil
	}
	key = NormalizeKey(key)
	rows, err := tx.QueryContext(ctx, chainLimitsQuery, key, key)
	if err != nil {
		return BudgetBlock{}, false, err
	}
	defer rows.Close()
	spent := make(map[int64]float64, len(read))
	for _, l := range read {
		spent[l.ID] = l.SpentUSD
	}
	var current []budgetLevel
	for rows.Next() {
		var l budgetLevel
		if err := rows.Scan(&l.ID, &l.Key, &l.BudgetUSD); err != nil {
			return BudgetBlock{}, false, err
		}
		var covered bool
		if l.SpentUSD, covered = spent[l.ID]; covered {
			current = append(current, l)
		}
	}
	if err := rows.Err(); err != nil {
		return BudgetBlock{}, false, err
	}
	block, over := exhaustedBudget(current)
	return block, over, nil
}

// budgetRead is the chain of limits above a task with its spending, read
// before a transaction, or the error of that read.
type budgetRead struct {
	levels []budgetLevel
	err    error
}

// readBudget reads the chain of limits above the task of key and its
// spending: one AIUsageSum call, none when no task on the way has a limit.
func (s *core) readBudget(ctx context.Context, key string) budgetRead {
	levels, err := s.budgetChain(ctx, key)
	if err == nil {
		err = s.spendOf(ctx, levels)
	}
	return budgetRead{levels: levels, err: err}
}

// subtreeBudget returns the task of id with its values and what they spent:
// one AIUsageSum call. key is the key the caller asked for, which a task gone
// since the caller read it is reported under.
func (s *core) subtreeBudget(ctx context.Context, id int64, key string) (budgetLevel, error) {
	levels, err := subtreeLevels(ctx, s.reader(), subtreeQuery, id)
	if err == nil && len(levels) != 1 {
		err = taskNotFound(key)
	}
	if err == nil {
		err = s.spendOf(ctx, levels)
	}
	if err != nil {
		return budgetLevel{}, err
	}
	return levels[0], nil
}

// TaskBudget returns the limit and the spending of a task the actor can read.
func (s *TaskService) TaskBudget(ctx context.Context, actor Actor, key string) (TaskBudget, error) {
	actor, err := s.actor(ctx, actor)
	if err != nil {
		return TaskBudget{}, err
	}
	q := s.reader()
	task, err := taskByKey(ctx, q, strings.TrimSpace(key))
	if err != nil {
		return TaskBudget{}, err
	}
	if access, err := taskAccess(ctx, q, actor, task.ID); err != nil {
		return TaskBudget{}, err
	} else if access == "" {
		return TaskBudget{}, taskNotFound(key)
	}
	level, err := s.subtreeBudget(ctx, task.ID, task.Key)
	if err != nil {
		return TaskBudget{}, err
	}
	return TaskBudget{Key: task.Key, BudgetUSD: task.BudgetUSD, SpentUSD: level.SpentUSD,
		Exhausted: task.BudgetUSD > 0 && level.SpentUSD >= task.BudgetUSD}, nil
}

// budgetUpdateSpend reads, before UpdateTask opens its transaction, what the
// subtree of the task of key spent, when in sets a limit above 0 that the
// transaction will accept from actor and that differs from the task's
// current limit; otherwise it reads nothing and returns nil. An unchanged
// limit lifts no block, so its spending is not needed. A task it cannot find
// is left to the transaction to report.
func (s *TaskService) budgetUpdateSpend(ctx context.Context, actor Actor, key string, in UpdateTaskInput) (*budgetLevel, error) {
	if in.BudgetUSD == nil || !actor.IsCustomer || validBudget(*in.BudgetUSD) != nil || *in.BudgetUSD == 0 {
		return nil, nil
	}
	task, err := taskByKey(ctx, s.reader(), strings.TrimSpace(key))
	var taskErr *Error
	if errors.As(err, &taskErr) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if task.BudgetUSD == *in.BudgetUSD {
		return nil, nil
	}
	level, err := s.subtreeBudget(ctx, task.ID, task.Key)
	if err != nil {
		return nil, err
	}
	return &level, nil
}

// guardBudgetInput refuses a budget change by anyone but the customer, an
// invalid limit, and an agent lifting a budget block.
func guardBudgetInput(actor Actor, task Task, in UpdateTaskInput) error {
	if in.BudgetUSD != nil {
		if !actor.IsCustomer {
			return newError(http.StatusForbidden, "forbidden", "only the customer can change a task budget")
		}
		if err := validBudget(*in.BudgetUSD); err != nil {
			return err
		}
	}
	if in.ManualBlockReason != nil && !actor.IsCustomer && isBudgetBlock(task.ManualBlockReason) &&
		strings.TrimSpace(*in.ManualBlockReason) != task.ManualBlockReason {
		return newError(http.StatusForbidden, "forbidden", "only the customer can lift a budget block")
	}
	return nil
}

// liftBudgetBlocksTx runs after an update of task whose limit was previous:
// when the customer changed the limit and it is gone or above the spending,
// it lifts the blocks that name task in its subtree. The caller saves task
// itself; a block with other text stays. read is the spending of task's
// subtree read before the transaction (budgetUpdateSpend); without a read of
// this task a limit above 0 lifts nothing.
// shortcut: a block written under a key the task had before a requeue is not
// lifted by the new key; the customer clears it with --manual-block-reason "".
func liftBudgetBlocksTx(ctx context.Context, tx *sql.Tx, task *Task, previous float64, actor Actor, now string, read *budgetLevel) error {
	if task.BudgetUSD == previous ||
		task.BudgetUSD > 0 && (read == nil || read.ID != task.ID || read.SpentUSD >= task.BudgetUSD) {
		return nil
	}
	prefix := budgetBlockPrefix(task.Key)
	if strings.HasPrefix(task.ManualBlockReason, prefix) {
		task.ManualBlockReason = ""
	}
	rows, err := tx.QueryContext(ctx, `
		WITH RECURSIVE sub(id) AS (
			SELECT id FROM tasks WHERE parent_id = ? UNION ALL SELECT t.id FROM tasks t JOIN sub ON t.parent_id = sub.id)
		SELECT t.id FROM tasks t JOIN sub ON sub.id = t.id WHERE substr(t.manual_block_reason, 1, ?) = ?`,
		task.ID, len(prefix), prefix)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `
			UPDATE tasks SET manual_block_reason = '', revision = revision + 1, updated_at = ? WHERE id = ?`, now, id); err != nil {
			return err
		}
		lifted, err := taskByID(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err := appendEventTx(ctx, tx, lifted, "task.updated", actor,
			map[string]any{"status": lifted.Status, "manual_block_reason": ""}, now); err != nil {
			return err
		}
	}
	return nil
}

// HandleBudgetExhausted reacts to a request the proxy refused for the task
// key (the value of an ai.limit.exhausted event of a task limit): a workflow task is paused, a flexible one is blocked and its customer
// told. A task already paused, blocked, closed, or no longer over a limit is
// left as it is. The spending is read before the transaction opens (one
// AIUsageSum call, none when the task is unknown, left as it is, or has no
// limit above it); a ledger that cannot be reached fails it with the error
// of the call, and nothing is written.
func (s *WorkflowEngine) HandleBudgetExhausted(ctx context.Context, key string) error {
	target, skip, err := budgetTarget(ctx, s.reader(), key)
	if err != nil || skip {
		return err
	}
	key = target.Key
	read := s.readBudget(ctx, key)
	if read.err != nil || len(read.levels) == 0 {
		return read.err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	task, skip, err := budgetTarget(ctx, tx, key)
	if err != nil || skip {
		return err
	}
	block, over, err := exhaustedBudgetTx(ctx, tx, task.Key, read.levels)
	if err != nil || !over {
		return err
	}
	now := s.now()
	if task.WorkflowDigest != "" {
		manifest, err := loadManifestTx(ctx, tx, task.WorkflowDigest)
		if err != nil {
			return err
		}
		if err := s.pauseTx(ctx, tx, &task, manifest, PauseBudgetExhausted, block.text()+"."); err != nil {
			return err
		}
	} else if err := blockForBudgetTx(ctx, tx, &task, block, now); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.signal()
	return nil
}

// budgetTarget reads the task of key a refusal names and reports whether
// the refusal leaves it as it is: unknown, closed, paused, or a flexible
// task already blocked.
func budgetTarget(ctx context.Context, q queryer, key string) (Task, bool, error) {
	task, err := taskByKey(ctx, q, key)
	var taskErr *Error
	if errors.As(err, &taskErr) && taskErr.Status == http.StatusNotFound {
		return Task{}, true, nil
	}
	if err != nil {
		return Task{}, false, err
	}
	skip := task.Status == StatusDone || task.Status == StatusCancelled || task.WorkflowPausedReason != "" ||
		(task.WorkflowDigest == "" && task.ManualBlockReason != "")
	return task, skip, nil
}

// blockForBudgetTx blocks a flexible task and tells its customer in a comment.
func blockForBudgetTx(ctx context.Context, tx *sql.Tx, task *Task, block BudgetBlock, now string) error {
	task.ManualBlockReason = block.text()
	task.Revision++
	if _, err := tx.ExecContext(ctx, `
		UPDATE tasks SET manual_block_reason = ?, revision = ?, updated_at = ? WHERE id = ?`,
		task.ManualBlockReason, task.Revision, now, task.ID); err != nil {
		return err
	}
	actor := Actor{Principal: budgetActor}
	if _, err := appendEventTx(ctx, tx, *task, "task.updated", actor,
		map[string]any{"status": task.Status, "manual_block_reason": task.ManualBlockReason}, now); err != nil {
		return err
	}
	body := fmt.Sprintf("@%s The AI proxy refuses requests of this task: %s.\n\n"+
		"The task is blocked. Raise or remove the limit with `tariboy tasks update %s --budget-usd AMOUNT`; "+
		"the block is lifted when the limit is above the spending.", task.Customer, task.ManualBlockReason, block.Key)
	result, err := tx.ExecContext(ctx, `
		INSERT INTO task_comments(task_id, author, body, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?)`, task.ID, budgetActor, body, now, now)
	if err != nil {
		return err
	}
	commentID, err := result.LastInsertId()
	if err != nil {
		return err
	}
	sequence, err := appendEventTx(ctx, tx, *task, "task.comment_added", actor,
		map[string]any{"comment_id": commentID, "mentions": []string{task.Customer}, "resolved": []string{}}, now)
	if err != nil {
		return err
	}
	return enqueueNotificationTx(ctx, tx, sequence, task.Customer, budgetActor,
		"task.budget_exhausted", *task, body, now)
}
