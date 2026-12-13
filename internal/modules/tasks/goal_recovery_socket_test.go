package tasksmodule

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/agent"
	"github.com/alekzonder/tariboy/internal/mail"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/moduleapi"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/plugins"
)

const recoveryFinish = `INSERT INTO module_events(type,agent,ts,data) VALUES
 ('iteration.finished','worker','2026-09-03T11:59:30Z','{"iteration":"finished","finished_at":"2026-09-03T11:59:30Z","focus_key":"T-2"}');`
const recoveryEvidence = "SELECT completion_seq||':'||completion_id FROM goal_owners"
const recoveryLetters = "SELECT idempotency_key FROM mail WHERE kind='task.goal' ORDER BY seq"
const recoveryKey = "task-goal:worker:T-2:1:finished"

func (h *privateFixture) seedRecovery() {
	h.goalAt(9)
	for _, key := range []string{"T-1", "T-2"} {
		seedTask(h.t, h.db.goals, key, "agent:worker", "P2", "open", modkit.FormatTime(goalNow))
	}
	h.privateExec("UPDATE task_agent_goals SET current_task_key='T-2'")
	seedTerminalIteration(h.t, h.core, "different", "worker")
	h.seed(recoveryFinish)
}

// Use the host-issued Tasks identity for guarded mail, field writes and audit.
// The reference grant and lifecycle subscriptions are local to this fixture.
func (h *privateFixture) recoveryCore(wrap func(http.Handler) http.Handler, audits *atomic.Int32) plugins.EmbeddedEnv {
	t := h.t
	t.Helper()
	m, err := plugins.ManifestOf(Manifest("1"))
	if err != nil {
		t.Fatal(err)
	}
	m.Permissions = append(m.Permissions, modproto.PermAgentsReferences)
	m.Events = append(m.Events, modproto.EventAgentCreated, modproto.EventAgentRemoved)
	env, err := h.host.AddEmbedded(m)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.host.StopEmbedded(m.Name) })
	cfg := h.apiConfig()
	cfg.Mail = mail.New(h.core, func() time.Time { return goalNow }, goalDirectory{h.core})
	cfg.KindOwner = h.host.MailKindOwner
	cfg.Fields = agent.NewStore(h.core)
	cfg.Removing = h.refs.Removing
	if audits != nil {
		cfg.AuditRedelivery = func(string, modproto.RedeliveryAuditRequest) { audits.Add(1) }
	}
	api := moduleapi.New(cfg)
	t.Cleanup(api.StopOperations)
	var handler http.Handler = api
	if wrap != nil {
		handler = wrap(handler)
	}
	servePoolSocket(t, env.Socket, handler)
	return env
}

func (h *privateFixture) recoveryRuntime(env plugins.EmbeddedEnv) *Runtime {
	t := h.t
	t.Helper()
	core, err := modkit.NewStrictGoalReader(modkit.NewClient(env.Socket, env.Token))
	if err != nil {
		t.Fatal(err)
	}
	svc := h.privateService(core)
	svc.SetMailroom(core)
	r := &Runtime{cfg: RuntimeConfig{Log: slog.Default()}, service: svc, goalStore: h.db.goals, dispatch: newWorkflowIngressSignal()}
	r.customerEvents = &CustomerEvents{Core: core, Cursor: svc, Apply: svc.ApplyCustomerRename}
	adopted := r.customerEvents.Adopted()
	r.goal = NewReconciler(ReconcilerConfig{Agents: core, GoalStore: r.goalStore, Mail: core, Adopted: adopted, Clock: func() time.Time { return goalNow }})
	r.goal.auditRedelivery = core.AuditRedelivery
	r.publisher = NewPublisher(h.db.writer, core, time.Now, nil)
	r.publisher.SetAdoptionBarrier(adopted)
	r.publisher.SetCloser(svc)
	r.publisher.SetAfterCloses(r.goal.Signal)
	svc.SetOutboxSignal(r.publisher.Signal)
	r.goalProjection = &ProjectionWorker{Store: r.goalStore, Agents: core, Project: core.ProjectAgentField, BeforeSync: r.drainIterationEvents}
	r.goalStore.SetProjectionSink(r.goalProjection)
	r.iterationEvents = r.newIterationEvents(withWorkflowDispatch(r.goal.Signal, r.dispatch.Signal))
	r.iterationEvents.Core = core
	return r
}

func awaitRecovery[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(10 * time.Second):
		t.Fatal("Goal recovery barrier timed out")
	}
	panic("unreachable")
}

