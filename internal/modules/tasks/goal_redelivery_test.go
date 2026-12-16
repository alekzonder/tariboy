package tasksmodule

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"math"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	coregroups "github.com/alekzonder/tariboy/internal/core/groups"
	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	basestore "github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// seedIteration appends an iteration of worker that ended at ended ("" while
// it runs).
func seedIteration(t *testing.T, base *basestore.Store, id string, status agent.IterationStatus, ended time.Time) {
	t.Helper()
	endedAt := ""
	if status != agent.IterationRunning {
		endedAt = basestore.FormatTime(ended)
	}
	if _, err := base.DB.Exec(`INSERT INTO iterations(id,agent,trigger,status,started_at,ended_at)
		VALUES (?,'worker','message',?,?,?)`, id, string(status), basestore.FormatTime(ended.Add(-time.Second)), endedAt); err != nil {
		t.Fatal(err)
	}
}

func TestFailureStreak(t *testing.T) {
	ended := goalNow.Add(-time.Minute)
	endedAt := basestore.FormatTime(ended)
	cases := []struct {
		name     string
		statuses []string // oldest first
		// LastEnded is read only for a failed newest iteration.
		want FailureStreak
	}{
		{"no iterations", nil, FailureStreak{}},
		{"done resets", []string{"harness_error", "timeout", "done"},
			FailureStreak{Count: 0, LastID: "it-3", LastStatus: "done"}},
		{"failures in a row", []string{"done", "harness_error", "timeout", "no_i_am_done"},
			FailureStreak{Count: 3, LastID: "it-4", LastStatus: "no_i_am_done", LastEnded: ended}},
		{"killed and failed are skipped", []string{"timeout", "killed", "harness_error", "failed", "no_i_am_done"},
			FailureStreak{Count: 3, LastID: "it-5", LastStatus: "no_i_am_done", LastEnded: ended}},
		{"last killed", []string{"timeout", "killed"},
			FailureStreak{Count: 1, LastID: "it-2", LastStatus: "killed"}},
		{"running", []string{"timeout", "running"},
			FailureStreak{Count: 1, LastID: "it-2", LastStatus: "running", Running: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Recent is rowid DESC: newest (last seeded) first.
			recent := make([]modproto.IterationView, len(tc.statuses))
			for i, status := range tc.statuses {
				recent[len(tc.statuses)-1-i] = modproto.IterationView{
					ID: fmt.Sprintf("it-%d", i+1), Status: status, EndedAt: endedAt}
			}
			view := modproto.AgentView{Name: "worker", GoalDeliveryCooldownS: 60}
			got, err := failureStreak(view, recent)
			if err != nil {
				t.Fatal(err)
			}
			tc.want.CooldownS = 60
			if got != tc.want {
				t.Fatalf("streak = %#v, want %#v", got, tc.want)
			}
			if tc.want.LastStatus == "running" && got.Failed() {
				t.Fatalf("a running newest iteration suppresses redelivery; streak = %#v", got)
			}
		})
	}
	t.Run("policy halted alone suppresses", func(t *testing.T) {
		view := modproto.AgentView{Name: "worker", GoalDeliveryCooldownS: 60, PolicyHalted: true, Halted: true}
		recent := []modproto.IterationView{{ID: "it-1", Status: "harness_error", EndedAt: endedAt}}
		got, err := failureStreak(view, recent)
		if err != nil || !got.Halted || got.Count != 1 {
			t.Fatalf("streak = %#v, %v; want a policy-halted failure", got, err)
		}
	})
	t.Run("idle only halted does not become policy halt", func(t *testing.T) {
		view := modproto.AgentView{Name: "worker", GoalDeliveryCooldownS: 60, Halted: true}
		recent := []modproto.IterationView{{ID: "it-1", Status: "harness_error", EndedAt: endedAt}}
		got, err := failureStreak(view, recent)
		if err != nil || got.Halted || got.Count != 1 || !got.Failed() {
			t.Fatalf("streak = %#v, %v; want an unhalted failure", got, err)
		}
	})
	t.Run("latest timeout needs stored precision", func(t *testing.T) {
		const raw = "2026-09-03T12:00:00.123Z"
		recent := []modproto.IterationView{{ID: "it-1", Status: "timeout", EndedAt: raw}}
		want := fmt.Sprintf("iteration it-1 ended_at: time is not in the stored format: %q", raw)
		if _, err := failureStreak(modproto.AgentView{}, recent); err == nil || err.Error() != want {
			t.Fatalf("failureStreak error = %v, want %q", err, want)
		}
	})
	t.Run("failure timestamp parses", func(t *testing.T) {
		view := modproto.AgentView{Name: "worker", GoalDeliveryCooldownS: 60}
		recent := []modproto.IterationView{{ID: "it-1", Status: "timeout", EndedAt: "not-a-time"}}
		if _, err := failureStreak(view, recent); err == nil {
			t.Fatal("an unreadable failure timestamp was accepted")
		}
	})
}

