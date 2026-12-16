package tasks

import (
	"context"
	"math"
	"reflect"
	"strconv"
	"strings"
	"testing"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// spend records one AI request of cost on the task key, as the proxy does.
func spend(t *testing.T, svc *Service, key string, cost float64) {
	t.Helper()
	if _, err := coreOf(svc).DB.Exec(`INSERT INTO ai_requests(id, ts, agent, cost_usd, task_id)
		VALUES (lower(hex(randomblob(8))), '2026-07-31T12:00:00.000000000Z', 'dev-1', ?, ?)`, cost, key); err != nil {
		t.Fatal(err)
	}
}

func setBudget(t *testing.T, svc *Service, key string, usd float64) Task {
	t.Helper()
	task := storedTask(t, svc, key)
	updated, err := svc.UpdateTask(context.Background(), operatorOf(svc), key, UpdateTaskInput{BudgetUSD: &usd, Revision: task.Revision})
	if err != nil {
		t.Fatal(err)
	}
	return updated
}

func budgetTree(t *testing.T) (*Service, Task, Task) {
	t.Helper()
	svc := newTestService(t)
	ctx := context.Background()
	actor := operatorOf(svc)
	if err := svc.EnsureDefaultQueue(ctx); err != nil {
		t.Fatal(err)
	}
	parent, err := svc.CreateTask(ctx, actor, CreateTaskInput{Queue: "TASK", Title: "parent"})
	if err != nil {
		t.Fatal(err)
	}
	child, err := svc.CreateTask(ctx, actor, CreateTaskInput{ParentKey: parent.Key, Title: "child"})
	if err != nil {
		t.Fatal(err)
	}
	return svc, parent, child
}

func TestUpdateTaskBudgetIsCustomerOnly(t *testing.T) {
	t.Parallel()
	svc, parent, _ := budgetTree(t)
	ctx := context.Background()
	if got := setBudget(t, svc, parent.Key, 5); got.BudgetUSD != 5 {
		t.Fatalf("budget = %v", got.BudgetUSD)
	}
	if got := storedTask(t, svc, parent.Key); got.BudgetUSD != 5 {
		t.Fatalf("stored budget = %v", got.BudgetUSD)
	}
	if fields := jsonFields(t, storedTask(t, svc, parent.Key)); fields["budget_usd"] != 5.0 {
		t.Fatalf("json = %v", fields)
	}
	current := storedTask(t, svc, parent.Key)
	for _, bad := range []float64{-1, math.NaN(), math.Inf(1)} {
		if _, err := svc.UpdateTask(ctx, operatorOf(svc), parent.Key, UpdateTaskInput{BudgetUSD: &bad, Revision: current.Revision}); ErrorCode(err) != "invalid_budget" {
			t.Fatalf("budget %v: %v", bad, err)
		}
	}
	if _, err := svc.db.Exec(`UPDATE tasks SET assignee = 'agent:dev-1' WHERE id = ?`, current.ID); err != nil {
		t.Fatal(err)
	}
	seedAgent(t, svc, "dev-1", "")
	more := 50.0
	if _, err := svc.UpdateTask(ctx, AgentActor("dev-1"), parent.Key, UpdateTaskInput{BudgetUSD: &more, Revision: current.Revision}); ErrorCode(err) != "forbidden" {
		t.Fatalf("agent budget: %v", err)
	}
}

func TestExhaustedBudget(t *testing.T) {
	t.Parallel()
	svc, parent, child := budgetTree(t)
	ctx := context.Background()
	// The decision through the ledger is the old SQL check's, key by key.
	check := func(key string) (BudgetBlock, bool) {
		t.Helper()
		block, ok, err := checkBudget(ctx, svc, key)
		if err != nil {
			t.Fatal(err)
		}
		oldBlock, oldOK, err := oracleExhaustedBudget(ctx, svc.db, coreOf(svc).Reader(), key)
		if err != nil {
			t.Fatal(err)
		}
		if block != oldBlock || ok != oldOK {
			t.Fatalf("%s: decided %#v %v; the old check decided %#v %v", key, block, ok, oldBlock, oldOK)
		}
		return block, ok
	}
	spend(t, svc, child.Key, 3)
	if _, ok := check(child.Key); ok {
		t.Fatal("no limit blocked")
	}
	setBudget(t, svc, parent.Key, 5)
	if _, ok := check(child.Key); ok {
		t.Fatal("blocked under the limit")
	}
	// An old key of the child still counts toward the parent.
	if _, err := svc.db.Exec(`INSERT INTO task_key_aliases(old_key, task_id, created_at) VALUES ('TASK-old', ?, '')`, child.ID); err != nil {
		t.Fatal(err)
	}
	spend(t, svc, "TASK-old", 1)
	spend(t, svc, parent.Key, 1)
	block, ok := check(child.Key)
	if !ok || block.Key != parent.Key || block.BudgetUSD != 5 || block.SpentUSD != 5 {
		t.Fatalf("block = %#v %v", block, ok)
	}
	if block, ok := check("TASK-old"); !ok || block.Key != parent.Key {
		t.Fatalf("alias block = %#v %v", block, ok)
	}
	// The nearest exhausted limit wins.
	setBudget(t, svc, child.Key, 2)
	if block, ok := check(child.Key); !ok || block.Key != child.Key || block.SpentUSD != 4 {
		t.Fatalf("nearest block = %#v %v", block, ok)
	}
	setBudget(t, svc, child.Key, 0)
	setBudget(t, svc, parent.Key, 0)
	if _, ok := check(child.Key); ok {
		t.Fatal("zero limit blocked")
	}
	if _, ok := check("TASK-MISSING"); ok {
		t.Fatal("unknown key blocked")
	}
	status, err := svc.TaskBudget(ctx, operatorOf(svc), parent.Key)
	if err != nil {
		t.Fatal(err)
	}
	if status.Key != parent.Key || status.BudgetUSD != 0 || status.SpentUSD != 5 || status.Exhausted {
		t.Fatalf("status = %#v", status)
	}
}

func TestBudgetExhaustedBlocksAFlexibleTask(t *testing.T) {
	t.Parallel()
	svc, parent, child := budgetTree(t)
	ctx := context.Background()
	setBudget(t, svc, parent.Key, 1)
	spend(t, svc, child.Key, 2)
	if err := svc.HandleBudgetExhausted(ctx, child.Key); err != nil {
		t.Fatal(err)
	}
	blocked := storedTask(t, svc, child.Key)
	want := "budget exhausted: task " + parent.Key + " spent $2.00 of $1.00"
	if blocked.ManualBlockReason != want || !blocked.Blocked || blocked.Revision != child.Revision+1 {
		t.Fatalf("blocked = %#v", blocked)
	}
	detail := taskDetail(t, svc, blocked)
	if len(detail.Comments) != 1 || !strings.Contains(detail.Comments[0].Body, "@"+blocked.Customer) ||
		!strings.Contains(detail.Comments[0].Body, want) ||
		!strings.Contains(detail.Comments[0].Body, "tariboy tasks update "+parent.Key+" --budget-usd AMOUNT") {
		t.Fatalf("comments = %#v", detail.Comments)
	}
	// A second refusal changes nothing.
	if err := svc.HandleBudgetExhausted(ctx, child.Key); err != nil {
		t.Fatal(err)
	}
	if again := storedTask(t, svc, child.Key); again.Revision != blocked.Revision {
		t.Fatalf("second call changed the task: %#v", again)
	}
	// An agent cannot lift the block.
	if _, err := svc.db.Exec(`UPDATE tasks SET assignee = 'agent:dev-1' WHERE id = ?`, child.ID); err != nil {
		t.Fatal(err)
	}
	seedAgent(t, svc, "dev-1", "")
	empty := ""
	if _, err := svc.UpdateTask(ctx, AgentActor("dev-1"), child.Key, UpdateTaskInput{ManualBlockReason: &empty, Revision: blocked.Revision}); ErrorCode(err) != "forbidden" {
		t.Fatalf("agent unblock: %v", err)
	}
	// A manual block with other text stays when the limit is raised.
	sibling, err := svc.CreateTask(ctx, operatorOf(svc), CreateTaskInput{ParentKey: parent.Key, Title: "sibling"})
	if err != nil {
		t.Fatal(err)
	}
	manual := "waiting for hardware"
	if _, err := svc.UpdateTask(ctx, operatorOf(svc), sibling.Key, UpdateTaskInput{ManualBlockReason: &manual, Revision: sibling.Revision}); err != nil {
		t.Fatal(err)
	}
	setBudget(t, svc, parent.Key, 1.5)
	if still := storedTask(t, svc, child.Key); still.ManualBlockReason != want {
		t.Fatalf("raised below the spend unblocked: %#v", still)
	}
	setBudget(t, svc, parent.Key, 10)
	if lifted := storedTask(t, svc, child.Key); lifted.ManualBlockReason != "" || lifted.Blocked {
		t.Fatalf("raised limit kept the block: %#v", lifted)
	}
	if kept := storedTask(t, svc, sibling.Key); kept.ManualBlockReason != manual {
		t.Fatalf("manual block changed: %#v", kept)
	}
}

func TestBudgetExhaustedPausesAWorkflowTask(t *testing.T) {
	t.Parallel()
	svc, actor, task := requestFixture(t)
	ctx := context.Background()
	setBudget(t, svc, task.Key, 1)
	spend(t, svc, task.Key, 1)
	if err := svc.HandleBudgetExhausted(ctx, task.Key); err != nil {
		t.Fatal(err)
	}
	paused := storedTask(t, svc, task.Key)
	if paused.WorkflowPausedReason != PauseBudgetExhausted || paused.ManualBlockReason != "" {
		t.Fatalf("paused = %#v", paused)
	}
	waits := openWaitRows(t, svc, task)
	if len(waits) != 1 || !strings.Contains(waits[0].body, "spent $1.00 of $1.00") ||
		!strings.Contains(waits[0].body, "tariboy tasks update KEY --budget-usd AMOUNT") {
		t.Fatalf("waits = %#v", waits)
	}
	if err := svc.HandleBudgetExhausted(ctx, task.Key); err != nil {
		t.Fatal(err)
	}
	if again := storedTask(t, svc, task.Key); again.Revision != paused.Revision {
		t.Fatalf("second call changed the task: %#v", again)
	}
	if _, err := svc.ResumeWorkflow(ctx, actor, task.Key, ResumeContinue); ErrorCode(err) != "budget_exhausted" || ErrorStatus(err) != 409 ||
		!strings.Contains(err.Error(), "spent $1.00 of $1.00") {
		t.Fatalf("resume over the limit: %v", err)
	}
	l := ledgerOf(svc)
	setBudget(t, svc, task.Key, 2)
	l.setDown(true)
	if _, err := svc.ResumeWorkflow(ctx, actor, task.Key, ResumeContinue); !MailUnreachable(err) {
		t.Fatalf("resume with the ledger down = %v; want the unreachable core", err)
	}
	if still := storedTask(t, svc, task.Key); still.WorkflowPausedReason != PauseBudgetExhausted {
		t.Fatalf("the failed resume wrote %#v", still)
	}
	l.setDown(false)
	if n := l.callsOf(func() {
		if resumed, err := svc.ResumeWorkflow(ctx, actor, task.Key, ResumeContinue); err != nil || resumed.WorkflowPausedReason != "" {
			t.Fatalf("resume = %#v, %v", resumed, err)
		}
	}); n != 1 {
		t.Fatalf("a resume under a budget made %d sum calls; want 1", n)
	}
	// A resume of a task with no budget above it reads no spending.
	setBudget(t, svc, task.Key, 0)
	pause(t, svc, task.Key, "stalled", "")
	if n := l.callsOf(func() {
		if _, err := svc.ResumeWorkflow(ctx, actor, task.Key, ResumeContinue); err != nil {
			t.Fatal(err)
		}
	}); n != 0 {
		t.Fatalf("a resume with no budget made %d sum calls; want 0", n)
	}
}

// callsOf runs f and returns how many AIUsageSum calls it made.
func (l *sumLedger) callsOf(f func()) int {
	before := l.callCount()
	f()
	return l.callCount() - before
}

// TestBudgetCommandsReadSpendingThroughTheLedger: a budget command reads the
// spending with one AIUsageSum call, never while it holds the database (the
// ledger fails the test then), and a command that needs no spending makes
// none.
func TestBudgetCommandsReadSpendingThroughTheLedger(t *testing.T) {
	t.Parallel()
	svc, parent, child := budgetTree(t)
	ctx := context.Background()
	l := ledgerOf(svc)
	if n := l.callsOf(func() { setBudget(t, svc, parent.Key, 5) }); n != 1 {
		t.Fatalf("a budget change made %d sum calls; want 1", n)
	}
	if n := l.callsOf(func() { setBudget(t, svc, parent.Key, 0) }); n != 0 {
		t.Fatalf("a budget removal made %d sum calls; want 0", n)
	}
	setBudget(t, svc, parent.Key, 5)
	title := "renamed"
	if n := l.callsOf(func() {
		current := storedTask(t, svc, child.Key)
		if _, err := svc.UpdateTask(ctx, operatorOf(svc), child.Key, UpdateTaskInput{Title: &title, Revision: current.Revision}); err != nil {
			t.Fatal(err)
		}
	}); n != 0 {
		t.Fatalf("an update without a budget made %d sum calls; want 0", n)
	}
	spend(t, svc, child.Key, 2)
	if n := l.callsOf(func() {
		status, err := svc.TaskBudget(ctx, operatorOf(svc), child.Key)
		if err != nil || status.SpentUSD != 2 || status.BudgetUSD != 0 || status.Exhausted {
			t.Fatalf("budget = %#v, %v", status, err)
		}
	}); n != 1 {
		t.Fatalf("tasks.budget made %d sum calls; want 1", n)
	}
	spend(t, svc, parent.Key, 4)
	if n := l.callsOf(func() {
		if err := svc.HandleBudgetExhausted(ctx, child.Key); err != nil {
			t.Fatal(err)
		}
	}); n != 1 {
		t.Fatalf("a handled refusal made %d sum calls; want 1", n)
	}
	if blocked := storedTask(t, svc, child.Key); blocked.ManualBlockReason != "budget exhausted: task "+parent.Key+" spent $6.00 of $5.00" {
		t.Fatalf("blocked = %q", blocked.ManualBlockReason)
	}
	free, err := svc.CreateTask(ctx, operatorOf(svc), CreateTaskInput{Queue: "TASK", Title: "no budget"})
	if err != nil {
		t.Fatal(err)
	}
	if n := l.callsOf(func() {
		if err := svc.HandleBudgetExhausted(ctx, free.Key); err != nil {
			t.Fatal(err)
		}
	}); n != 0 {
		t.Fatalf("a refusal of a task with no budget above it made %d sum calls; want 0", n)
	}
}

// TestUnreachableLedgerFailsBudgetCommands: a ledger that cannot be reached
// fails tasks.budget, a budget change and a handled refusal with the error
// of the call, and nothing is written; an update without a budget goes on.
func TestUnreachableLedgerFailsBudgetCommands(t *testing.T) {
	t.Parallel()
	svc, parent, child := budgetTree(t)
	ctx := context.Background()
	setBudget(t, svc, parent.Key, 1)
	spend(t, svc, child.Key, 2)
	l := ledgerOf(svc)
	l.setDown(true)
	if _, err := svc.TaskBudget(ctx, operatorOf(svc), child.Key); !MailUnreachable(err) {
		t.Fatalf("tasks.budget = %v; want the unreachable core", err)
	}
	before := storedTask(t, svc, parent.Key)
	more := 10.0
	if _, err := svc.UpdateTask(ctx, operatorOf(svc), parent.Key, UpdateTaskInput{BudgetUSD: &more, Revision: before.Revision}); !MailUnreachable(err) {
		t.Fatalf("a budget change = %v; want the unreachable core", err)
	}
	if after := storedTask(t, svc, parent.Key); after.BudgetUSD != 1 || after.Revision != before.Revision {
		t.Fatalf("the failed budget change wrote %#v", after)
	}
	if err := svc.HandleBudgetExhausted(ctx, child.Key); !MailUnreachable(err) {
		t.Fatalf("a handled refusal = %v; want the unreachable core", err)
	}
	if after := storedTask(t, svc, child.Key); after.ManualBlockReason != "" || after.Revision != child.Revision {
		t.Fatalf("the failed refusal wrote %#v", after)
	}
	title := "renamed"
	if _, err := svc.UpdateTask(ctx, operatorOf(svc), parent.Key, UpdateTaskInput{Title: &title, Revision: before.Revision}); err != nil {
		t.Fatalf("an update without a budget = %v", err)
	}
}

// TestMissingSumFailsBudgetCommands: an answer of the ledger without the
// sum of a set it was sent is an error, not $0 spent: tasks.budget, a
// budget change, a handled refusal and a resume fail with it, as an
// ordinary error and not an unreachable core, and nothing is written.
func TestMissingSumFailsBudgetCommands(t *testing.T) {
	t.Parallel()
	svc, parent, child := budgetTree(t)
	ctx := context.Background()
	setBudget(t, svc, parent.Key, 1)
	spend(t, svc, child.Key, 2)
	l := ledgerOf(svc)
	l.setOmit(true)
	missing := func(what string, err error) {
		t.Helper()
		if err == nil || MailUnreachable(err) || !strings.Contains(err.Error(), "no AI usage sum") {
			t.Fatalf("%s = %v; want the missing sum as an ordinary error", what, err)
		}
	}
	_, err := svc.TaskBudget(ctx, operatorOf(svc), child.Key)
	missing("tasks.budget", err)
	before := storedTask(t, svc, parent.Key)
	more := 10.0
	_, err = svc.UpdateTask(ctx, operatorOf(svc), parent.Key, UpdateTaskInput{BudgetUSD: &more, Revision: before.Revision})
	missing("a budget change", err)
	if after := storedTask(t, svc, parent.Key); after.BudgetUSD != 1 || after.Revision != before.Revision {
		t.Fatalf("the failed budget change wrote %#v", after)
	}
	missing("a handled refusal", svc.HandleBudgetExhausted(ctx, child.Key))
	if after := storedTask(t, svc, child.Key); after.ManualBlockReason != "" || after.Revision != child.Revision {
		t.Fatalf("the failed refusal wrote %#v", after)
	}

	wsvc, actor, task := requestFixture(t)
	setBudget(t, wsvc, task.Key, 1)
	spend(t, wsvc, task.Key, 1)
	if err := wsvc.HandleBudgetExhausted(ctx, task.Key); err != nil {
		t.Fatal(err)
	}
	setBudget(t, wsvc, task.Key, 2)
	ledgerOf(wsvc).setOmit(true)
	_, err = wsvc.ResumeWorkflow(ctx, actor, task.Key, ResumeContinue)
	missing("a resume", err)
	if still := storedTask(t, wsvc, task.Key); still.WorkflowPausedReason != PauseBudgetExhausted {
		t.Fatalf("the failed resume wrote %#v", still)
	}
}

// TestUnchangedBudgetReadsNoSpending: an update that sets the budget the task
// already has reads no spending, and the rest of the update is applied.
func TestUnchangedBudgetReadsNoSpending(t *testing.T) {
	t.Parallel()
	svc, parent, _ := budgetTree(t)
	ctx := context.Background()
	setBudget(t, svc, parent.Key, 5)
	l := ledgerOf(svc)
	same, title := 5.0, "renamed"
	var updated Task
	if n := l.callsOf(func() {
		current := storedTask(t, svc, parent.Key)
		var err error
		updated, err = svc.UpdateTask(ctx, operatorOf(svc), parent.Key,
			UpdateTaskInput{BudgetUSD: &same, Title: &title, Revision: current.Revision})
		if err != nil {
			t.Fatal(err)
		}
	}); n != 0 {
		t.Fatalf("an update to the same budget made %d sum calls; want 0", n)
	}
	if updated.Title != title || updated.BudgetUSD != 5 {
		t.Fatalf("updated = %#v", updated)
	}
}

// TestSubtreeBudgetOfAGoneTaskNamesIt: a task purged between its read and
// the read of its subtree is reported not found under the key asked for.
func TestSubtreeBudgetOfAGoneTaskNamesIt(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	_, err := svc.subtreeBudget(context.Background(), 4242, "TASK-gone")
	if ErrorStatus(err) != 404 || !strings.Contains(err.Error(), "TASK-gone") {
		t.Fatalf("subtreeBudget of a gone task = %v; want not found naming TASK-gone", err)
	}
}

// TestBudgetDecisionUsesTheSpendingReadBefore: a limit set between the read
// of the spending and the transaction is not covered by the read, so this
// refusal treats it as not exhausted; the next refusal reads it and blocks.
// A covered limit lowered in between is decided with the spending read.
func TestBudgetDecisionUsesTheSpendingReadBefore(t *testing.T) {
	t.Parallel()
	svc, parent, child := budgetTree(t)
	ctx := context.Background()
	setBudget(t, svc, parent.Key, 10)
	spend(t, svc, child.Key, 3)
	l := ledgerOf(svc)
	l.onNextSum(func() {
		if _, err := svc.db.Exec(`UPDATE tasks SET budget_usd = 1 WHERE id = ?`, child.ID); err != nil {
			t.Error(err)
		}
	})
	if err := svc.HandleBudgetExhausted(ctx, child.Key); err != nil {
		t.Fatal(err)
	}
	if got := storedTask(t, svc, child.Key); got.ManualBlockReason != "" {
		t.Fatalf("a limit the read did not cover blocked the task: %q", got.ManualBlockReason)
	}
	if err := svc.HandleBudgetExhausted(ctx, child.Key); err != nil {
		t.Fatal(err)
	}
	if got := storedTask(t, svc, child.Key); got.ManualBlockReason != "budget exhausted: task "+child.Key+" spent $3.00 of $1.00" {
		t.Fatalf("the next refusal = %q", got.ManualBlockReason)
	}
	sibling, err := svc.CreateTask(ctx, operatorOf(svc), CreateTaskInput{ParentKey: parent.Key, Title: "sibling"})
	if err != nil {
		t.Fatal(err)
	}
	l.onNextSum(func() {
		if _, err := svc.db.Exec(`UPDATE tasks SET budget_usd = 2 WHERE id = ?`, parent.ID); err != nil {
			t.Error(err)
		}
	})
	if err := svc.HandleBudgetExhausted(ctx, sibling.Key); err != nil {
		t.Fatal(err)
	}
	if got := storedTask(t, svc, sibling.Key); got.ManualBlockReason != "budget exhausted: task "+parent.Key+" spent $3.00 of $2.00" {
		t.Fatalf("a lowered limit = %q", got.ManualBlockReason)
	}
}

// TestSumUsageSetsSplitsRequests: more sets than one request carries are
// sent in several calls, and the sums of all of them are returned.
func TestSumUsageSetsSplitsRequests(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	spend(t, svc, "TASK-a", 1)
	spend(t, svc, "TASK-b", 2)
	var sets []modproto.AIUsageSet
	for i := range 5 {
		sets = append(sets, modproto.AIUsageSet{ID: strconv.Itoa(i), Values: []string{"TASK-a", "TASK-b"}[:i%3]})
	}
	got, err := sumUsageSets(context.Background(), ledgerOf(svc), sets, 2)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]float64{"0": 0, "1": 1, "2": 3, "3": 0, "4": 1}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sums = %v; want %v", got, want)
	}
	if l := ledgerOf(svc); !reflect.DeepEqual(l.sets, []int{2, 2, 1}) {
		t.Fatalf("calls carried %v sets; want [2 2 1]", l.sets)
	}
}