func startCustomer(t *testing.T, r *Runtime) {
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); r.followCustomerEvents(ctx) }()
	t.Cleanup(func() { cancel(); awaitRecovery(t, done) })
	r.iterationEvents.setLifetime(ctx)
	awaitRecovery(t, r.customerEvents.Adopted())
}

func TestGoalRecoveryAdmission(t *testing.T) {
	h := newPrivateFixture(t)
	h.seedRecovery()
	var closes atomic.Int32
	env := h.recoveryCore(func(api http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
			if q.URL.Path == modproto.APIPrefix+"mail/close" {
				closes.Add(1)
			}
			api.ServeHTTP(w, q)
		})
	}, nil)
	r := h.recoveryRuntime(env)
	startCustomer(t, r)
	ctx := t.Context()
	v, err := r.goal.agents.Agent(ctx, "worker")
	if err != nil {
		t.Fatal(err)
	}
	prep := Preparer{Goals: r.goalStore, Tasks: r.service, Drain: r.drainIterationEvents}
	req := modproto.IterationPrepareRequest{Agent: v.Name, AgentConfig: v, DryRun: true, At: goalNow}
	if _, err := prep.Prepare(ctx, req); err == nil {
		t.Error("early preview")
	}
	if _, err := r.service.DispatchPending(ctx); err == nil {
		t.Error("early assignment")
	}
	if err := r.goalProjection.Sync(ctx, "worker"); err == nil {
		t.Error("early projection")
	}
	drain(t, r.iterationEvents)
	if closes.Load() != 0 {
		t.Errorf("closed during recovery")
	}
	checkSchemaRows(t, h.core.Reader(), recoveryLetters)
	checkSchemaRows(t, h.db.reader, recoveryEvidence, "1:finished")
	checkSchemaRows(t, h.db.reader, "SELECT json_extract(request,'$.if_recipient.source_seq') FROM task_mail_close_outbox", "1")
	_ = r.goal.Reconcile(ctx, "", "")
	checkSchemaRows(t, h.core.Reader(), recoveryLetters)
	if err := r.publisher.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if closes.Load() != 1 {
		t.Fatal("missing close")
	}
	if err := r.goal.Reconcile(ctx, "", ""); err != nil {
		t.Fatal(err)
	}
	checkSchemaRows(t, h.core.Reader(), recoveryLetters, recoveryKey)
	checkSchemaRows(t, h.db.reader, recoveryEvidence, "0:")
	h.checkTransition(9, "T-2", modkit.FormatTime(goalNow))
	if _, err := prep.Prepare(ctx, req); err != nil {
		t.Fatal(err)
	}
}

type recoveryCloseOutage struct {
	tasks.Mailroom
	sequences []int64
}

func (m *recoveryCloseOutage) CloseMail(ctx context.Context, req modproto.MailCloseRequest) (int, error) {
	if req.IfRecipient == nil {
		return 0, errors.New("missing iteration close guard")
	}
	m.sequences = append(m.sequences, req.IfRecipient.SourceSeq)
	if len(m.sequences) == 1 {
		return 0, modkit.ErrCoreNotReady
	}
	return m.Mailroom.CloseMail(ctx, req)
}

func TestGoalRecoveryRetriesBothClosesAndWakesForLatestCompletion(t *testing.T) {
	h := newPrivateFixture(t)
	h.seedRecovery()
	h.seed(strings.Replace(recoveryFinish, `"finished"`, `"second"`, 1))
	r := h.recoveryRuntime(h.recoveryCore(nil, nil))
	startCustomer(t, r)
	ctx := t.Context()
	m := mail.New(h.core, func() time.Time { return goalNow.Add(-time.Hour) }, goalDirectory{h.core})
	letters, err := m.Send(mail.Letter{To: "agent:worker", From: SenderGoal, Kind: KindGoal, Body: "working", Data: map[string]any{"task_key": "T-2"}})
	if err != nil || len(letters) != 1 {
		t.Fatalf("seed open Goal letter: %v, %v", letters, err)
	}
	room := &recoveryCloseOutage{Mailroom: r.publisher.mail}
	r.service.SetMailroom(room)
	drain(t, r.iterationEvents)
	const pending = "SELECT json_extract(request,'$.if_recipient.source_seq') FROM task_mail_close_outbox ORDER BY id"
	checkSchemaRows(t, h.db.reader, pending, "1", "2")

	if err := r.publisher.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(room.sequences, []int64{1}) {
		t.Fatalf("close sequences during outage = %v, want [1]", room.sequences)
	}
	checkSchemaRows(t, h.db.reader, pending, "1", "2")
	if err := r.goal.Reconcile(ctx, "", ""); err != nil {
		t.Fatal(err)
	}
	checkSchemaRows(t, h.core.Reader(), "SELECT id FROM mail WHERE kind='task.goal'", letters[0].ID)
	checkSchemaRows(t, h.db.reader, recoveryEvidence, "2:second")

	// Discard the initial wake so only the retry can wake this pass.
	select {
	case <-r.goal.signals:
	default:
	}
	if err := r.publisher.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(room.sequences, []int64{1, 1, 2}) {
		t.Fatalf("close sequences after retry = %v, want [1 1 2]", room.sequences)
	}
	checkSchemaRows(t, h.db.reader, pending)
	select {
	case <-r.goal.signals:
	default:
		t.Fatal("retry did not wake the Goal reconciler")
	}
	if err := r.goal.Reconcile(ctx, "", ""); err != nil {
		t.Fatal(err)
	}
	checkSchemaRows(t, h.core.Reader(), "SELECT idempotency_key FROM mail WHERE kind='task.goal' AND answered_at=''", "task-goal:worker:T-2:1:second")
	checkSchemaRows(t, h.db.reader, recoveryEvidence, "0:")
}