func TestFailureStreakConsumesExactlyRecent64(t *testing.T) {
	t.Parallel()
	view := modproto.AgentView{Name: "worker", GoalDeliveryCooldownS: 60}
	// Newest 64 are killed (skipped); only the 65th newest is a failure. A
	// streak over more than the recent 64 would count it.
	recent := make([]modproto.IterationView, 70)
	for i := range recent {
		recent[i] = modproto.IterationView{ID: fmt.Sprintf("it-%d", i), Status: "killed"}
	}
	recent[64] = modproto.IterationView{ID: "old-failure", Status: "timeout",
		EndedAt: basestore.FormatTime(goalNow)}
	got, err := failureStreak(view, recent)
	if err != nil {
		t.Fatal(err)
	}
	if got.Count != 0 || got.Failed() {
		t.Fatalf("streak = %#v; want no failure inside the recent 64", got)
	}
}

// TestLatestTerminalIterationUsesTerminalRowZero: the terminal projection is
// a distinct read from recent: row zero is the latest ended iteration even
// behind more than 64 newer running rows in recent.
func TestLatestTerminalIterationUsesTerminalRowZero(t *testing.T) {
	t.Parallel()
	endedAt := basestore.FormatTime(goalNow)
	terminal := []modproto.IterationView{
		{ID: "last-terminal", Status: "done", EndedAt: endedAt},
		{ID: "older-terminal", Status: "failed", EndedAt: basestore.FormatTime(goalNow.Add(-time.Hour))},
	}
	recent := make([]modproto.IterationView, 70)
	for i := range recent {
		recent[i] = modproto.IterationView{ID: fmt.Sprintf("running-%02d", i), Status: "running"}
	}
	if got := latestTerminalIteration(terminal); got != "last-terminal" {
		t.Fatalf("latest terminal = %q; want last-terminal (recent[0] is %q)", got, recent[0].ID)
	}
	if got := latestTerminalIteration(nil); got != "" {
		t.Fatalf("latest terminal of none = %q; want empty", got)
	}
	if got := latestTerminalIteration(recent); got != "running-00" {
		t.Fatalf("latestTerminalIteration trusts its terminal argument; got %q", got)
	}
}

func TestRedeliveryPause(t *testing.T) {
	for i, want := range []int{60, 120, 240, 480, 600, 600} {
		if got := redeliveryPauseSeconds(60, i+1); got != want {
			t.Fatalf("pause(60s, %d) = %d, want %d", i+1, got, want)
		}
	}
	for _, cooldown := range []int64{1, 60, 600, 601, 9_223_372_036, 9_223_372_037, 10_000_000_000, math.MaxInt} {
		if cooldown > math.MaxInt {
			continue
		}
		want := max(int(cooldown), 600)
		if got := redeliveryPauseSeconds(int(cooldown), 64); got != want {
			t.Errorf("pause(%ds, 64) = %d, want %d", cooldown, got, want)
		}
	}
	if got := redeliveryPauseSeconds(900, 3); got != 900 {
		t.Fatalf("pause(900s, 3) = %d, want 900", got)
	}
	if got := redeliveryPauseSeconds(1, 1<<30); got != 600 {
		t.Fatalf("pause(1s, 2^30) = %d, want 600", got)
	}
}

