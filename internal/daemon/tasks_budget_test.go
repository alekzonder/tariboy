package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/aiproxy"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/workflowimage"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/internal/workflowproto/workflowfile"
)

// budgetDaemon is an isolated daemon whose AI proxy the test calls in
// process, with leases it mints itself.
type budgetDaemon struct {
	*moduleDaemon
	proxy *aiproxy.Proxy
}

// newBudgetBase returns a short base directory with a seeded database whose
// AI upstream is a closed loopback port, so a request the proxy did not
// refuse never leaves the host.
func newBudgetBase(t *testing.T) string {
	t.Helper()
	base := testutil.ShortDir(t)
	db := paths.New(base).DB()
	storetest.Seed(t, db)
	withStore(t, db, func(st *store.Store) {
		if err := st.ConfigSet("proxy", `{"upstreams":{"anthropic":{"BaseURL":"http://127.0.0.1:1"}}}`); err != nil {
			t.Fatal(err)
		}
	})
	return base
}

// withStore opens the database at db for fn and closes it.
func withStore(t *testing.T, db string, fn func(*store.Store)) {
	t.Helper()
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fn(st)
}

// startBudgetDaemon starts the daemon on base with opts and keeps its proxy.
func startBudgetDaemon(t *testing.T, base string, opts Options) *budgetDaemon {
	t.Helper()
	var px atomic.Pointer[aiproxy.Proxy]
	opts.onProxy = func(p *aiproxy.Proxy) { px.Store(p) }
	d := startModuleDaemon(t, base, "", opts)
	return &budgetDaemon{moduleDaemon: d, proxy: px.Load()}
}

// send makes one AI request of agent dev under a lease whose task_id is key
// and returns the status and the body of the answer.
func (d *budgetDaemon) send(t *testing.T, key string) (int, string) {
	t.Helper()
	tok, err := d.proxy.Mint(aiproxy.Attribution{Agent: "dev", Iteration: "dev-1", TaskID: key})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/_tariboy/"+tok+"/v1/messages", strings.NewReader(`{"model":"claude-x"}`))
	rr := httptest.NewRecorder()
	d.proxy.ServeHTTP(rr, req)
	return rr.Code, strings.TrimSpace(rr.Body.String())
}

// refusalBody is the answer of a request the budget of the task key refuses.
func refusalBody(key string) string {
	return `{"type":"error","error":{"type":"rate_limit_error","message":"budget exceeded: task ` + key + `"}}`
}

// mustRefuse sends a request under key and requires the refusal of its
// budget, byte for byte.
func (d *budgetDaemon) mustRefuse(t *testing.T, key, limitKey string) {
	t.Helper()
	if code, body := d.send(t, key); code != http.StatusTooManyRequests || body != refusalBody(limitKey) {
		t.Fatalf("request under %s = %d %s; want 429 %s", key, code, body, refusalBody(limitKey))
	}
}

// spendOn records one AI request of cost on the task key in the database.
func spendOn(t *testing.T, db, key string, cost float64) {
	t.Helper()
	withStore(t, db, func(st *store.Store) {
		if _, err := st.DB.Exec(`INSERT INTO ai_requests(id, ts, agent, cost_usd, task_id)
			VALUES (lower(hex(randomblob(8))), '2026-12-09T12:00:00.000000000Z', 'dev', ?, ?)`, cost, key); err != nil {
			t.Fatal(err)
		}
	})
}

// detail reads a task through the operator API.
func (d *budgetDaemon) detail(t *testing.T, key string) tasks.TaskDetail {
	t.Helper()
	raw, err := d.cl.Call("GET", "/api/tasks/"+key, nil)
	var detail tasks.TaskDetail
	if err != nil || json.Unmarshal(raw, &detail) != nil {
		t.Fatalf("get %s = %s, %v", key, raw, err)
	}
	return detail
}

// budgetTask creates a task in queue with a budget of limit and waits until
// the core holds its limit.
func (d *budgetDaemon) budgetTask(t *testing.T, queue string, limit float64) tasks.Task {
	t.Helper()
	task := d.callTask(t, "POST", "/api/tasks", map[string]any{"queue": queue, "title": "limited"})
	task = d.callTask(t, "PATCH", "/api/tasks/"+task.Key, map[string]any{"budget_usd": limit, "revision": task.Revision})
	if !testutil.WaitFor(10*time.Second, func() bool {
		_, ok := tasksLimits(t, d.p.DB())["task:"+task.Key]
		return ok
	}) {
		t.Fatalf("the core never held the limit of %s", task.Key)
	}
	return task
}