func TestGoalRecoveryShutdown(t *testing.T) {
	h := newPrivateFixture(t)
	r, strict := h.transitionRuntime()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	p := r.iterationEvents
	polling, preload, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	p.Core = recoveryEvents{strict, func(ctx context.Context, after int64, types []string, wait time.Duration) ([]modproto.Event, error) {
		if wait > 0 {
			close(polling)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return strict.Events(ctx, after, types, wait)
	}}
	p.Prepare = func(ctx context.Context, e modproto.Event, _ uint64) (func() error, error) {
		close(preload)
		<-ctx.Done()
		<-release
		return nil, ctx.Err()
	}
	done := make(chan error, 1)
	go func() { done <- p.Run(ctx) }()
	awaitRecovery(t, polling)
	h.seed(`INSERT INTO module_events(type,agent,ts,data) VALUES ('agent.changed','worker','2026-09-03T11:58:00Z','{"reason":"start"}')`)
	caller, cancel := context.WithCancel(ctx)
	defer cancel()
	left := make(chan error, 1)
	go func() { left <- r.drainIterationEvents(caller) }()
	awaitRecovery(t, preload)
	cancel()
	if err := awaitRecovery(t, left); !errors.Is(err, context.Canceled) || ctx.Err() != nil {
		t.Fatalf("caller %v worker %v", err, ctx.Err())
	}
	stop()
	awaitRecovery(t, p.recovery.shutdown.Done())
	select {
	case <-done:
		t.Fatal("Run returned while a drain preload still held the store")
	default:
	}
	resume()
	if err := awaitRecovery(t, done); err != nil {
		t.Fatal(err)
	}
}

func TestGoalRecoveryInvalidatesAdmission(t *testing.T) {
	h := newPrivateFixture(t)
	h.goalAt(9)
	r := h.recoveryRuntime(h.recoveryCore(nil, nil))
	startCustomer(t, r)
	p := r.iterationEvents
	drain(t, p)
	if err := r.publisher.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	work, err := r.goal.Prepare(t.Context(), "worker", "")
	if err != nil {
		t.Fatal(err)
	}
	h.seed(`INSERT INTO module_events(type,agent,ts,data) VALUES ('agent.changed','worker','2026-09-03T11:58:00Z','{"reason":"start"}')`)
	drain(t, p)
	if err := r.goal.Complete(t.Context(), work); err != nil {
		t.Fatalf("ordinary event invalidated admission: %v", err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	h.project = func(views []modproto.AgentView) ([]modproto.AgentView, error) {
		select {
		case <-entered:
		default:
			close(entered)
			<-release
		}
		return views, nil
	}
	done := make(chan error, 1)
	go func() { done <- p.recoverGoals(t.Context()) }()
	awaitRecovery(t, entered)
	(&poolRemoval{privateFixture: h}).probeWriters()
	ctx := t.Context()
	prep := Preparer{Goals: r.goalStore, Tasks: r.service, Drain: r.drainIterationEvents}
	req := modproto.IterationPrepareRequest{Agent: "worker", AgentConfig: work.view, At: goalNow}
	if _, err := prep.Prepare(ctx, req); !errors.Is(err, modkit.ErrCoreNotReady) {
		t.Errorf("prepare: %v", err)
	}
	if _, err := prep.Tidy(ctx, modproto.MailTidyRequest{Agent: "worker"}); !errors.Is(err, modkit.ErrCoreNotReady) {
		t.Errorf("tidy: %v", err)
	}
	setter := GoalSetter{Tasks: r.service, Goals: r.goalStore}
	if _, err := setter.Select(ctx, "worker", "active", "T-1"); !errors.Is(err, modkit.ErrCoreNotReady) {
		t.Errorf("selection: %v", err)
	}
	if err := r.publisher.Flush(ctx); !errors.Is(err, modkit.ErrCoreNotReady) {
		t.Errorf("publisher: %v", err)
	}
	if err := r.goalProjection.SyncAll(ctx); !errors.Is(err, modkit.ErrCoreNotReady) {
		t.Errorf("projection: %v", err)
	}
	resume()
	if err := awaitRecovery(t, done); err != nil {
		t.Fatal(err)
	}
	if err := r.publisher.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if err := r.goal.Complete(ctx, work); !errors.Is(err, modkit.ErrCoreNotReady) {
		t.Fatalf("accepted stale pass: %v", err)
	}
}

func TestGoalRecoveryCompletionFailure(t *testing.T) {
	h := newPrivateFixture(t)
	h.seedRecovery()
	h.seed("DELETE FROM module_events")
	var failAgent, failHistory, loseReply atomic.Bool
	env := h.recoveryCore(func(api http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
			switch {
			case strings.HasSuffix(q.URL.Path, "/agents/worker") && failAgent.Load(), strings.HasSuffix(q.URL.Path, "/iterations/terminal") && failHistory.Load():
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
			case strings.HasSuffix(q.URL.Path, "/mail/send") && loseReply.Swap(false):
				api.ServeHTTP(httptest.NewRecorder(), q)
			default:
				api.ServeHTTP(w, q)
			}
		})
	}, nil)
	r := h.recoveryRuntime(env)
	startCustomer(t, r)
	ctx, p := t.Context(), r.iterationEvents
	drain(t, p)
	if err := r.publisher.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	h.seed(recoveryFinish)
	failAgent.Store(true)
	if err := p.Drain(ctx); err == nil || p.saved != 1 {
		t.Fatalf("unverified agent: %v cursor=%d", err, p.saved)
	}
	failAgent.Store(false)
	failHistory.Store(true)
	h.privateExec("CREATE TRIGGER reject_finish BEFORE UPDATE OF completion_id ON goal_owners BEGIN SELECT RAISE(FAIL,'completion failed'); END")
	if err := p.Drain(ctx); err == nil || p.saved != 1 {
		t.Fatalf("missing evidence: %v cursor=%d", err, p.saved)
	}
	h.privateExec("DROP TRIGGER reject_finish")
	drain(t, p)
	failHistory.Store(false)
	checkSchemaRows(t, h.db.reader, recoveryEvidence, "2:finished")
	checkSchemaRows(t, h.db.reader, "SELECT seq FROM task_event_cursor WHERE name='iteration'", "2")
	r.goal.clock = func() time.Time { return goalNow.Add(-time.Minute) }
	if err := r.goal.Reconcile(ctx, "", ""); err != nil {
		t.Fatal(err)
	}
	checkSchemaRows(t, h.core.Reader(), recoveryLetters)
	checkSchemaRows(t, h.db.reader, recoveryEvidence, "2:finished")
	r.goal.clock = func() time.Time { return goalNow }
	loseReply.Store(true)
	if err := r.goal.Reconcile(ctx, "", ""); err == nil {
		t.Fatal("lost reply considered successful")
	}
	checkSchemaRows(t, h.core.Reader(), recoveryLetters, recoveryKey)
	checkSchemaRows(t, h.db.reader, recoveryEvidence, "2:finished")
	h.checkTransition(9, "T-2", transitionTime)
	r.goal.clock = func() time.Time { return goalNow.Add(time.Minute) }
	if err := r.goal.Reconcile(ctx, "", ""); err != nil {
		t.Fatal(err)
	}
	checkSchemaRows(t, h.core.Reader(), recoveryLetters, recoveryKey)
	checkSchemaRows(t, h.db.reader, recoveryEvidence, "0:")
	h.checkTransition(9, "T-2", modkit.FormatTime(goalNow))
}

func TestGoalRecoveryAdoption(t *testing.T) {
	for _, phase := range []string{"stop", "deliver"} {
		t.Run(phase, func(t *testing.T) {
			h := newPrivateFixture(t)
			h.seedRecovery()
			h.seed(`INSERT INTO module_events(type,agent,ts,data) VALUES ('customer.renamed','','2026-09-03T11:59:31Z','{"previous":"user:customer","current":"user:test"}')`)
			seedIteration(t, h.core, "finished", agent.IterationHarnessError, goalNow.Add(-time.Minute))
			var audits atomic.Int32
			sent := make(chan struct{}, 1)
			env := h.recoveryCore(func(api http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
					api.ServeHTTP(w, q)
					if strings.HasSuffix(q.URL.Path, "/audit/redelivery") {
						sent <- struct{}{}
					}
				})
			}, &audits)
			r := h.recoveryRuntime(env)
			r.mailroom.bind(r.iterationEvents.Core)
			r.module = &Module{}
			entered, release, empty := make(chan struct{}), make(chan struct{}), make(chan struct{})
			r.customerEvents.Apply = func(ctx context.Context, from, to string) error {
				close(entered)
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-release:
					return r.service.ApplyCustomerRename(ctx, from, to)
				}
			}
			p := r.iterationEvents
			core := p.Core
			signalEmpty := sync.OnceFunc(func() { close(empty) })
			p.Core = recoveryEvents{core, func(ctx context.Context, after int64, types []string, wait time.Duration) ([]modproto.Event, error) {
				events, err := core.Events(ctx, after, types, wait)
				if len(types) > 1 && after == 1 && wait == 0 && err == nil && len(events) == 0 {
					signalEmpty()
				}
				return events, err
			}}
			ctx, cancel := context.WithCancel(t.Context())
			var wg sync.WaitGroup
			r.StartWorkers(ctx, wg.Go)
			done := make(chan struct{})
			go func() { wg.Wait(); close(done) }()
			defer func() { cancel(); awaitRecovery(t, done) }()
			awaitRecovery(t, entered)
			awaitRecovery(t, empty)
			checkSchemaRows(t, h.db.reader, recoveryEvidence, "1:finished")
			checkSchemaRows(t, h.core.Reader(), recoveryLetters)
			if phase == "stop" {
				return
			}
			close(release)
			awaitRecovery(t, sent)
			if audits.Load() != 1 {
				t.Fatalf("audits=%d", audits.Load())
			}
			checkSchemaRows(t, h.db.reader, "SELECT seq FROM task_event_cursor WHERE name='customer'", "2")
			checkSchemaRows(t, h.db.reader, recoveryEvidence, "0:")
			h.checkTransition(9, "T-2", modkit.FormatTime(goalNow))
			checkSchemaRows(t, h.core.Reader(), recoveryLetters, recoveryKey)
		})
	}
}