// fakeAudit records the events written for one agent.
type fakeAudit struct {
	mu     sync.Mutex
	events []auditEvent
}

type auditEvent struct {
	agent string
	modproto.RedeliveryAuditRequest
}

func (a *fakeAudit) record(_ context.Context, name string, req modproto.RedeliveryAuditRequest) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.events = append(a.events, auditEvent{name, req})
	return nil
}

func (a *fakeAudit) all() []auditEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]auditEvent(nil), a.events...)
}

// fakeTimers records the timers the reconciler arms.
type fakeTimers struct {
	mu     sync.Mutex
	armed  []time.Duration
	fns    []func()
	stoped []bool
}

func (f *fakeTimers) after(d time.Duration, fn func()) Stopper {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.armed = append(f.armed, d)
	f.fns = append(f.fns, fn)
	f.stoped = append(f.stoped, false)
	return fakeStopper{f, len(f.armed) - 1}
}

type fakeStopper struct {
	f *fakeTimers
	i int
}

func (s fakeStopper) Stop() bool {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	was := !s.f.stoped[s.i]
	s.f.stoped[s.i] = true
	return was
}

// redeliveryFixture is a worker with Goal T-1, its Goal letter already shown
// and closed by the iteration end, and a fake clock, audit log and timers.
type redeliveryFixture struct {
	t      *testing.T
	base   *basestore.Store
	mail   *mail.Mail
	core   tasks.Mailroom
	audit  *fakeAudit
	timers *fakeTimers
	now    time.Time
	r      *Reconciler
	seq    int
}

func newRedeliveryFixture(t *testing.T) *redeliveryFixture {
	t.Helper()
	s, base := openGoalStore(t)
	f := &redeliveryFixture{t: t, base: base, audit: &fakeAudit{}, timers: &fakeTimers{}, now: goalNow}
	seedAgent(t, base, "worker", goalNow.Add(-time.Hour))
	seedTask(t, s, "T-1", "agent:worker", "P0", "in_progress", "2026-09-01T00:00:00Z")
	execGoalCoreSQL(t, base, `UPDATE agents SET goal_delivery_cooldown_s=60 WHERE name='worker'`)
	f.mail = mail.New(f.base, func() time.Time { return f.now }, goalDirectory{f.base})
	f.core = goalCore(t, f.base, f.mail)
	f.r = f.reconciler(s)
	return f
}

func (f *redeliveryFixture) reconciler(s *GoalStore) *Reconciler {
	r := NewReconciler(ReconcilerConfig{
		GoalStore: s, Agents: goalProjection(f.base), Mail: f.core, Clock: func() time.Time { return f.now },
		Log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		AfterFunc: f.timers.after,
	})
	r.auditRedelivery = f.audit.record
	return r
}

// fail records a finished iteration with status that ends now and closes the
// open Goal letters, as the iteration end does; it returns the iteration ID.
func (f *redeliveryFixture) end(status agent.IterationStatus) string {
	f.t.Helper()
	f.seq++
	id := fmt.Sprintf("worker-%d", f.seq)
	seedIteration(f.t, f.base, id, status, f.now)
	if _, err := f.core.CloseMail(context.Background(), iterationEndClose(f.t, f.base, id, f.now)); err != nil {
		f.t.Fatal(err)
	}
	f.r.IterationCompleted("worker", id)
	return id
}

func (f *redeliveryFixture) reconcile() {
	f.t.Helper()
	if err := f.r.Reconcile(context.Background(), "", ""); err != nil {
		f.t.Fatal(err)
	}
}