// waitTask waits until the task satisfies ok.
func (d *budgetDaemon) waitTask(t *testing.T, key, what string, ok func(tasks.Task) bool) tasks.Task {
	t.Helper()
	var task tasks.Task
	if !testutil.WaitFor(10*time.Second, func() bool {
		task = d.detail(t, key).Task
		return ok(task)
	}) {
		t.Fatalf("%s never %s: %+v", key, what, task)
	}
	return task
}

// countRows counts the rows a query of the daemon's database selects.
func countRows(t *testing.T, db, query string, args ...any) int {
	t.Helper()
	var n int
	withStore(t, db, func(st *store.Store) {
		if err := st.DB.QueryRow(query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
	})
	return n
}

// blockedText is the block reason of a flexible task whose budget refused a
// request.
func blockedText(key string, spent, limit float64) string {
	return fmt.Sprintf("budget exhausted: task %s spent $%.2f of $%.2f", key, spent, limit)
}

// TestBudgetRefusalBlocksAFlexibleTask: a request under a task whose budget
// is spent is refused with the answer of a task budget and recorded as
// budget_block; through the event ai.limit.exhausted and the follower of the
// tasks module the task is blocked, its customer gets the comment and the
// letter task.budget_exhausted from system:budget. More refusals change
// nothing.
func TestBudgetRefusalBlocksAFlexibleTask(t *testing.T) {
	t.Parallel()
	d := startBudgetDaemon(t, newBudgetBase(t), Options{})
	task := d.budgetTask(t, "TASK", 1)
	spendOn(t, d.p.DB(), task.Key, 1.5)

	d.mustRefuse(t, task.Key, task.Key)
	want := blockedText(task.Key, 1.5, 1)
	blocked := d.waitTask(t, task.Key, "blocked", func(got tasks.Task) bool { return got.ManualBlockReason == want })
	if !blocked.Blocked {
		t.Fatalf("task = %+v; want blocked", blocked)
	}
	db := d.p.DB()
	if !testutil.WaitFor(10*time.Second, func() bool {
		return countRows(t, db, `SELECT COUNT(*) FROM ai_requests WHERE task_id = ? AND status = 'budget_block'`, task.Key) == 1
	}) {
		t.Fatal("the refusal was not recorded as budget_block")
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM task_comments c JOIN tasks t ON t.id = c.task_id
		WHERE t.task_key = ? AND c.author = 'system:budget' AND c.body LIKE ?`, task.Key, "%"+want+".%"); n != 1 {
		t.Fatalf("budget comments = %d; want 1", n)
	}
	if !testutil.WaitFor(10*time.Second, func() bool {
		return countRows(t, db, `SELECT COUNT(*) FROM mail WHERE kind = 'task.budget_exhausted'
			AND sender = 'system:budget' AND recipient = 'user:customer'`) == 1
	}) {
		t.Fatal("the customer never got the letter task.budget_exhausted")
	}

	d.mustRefuse(t, task.Key, task.Key)
	if again := d.detail(t, task.Key).Task; again.Revision != blocked.Revision {
		t.Fatalf("a second refusal changed the task: %+v", again)
	}
}

// seedCustomerWorkflow binds the queue FLOW of the database at db, before
// the daemon starts, to a workflow whose only open status the customer owns,
// so no agent is dispatched.
func seedCustomerWorkflow(t *testing.T, db string) {
	t.Helper()
	def := workflowfile.File{SchemaVersion: 1, Name: "approval", WorkflowVersion: "0.1.0", InitialStatus: "approval",
		Statuses: []workflowfile.Status{
			{ID: "approval", Owner: workflowfile.Owner{Kind: workflowfile.OwnerCustomer}, Instructions: "Approve.",
				Transitions: []workflowfile.Transition{{On: "approved", To: "done"}}},
			{ID: "done", Terminal: true},
		}}
	raw, err := json.Marshal(def)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	manifest, err := json.Marshal(workflowimage.Manifest{SchemaVersion: 1, Name: def.Name, Version: def.WorkflowVersion,
		Digest: digest, BuiltAt: "2026-12-01T00:00:00Z", Definition: def})
	if err != nil {
		t.Fatal(err)
	}
	withStore(t, db, func(st *store.Store) {
		if _, err := st.DB.Exec(`INSERT INTO task_workflow_images(digest, name, version, manifest, built_at)
			VALUES (?, ?, ?, ?, ?)`, digest, def.Name, def.WorkflowVersion, string(manifest), "2026-12-01T00:00:00Z"); err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		svc := tasks.NewService(st.DB, tasks.DefaultCustomerLogin, time.Now)
		svc.SetWorkflowResolver(func(string) (string, error) { return digest, nil })
		customer := tasks.CustomerActor(tasks.DefaultCustomerLogin)
		if _, err := svc.CreateQueue(ctx, customer, tasks.CreateQueueInput{Prefix: "FLOW", Name: "Flow"}); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.SetQueueWorkflow(ctx, customer, "FLOW", "approval:0.1.0", 0); err != nil {
			t.Fatal(err)
		}
	})
}

// TestBudgetRefusalPausesAWorkflowTask: a refused request under a workflow
// task whose budget is spent pauses the task with the reason
// budget_exhausted and the note of the spending, and does not block it.
func TestBudgetRefusalPausesAWorkflowTask(t *testing.T) {
	t.Parallel()
	base := newBudgetBase(t)
	seedCustomerWorkflow(t, paths.New(base).DB())
	d := startBudgetDaemon(t, base, Options{})
	task := d.budgetTask(t, "FLOW", 1)
	if task.WorkflowDigest == "" {
		t.Fatalf("task = %+v; want a workflow task", task)
	}
	spendOn(t, d.p.DB(), task.Key, 1.5)

	d.mustRefuse(t, task.Key, task.Key)
	paused := d.waitTask(t, task.Key, "paused", func(got tasks.Task) bool { return got.WorkflowPausedReason != "" })
	if paused.WorkflowPausedReason != tasks.PauseBudgetExhausted || paused.ManualBlockReason != "" {
		t.Fatalf("task = %+v; want paused for its budget and not blocked", paused)
	}
	note := blockedText(task.Key, 1.5, 1) + "."
	if n := countRows(t, d.p.DB(), `SELECT COUNT(*) FROM task_comments c JOIN tasks t ON t.id = c.task_id
		WHERE t.task_key = ? AND c.body LIKE ?`, task.Key, "%"+note+"%"); n != 1 {
		t.Fatalf("pause comments with %q = %d; want 1", note, n)
	}
}

// TestBudgetRefusalBlocksAgainAfterAManualUnblock: a flexible task blocked
// for its budget and unblocked by hand while still over the limit is
// blocked again by a refusal once the throttle window of the event passed.
func TestBudgetRefusalBlocksAgainAfterAManualUnblock(t *testing.T) {
	t.Parallel()
	d := startBudgetDaemon(t, newBudgetBase(t), Options{limitEventWindow: 200 * time.Millisecond})
	task := d.budgetTask(t, "TASK", 1)
	spendOn(t, d.p.DB(), task.Key, 1.5)
	want := blockedText(task.Key, 1.5, 1)

	d.mustRefuse(t, task.Key, task.Key)
	blocked := d.waitTask(t, task.Key, "blocked", func(got tasks.Task) bool { return got.ManualBlockReason == want })
	empty := ""
	unblocked := d.callTask(t, "PATCH", "/api/tasks/"+task.Key,
		map[string]any{"manual_block_reason": empty, "revision": blocked.Revision})
	if unblocked.ManualBlockReason != "" {
		t.Fatalf("unblocked = %+v", unblocked)
	}
	// The PATCH answer is not the stored task: read it back.
	if stored := d.detail(t, task.Key).Task; stored.ManualBlockReason != "" || stored.Blocked {
		t.Fatalf("stored after the unblock = %+v; want not blocked", stored)
	}
	if !testutil.WaitFor(10*time.Second, func() bool {
		d.mustRefuse(t, task.Key, task.Key)
		return d.detail(t, task.Key).Task.ManualBlockReason == want
	}) {
		t.Fatalf("%s was not blocked again: %+v", task.Key, d.detail(t, task.Key).Task)
	}
}

// failingBudgetHook fails the first call of the budget follower's handler
// as a core that cannot be reached, and records the keys of every call.
type failingBudgetHook struct {
	mu   sync.Mutex
	keys []string
}

func (h *failingBudgetHook) call(key string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.keys = append(h.keys, key)
	if len(h.keys) == 1 {
		return modkit.ErrCoreNotReady
	}
	return nil
}

func (h *failingBudgetHook) calls() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.keys)
}

// TestBudgetEventIsReadAgainAfterAFailedHandler: when the reaction to an
// ai.limit.exhausted event finds the core unreachable, the follower's cursor
// stays before it and the same event is handled again, with no second
// refusal and no second event.
func TestBudgetEventIsReadAgainAfterAFailedHandler(t *testing.T) {
	t.Parallel()
	hook := &failingBudgetHook{}
	d := startBudgetDaemon(t, newBudgetBase(t), Options{budgetEventHook: hook.call})
	task := d.budgetTask(t, "TASK", 1)
	spendOn(t, d.p.DB(), task.Key, 1.5)

	d.mustRefuse(t, task.Key, task.Key)
	want := blockedText(task.Key, 1.5, 1)
	d.waitTask(t, task.Key, "blocked", func(got tasks.Task) bool { return got.ManualBlockReason == want })
	if calls := hook.calls(); !slices.Equal(calls, []string{task.Key, task.Key}) {
		t.Fatalf("handler calls = %v; want the failed one and the repeat", calls)
	}
	db := d.p.DB()
	if n := countRows(t, db, `SELECT COUNT(*) FROM module_events WHERE type = 'ai.limit.exhausted'`); n != 1 {
		t.Fatalf("events = %d; want the one event", n)
	}
	if !testutil.WaitFor(10*time.Second, func() bool {
		return countRows(t, db, `SELECT COUNT(*) FROM task_event_cursor c
			WHERE c.name = 'budget' AND c.seq = (SELECT MAX(seq) FROM module_events)`) == 1
	}) {
		t.Fatal("the cursor budget never reached the event")
	}
}

// TestUpgradeKeepsARefusal: a store the previous daemon wrote, with a task
// whose subtree spent its budget and no limits in the core, refuses the
// first request under the task after the start with the same answer.
func TestUpgradeKeepsARefusal(t *testing.T) {
	t.Parallel()
	base := newBudgetBase(t)
	db := paths.New(base).DB()
	seedSpentTree(t, db)
	if n := countRows(t, db, `SELECT COUNT(*) FROM ai_limits`); n != 0 {
		t.Fatalf("limits before the start = %d; want none", n)
	}
	d := startBudgetDaemon(t, base, Options{})
	d.mustRefuse(t, "UP-kid", "UP-root")
	want := blockedText("UP-root", 2.25, 2)
	d.waitTask(t, "UP-kid", "blocked", func(got tasks.Task) bool { return got.ManualBlockReason == want })
}

// seedSpentTree writes into the database at db, as the previous daemon
// would, the tree UP-root (budget $2) over UP-kid, which spent $2.25, and no
// limits.
func seedSpentTree(t *testing.T, db string) {
	t.Helper()
	withStore(t, db, func(st *store.Store) {
		for _, stmt := range []string{
			`INSERT INTO task_queues(prefix, name, created_at, updated_at)
				VALUES ('UP', 'Upgrade', '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z')`,
			`INSERT INTO tasks(id, task_key, queue_prefix, title, status, author, customer, budget_usd, created_at, updated_at)
				VALUES (1, 'UP-root', 'UP', 'root', 'open', 'user:customer', 'user:customer', 2,
				'2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z')`,
			`INSERT INTO tasks(id, task_key, queue_prefix, parent_id, title, status, author, customer, created_at, updated_at)
				VALUES (2, 'UP-kid', 'UP', 1, 'child', 'open', 'user:customer', 'user:customer',
				'2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z')`,
			`INSERT INTO ai_requests(id, ts, agent, cost_usd, task_id)
				VALUES ('r1', '2026-12-01T12:00:00.000000000Z', 'dev', 2.25, 'UP-kid')`,
		} {
			if _, err := st.DB.Exec(stmt); err != nil {
				t.Fatal(err)
			}
		}
	})
}

// proxyAnswer is the status and the body of an answer of the proxy, or the
// error of the request.
type proxyAnswer struct {
	code int
	body string
	err  error
}

// postProxy sends one AI request under tok to the proxy's listener at
// baseURL, with no HTTP proxy of the environment, and returns its answer.
func postProxy(baseURL, tok string) proxyAnswer {
	client := &http.Client{Transport: &http.Transport{}}
	resp, err := client.Post(baseURL+"/_tariboy/"+tok+"/v1/messages", "application/json",
		strings.NewReader(`{"model":"claude-x"}`))
	if err != nil {
		return proxyAnswer{err: err}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	return proxyAnswer{code: resp.StatusCode, body: strings.TrimSpace(string(raw)), err: err}
}

// heldSyncDaemon is a daemon whose tasks worker is held at its first sync of
// the budget limits until release is closed.
type heldSyncDaemon struct {
	proxy   *aiproxy.Proxy
	release chan struct{}
	cancel  context.CancelFunc
	done    chan error
	steps   *shutdownRecorder
}

// startHeldSyncDaemon starts the daemon on base and returns once its tasks
// worker began the first sync of the limits, which it holds.
func startHeldSyncDaemon(t *testing.T, base string) *heldSyncDaemon {
	t.Helper()
	held := make(chan struct{})
	d := &heldSyncDaemon{release: make(chan struct{}), done: make(chan error, 1), steps: &shutdownRecorder{}}
	var first sync.Once
	var px atomic.Pointer[aiproxy.Proxy]
	opts := daemonTestOptions(Options{BaseDir: base, Listen: "unix", LogLevel: "error", Ready: func() {},
		onProxy: func(p *aiproxy.Proxy) { px.Store(p) }, onShutdownStep: d.steps.observe,
		beforeLimitsSync: func(ctx context.Context) {
			first.Do(func() {
				close(held)
				select {
				case <-d.release:
				case <-ctx.Done():
				}
			})
		}})
	ctx, cancel := context.WithCancel(context.Background())
	d.cancel = cancel
	go func() { d.done <- Run(ctx, opts) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-d.done:
		case <-time.After(30 * time.Second):
			t.Error("daemon did not shut down")
		}
	})
	select {
	case <-held:
	case err := <-d.done:
		t.Fatalf("Run returned before the first sync of the limits: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("the tasks worker never began the first sync of the limits")
	}
	d.proxy = px.Load()
	return d
}

// post sends one AI request of agent dev under a lease whose task_id is key
// to the proxy's listener, in the background.
func (d *heldSyncDaemon) post(t *testing.T, key string) <-chan proxyAnswer {
	t.Helper()
	tok, err := d.proxy.Mint(aiproxy.Attribution{Agent: "dev", Iteration: "dev-1", TaskID: key})
	if err != nil {
		t.Fatal(err)
	}
	answer := make(chan proxyAnswer, 1)
	go func() { answer <- postProxy(d.proxy.BaseURL(), tok) }()
	return answer
}

// mustNotAnswerYet requires that answer stays empty for a while: well inside
// the ready wait (taskRegistrationsWait), so a proxy that serves only after
// the first sync of the limits cannot answer.
func mustNotAnswerYet(t *testing.T, answer <-chan proxyAnswer) {
	t.Helper()
	select {
	case got := <-answer:
		t.Fatalf("the proxy answered %d %q (err %v) before the first sync of the limits", got.code, got.body, got.err)
	case <-time.After(300 * time.Millisecond):
	}
}

// TestProxyServesAfterTheFirstLimitsSync: after a restart the proxy's
// listener is bound, and running iterations send requests, before the tasks
// worker has registered the budgets. A request under a task whose budget is
// spent that arrives then gets no answer until the first sync of the limits
// ended, and is then refused, never served.
func TestProxyServesAfterTheFirstLimitsSync(t *testing.T) {
	t.Parallel()
	base := newBudgetBase(t)
	seedSpentTree(t, paths.New(base).DB())
	d := startHeldSyncDaemon(t, base)
	answer := d.post(t, "UP-kid")
	mustNotAnswerYet(t, answer)
	close(d.release)
	select {
	case got := <-answer:
		if got.err != nil || got.code != http.StatusTooManyRequests || got.body != refusalBody("UP-root") {
			t.Fatalf("answer = %d %q (err %v); want 429 %s", got.code, got.body, got.err, refusalBody("UP-root"))
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the proxy never answered after the first sync of the limits")
	}
}

// TestStopDuringTheFirstLimitsSync: a daemon stopped while its proxy waits
// for the first sync of the limits returns without error, never serves the
// waiting request, and closes the proxy's listener in its stop.
func TestStopDuringTheFirstLimitsSync(t *testing.T) {
	t.Parallel()
	base := newBudgetBase(t)
	seedSpentTree(t, paths.New(base).DB())
	d := startHeldSyncDaemon(t, base)
	addr := d.proxy.Addr()
	answer := d.post(t, "UP-kid")
	mustNotAnswerYet(t, answer)
	d.cancel()
	select {
	case err := <-d.done:
		if err != nil {
			t.Fatalf("Run = %v; want a clean stop", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("daemon did not stop during the first sync of the limits")
	}
	select {
	case got := <-answer:
		if got.err == nil {
			t.Fatalf("the waiting request was answered %d %q; want it dropped", got.code, got.body)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the waiting request was neither answered nor dropped after the stop")
	}
	if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
		_ = c.Close()
		t.Fatalf("the proxy listener %s still accepts after the stop", addr)
	}
	steps := d.steps.get()
	for _, step := range []string{"ai-proxy", "ai-proxy-listener"} {
		if !slices.Contains(steps, step) {
			t.Errorf("shutdown steps = %v; want %s", steps, step)
		}
	}
	d.done <- nil // for the cleanup, which waits on done again
}