func TestGoalRecoveryRetryPrecedence(t *testing.T) {
	h := newPrivateFixture(t)
	h.seedRecovery()
	seedIteration(t, h.core, "later", agent.IterationHarnessError, goalNow.Add(-time.Minute))
	var audits atomic.Int32
	r := h.recoveryRuntime(h.recoveryCore(nil, &audits))
	startCustomer(t, r)
	drain(t, r.iterationEvents)
	if err := r.publisher.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := r.goal.Reconcile(t.Context(), "", ""); err != nil {
			t.Fatal(err)
		}
	}
	checkSchemaRows(t, h.core.Reader(), recoveryLetters, "task-goal:worker:T-2:1:later")
	checkSchemaRows(t, h.db.reader, recoveryEvidence, "1:finished")
	if audits.Load() != 1 {
		t.Fatalf("audits=%d", audits.Load())
	}
}

func TestGoalRecoveryShutdownSweep(t *testing.T) {
	h := newPrivateFixture(t)
	r, strict := h.transitionRuntime()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	p := r.iterationEvents
	polling, sweep := make(chan struct{}), make(chan struct{})
	p.Core = recoveryEvents{strict, func(ctx context.Context, after int64, types []string, wait time.Duration) ([]modproto.Event, error) {
		if wait > 0 {
			close(polling)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		select {
		case <-polling:
			close(sweep)
			<-ctx.Done()
			return nil, ctx.Err()
		default:
			return strict.Events(ctx, after, types, wait)
		}
	}}
	done := make(chan error, 1)
	go func() { done <- p.Run(ctx) }()
	awaitRecovery(t, polling)
	swept := make(chan error, 1)
	pass, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { swept <- p.recoverGoals(pass) }()
	awaitRecovery(t, sweep)
	stop()
	if err := awaitRecovery(t, done); err != nil {
		t.Fatal(err)
	}
	if err := p.acquire(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer p.release()
	if p.recovery.active != nil {
		t.Fatal("Run left a periodic recovery in flight")
	}
	if err := awaitRecovery(t, swept); !errors.Is(err, context.Canceled) {
		t.Fatalf("sweep: %v", err)
	}
}