// retries is the number of Goal letters with reason retry.
func (f *redeliveryFixture) retries() int {
	f.t.Helper()
	n := 0
	for _, l := range goalLetters(f.t, f.mail, "worker") {
		if l.Kind == "task.goal" && l.Data["reason"] == "retry" {
			n++
		}
	}
	return n
}

// expectPause checks that no retry goes out before pause and exactly one at
// pause, then returns the event written for it.
func (f *redeliveryFixture) expectPause(pause time.Duration) auditEvent {
	f.t.Helper()
	before, events := f.retries(), len(f.audit.all())
	start := f.now
	f.now = start.Add(pause - time.Second)
	f.reconcile()
	if got := f.retries(); got != before {
		f.t.Fatalf("retry letters %v after the failure = %d, want %d (pause %v)", pause-time.Second, got, before, pause)
	}
	f.now = start.Add(pause)
	f.reconcile()
	f.reconcile() // a second pass sends nothing more
	if got := f.retries(); got != before+1 {
		f.t.Fatalf("retry letters at the pause %v = %d, want %d", pause, got, before+1)
	}
	all := f.audit.all()
	if len(all) != events+1 {
		f.t.Fatalf("audit events = %#v, want one more", all)
	}
	return all[len(all)-1]
}

func TestRedeliveryLongCooldown(t *testing.T) {
	t.Parallel()
	if strconv.IntSize < 64 {
		t.Skip("requires a 64-bit cooldown")
	}
	for _, later := range []bool{false, true} {
		t.Run(fmt.Sprintf("laterDelivery=%t", later), func(t *testing.T) {
			testRedeliveryLongCooldown(t, later)
		})
	}
}

func testRedeliveryLongCooldown(t *testing.T, laterDelivery bool) {
	t.Helper()
	f := newRedeliveryFixture(t)
	tokens, token := embeddedTasksToken(t)
	api := moduleapi.New(moduleapi.Config{
		Tokens: tokens, Agents: moduleapi.NewStoreReader(agent.NewStore(f.base), coregroups.NewStore(f.base, time.Now)),
		AuditRedelivery: func(name string, req modproto.RedeliveryAuditRequest) {
			_ = f.audit.record(t.Context(), name, req)
		},
	})
	t.Cleanup(api.StopOperations)
	f.r.auditRedelivery = moduleapitest.Serve(t, api, token).AuditRedelivery

	execGoalCoreSQL(t, f.base, `UPDATE agents SET goal_delivery_cooldown_s=10000000000 WHERE name='worker'`)
	execGoalSQL(t, f.r.store, `INSERT INTO task_agent_goals(agent, current_task_key, last_delivery_at) VALUES ('worker','T-1','')`)
	ended := goalNow.Add(123456789)
	pauseDue := time.Unix(ended.Unix()+10_000_000_000, int64(ended.Nanosecond())).UTC()
	due := pauseDue
	last, letters := "", 0
	if laterDelivery {
		// An ordinary delivery after the failure has its own cooldown.
		f.now = ended.Add(time.Minute)
		f.reconcile()
		if n, err := f.core.CloseMail(t.Context(), iterationEndClose(t, f.base, "ordinary", f.now)); err != nil || n != 1 {
			t.Fatalf("closed %d ordinary letters, want one, err %v", n, err)
		}
		last, letters = basestore.FormatTime(f.now), 1
		due = pauseDue.Add(time.Minute)
	}
	seedIteration(t, f.base, "failed", agent.IterationTimeout, ended)
	check := func(at time.Time, retries int, timestamp string) {
		t.Helper()
		f.now = at
		f.reconcile()
		got := goalLetters(t, f.mail, "worker")
		if len(got) != letters+retries || f.retries() != retries || len(f.audit.all()) != retries {
			t.Fatalf("at %v, want %d retries, got letters %+v, audits %+v", at, retries, got, f.audit.all())
		}
		state, found, err := readGoalState(t.Context(), f.r.store.db, modproto.AgentView{Name: "worker"})
		if err != nil || !found || state.LastDeliveryAt != timestamp || state.CurrentTaskKey != "T-1" {
			t.Fatalf("at %v, want last delivery %q, got %+v, %v", at, timestamp, state, err)
		}
	}
	check(ended.AddDate(0, 3, 0), 0, last)
	if armed := f.timers.armed; len(armed) != 1 || armed[0] != 24*time.Hour {
		t.Fatalf("timers = %v, want one 24h recheck", armed)
	}
	if laterDelivery {
		check(pauseDue, 0, last)
	}
	check(due.Add(-1), 0, last)
	check(due, 1, basestore.FormatTime(due))
	check(due.Add(1), 1, basestore.FormatTime(due))
	ev := f.audit.all()[0]
	if ev.agent != "worker" || ev.IterationID != "failed" || ev.Subject != "T-1" ||
		ev.Failures != 1 || int64(ev.PauseS) != 10_000_000_000 || ev.LastStatus != "timeout" {
		t.Fatalf("redelivery audit = %+v", ev)
	}
}

func TestReconcileRedeliversAfterHarnessError(t *testing.T) {
	testRedeliversAfter(t, agent.IterationHarnessError)
}

func TestReconcileRedeliversAfterTimeout(t *testing.T) {
	testRedeliversAfter(t, agent.IterationTimeout)
}

func TestReconcileRedeliversAfterNoIAmDone(t *testing.T) {
	testRedeliversAfter(t, agent.IterationNoIAmDone)
}

func testRedeliversAfter(t *testing.T, status agent.IterationStatus) {
	t.Helper()
	f := newRedeliveryFixture(t)
	f.reconcile() // the first Goal letter
	f.now = f.now.Add(2 * time.Minute)
	id := f.end(status)
	if got := f.retries(); got != 0 {
		t.Fatalf("retry letters right after the failure = %d", got)
	}
	ev := f.expectPause(time.Minute)
	if ev.agent != "worker" || ev.IterationID != id ||
		ev.Subject != "T-1" || ev.Failures != 1 || ev.PauseS != 60 || ev.LastStatus != string(status) {
		t.Fatalf("event = %#v", ev)
	}
	letters := goalLetters(t, f.mail, "worker")
	if letters[0].Data["reason"] != "retry" || letters[0].AnsweredAt != "" {
		t.Fatalf("newest letter = %#v, want an open retry", letters[0])
	}
}

func TestReconcileRedeliveryBackoffAndReset(t *testing.T) {
	f := newRedeliveryFixture(t)
	f.reconcile()
	statuses := []agent.IterationStatus{"harness_error", "timeout", "no_i_am_done", "harness_error", "timeout", "harness_error"}
	pauses := []int{60, 120, 240, 480, 600, 600}
	for i, status := range statuses {
		f.end(status)
		ev := f.expectPause(time.Duration(pauses[i]) * time.Second)
		if ev.Failures != i+1 || ev.PauseS != pauses[i] || ev.LastStatus != string(status) {
			t.Fatalf("failure %d event = %#v", i+1, ev)
		}
	}
	f.end(agent.IterationDone)
	f.now = f.now.Add(time.Minute)
	f.end(agent.IterationTimeout)
	if ev := f.expectPause(time.Minute); ev.Failures != 1 || ev.PauseS != 60 {
		t.Fatalf("event after done = %#v; done resets the count", ev)
	}
}

func TestReconcileRedeliverySurvivesRestart(t *testing.T) {
	f := newRedeliveryFixture(t)
	f.reconcile()
	for _, pause := range []time.Duration{time.Minute, 2 * time.Minute} {
		f.end(agent.IterationTimeout)
		f.expectPause(pause)
	}
	f.end(agent.IterationHarnessError)
	// A new reconciler on the same database reads the count back: n = 3.
	f.r = f.reconciler(NewGoalStore(f.r.store.db, f.r.store.read))
	if ev := f.expectPause(4 * time.Minute); ev.Failures != 3 {
		t.Fatalf("event after restart = %#v", ev)
	}
}

func TestReconcileRedeliverySkipsRunningAndHalted(t *testing.T) {
	t.Run("running", func(t *testing.T) {
		f := newRedeliveryFixture(t)
		f.reconcile()
		f.end(agent.IterationTimeout)
		f.expectPause(time.Minute)
		// The retry letter started a new iteration that is still running and
		// shows it: nothing more goes out.
		seedIteration(t, f.base, "worker-run", agent.IterationRunning, f.now)
		f.now = f.now.Add(time.Hour)
		f.reconcile()
		if got, events := f.retries(), len(f.audit.all()); got != 1 || events != 1 {
			t.Fatalf("retries = %d events = %d while running; want 1 and 1", got, events)
		}
	})
	t.Run("halted", func(t *testing.T) {
		f := newRedeliveryFixture(t)
		f.reconcile()
		execGoalCoreSQL(t, f.base, `UPDATE agents SET error_reason='harness error (on_error=stop)' WHERE name='worker'`)
		f.end(agent.IterationHarnessError)
		f.now = f.now.Add(time.Hour)
		f.reconcile()
		if got, n := len(goalLetters(t, f.mail, "worker")), len(f.audit.all()); got != 1 || n != 0 {
			t.Fatalf("letters = %d events = %d for a halted loop; want 1 and 0", got, n)
		}
		// Start clears the halt: the next pass sends the Goal again.
		execGoalCoreSQL(t, f.base, `UPDATE agents SET error_reason='' WHERE name='worker'`)
		f.reconcile()
		if got := f.retries(); got != 1 {
			t.Fatalf("retries after start = %d, want 1", got)
		}
	})
	t.Run("killed", func(t *testing.T) {
		f := newRedeliveryFixture(t)
		f.reconcile()
		f.now = f.now.Add(2 * time.Minute)
		f.end(agent.IterationKilled)
		// The usual delivery applies: no retry letter and no event.
		if got, n := f.retries(), len(f.audit.all()); got != 0 || n != 0 {
			t.Fatalf("retries = %d events = %d after killed", got, n)
		}
		if got := len(goalLetters(t, f.mail, "worker")); got != 2 {
			t.Fatalf("letters after killed = %d, want the usual next Goal", got)
		}
	})
}

func TestReconcileRedeliveryArmsTimer(t *testing.T) {
	f := newRedeliveryFixture(t)
	f.reconcile()
	f.end(agent.IterationTimeout)
	f.timers.mu.Lock()
	armed := append([]time.Duration(nil), f.timers.armed...)
	f.timers.mu.Unlock()
	if len(armed) != 1 || armed[0] != time.Minute {
		t.Fatalf("timers = %v, want one for the 1m pause", armed)
	}
	// A later due date keeps the armed timer.
	f.now = f.now.Add(10 * time.Second)
	f.reconcile()
	f.timers.mu.Lock()
	if len(f.timers.armed) != 1 {
		t.Fatalf("timers = %v; a later pass re-armed the same due date", f.timers.armed)
	}
	fire := f.timers.fns[0]
	f.timers.mu.Unlock()
	// The timer wakes a full pass through Signal.
	fire()
	select {
	case <-f.r.signals:
	default:
		t.Fatal("the timer did not signal the reconciler")
	}
	// After it fired, the next pass arms a timer again.
	f.reconcile()
	f.timers.mu.Lock()
	defer f.timers.mu.Unlock()
	if len(f.timers.armed) != 2 || f.timers.armed[1] != 50*time.Second {
		t.Fatalf("timers = %v, want a second one for the remaining 50s", f.timers.armed)
	}
}

func TestReconcileRedeliveryArmsTimerLongCooldown(t *testing.T) {
	t.Parallel()
	if strconv.IntSize < 64 {
		t.Skip("requires a 64-bit cooldown")
	}
	f := newRedeliveryFixture(t)
	execGoalCoreSQL(t, f.base, `UPDATE agents SET goal_delivery_cooldown_s=10000000000 WHERE name='worker'`)
	seedIteration(t, f.base, "failed", agent.IterationTimeout, f.now)
	f.reconcile()
	if armed := f.timers.armed; len(armed) != 1 || armed[0] != 24*time.Hour {
		t.Fatalf("timers = %v, want one 24h recheck", armed)
	}

	execGoalCoreSQL(t, f.base, `UPDATE agents SET goal_delivery_cooldown_s=60 WHERE name='worker'`)
	f.reconcile()
	if armed := f.timers.armed; len(armed) != 2 || armed[1] != time.Minute || !f.timers.stoped[0] {
		t.Fatalf("timers = %v, stopped = %v, want 1m replacing 24h", armed, f.timers.stoped)
	}
	f.timers.fns[0]() // A late callback may signal a pass, but cannot clear the new timer.
	select {
	case <-f.r.signals:
	default:
		t.Fatal("late callback did not signal")
	}
	f.reconcile()
	if len(f.timers.armed) != 2 || f.r.timer == nil || f.timers.stoped[1] || len(goalLetters(t, f.mail, "worker")) != 0 {
		t.Fatal("late callback disturbed the replacement timer or sent a Goal")
	}
	f.r.stopRedeliveryTimer()
	if !f.timers.stoped[1] || f.r.timer != nil {
		t.Fatal("shutdown left the replacement timer armed")
	}

	// Restart after the old deadline. The new setting still applies.
	execGoalCoreSQL(t, f.base, `UPDATE agents SET goal_delivery_cooldown_s=90 WHERE name='worker'`)
	f.r = f.reconciler(NewGoalStore(f.r.store.db, f.r.store.read))
	f.now = f.now.Add(time.Minute)
	f.reconcile()
	if armed := f.timers.armed; len(armed) != 3 || armed[2] != 30*time.Second || f.retries() != 0 {
		t.Fatalf("timers after restart = %v, want 30s remaining and no delivery", armed)
	}
	if ev := f.expectPause(30 * time.Second); ev.PauseS != 90 {
		t.Fatalf("audit after restart = %+v, want full 90s pause", ev)
	}
}

func TestReconcileRedeliveryEarlierDueRearms(t *testing.T) {
	f := newRedeliveryFixture(t)
	f.r.armRedelivery(f.now.Add(5 * time.Minute))
	f.r.armRedelivery(f.now.Add(time.Minute))
	f.r.armRedelivery(f.now.Add(3 * time.Minute))
	f.timers.mu.Lock()
	defer f.timers.mu.Unlock()
	if len(f.timers.armed) != 2 || f.timers.armed[1] != time.Minute || !f.timers.stoped[0] || f.timers.stoped[1] {
		t.Fatalf("timers = %v stopped = %v; an earlier due date replaces the timer", f.timers.armed, f.timers.stoped)
	}
}

func TestReconcileRedeliveryFailedMark(t *testing.T) {
	t.Parallel()
	f := newRedeliveryFixture(t)
	seedIteration(t, f.base, "worker-failed", agent.IterationTimeout, f.now.Add(-time.Hour))
	execGoalSQL(t, f.r.store, `CREATE TRIGGER fail_mark BEFORE UPDATE OF last_delivery_at ON task_agent_goals
		BEGIN SELECT RAISE(ABORT,'mark failed'); END`)
	if err := f.r.Reconcile(t.Context(), "worker", ""); err == nil {
		t.Fatal("expected marking delivery to fail")
	}
	execGoalSQL(t, f.r.store, `DROP TRIGGER fail_mark`)
	if n, err := f.core.CloseMail(t.Context(), iterationEndClose(t, f.base, "worker-failed", f.now)); err != nil || n != 1 {
		t.Fatalf("closed %d retry letters, want one, err %v", n, err)
	}
	f.now = f.now.Add(time.Hour)
	f.reconcile()
	if f.retries() != 1 || len(f.audit.all()) != 0 {
		t.Fatal("a failed delivery mark must not be audited or retried")
	}
}
