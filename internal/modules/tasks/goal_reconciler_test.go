package tasksmodule

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/agent"
	"github.com/alekzonder/tariboy/internal/mail"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/moduleapi"
	"github.com/alekzonder/tariboy/internal/moduleapi/moduleapitest"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	basestore "github.com/alekzonder/tariboy/internal/store"
)

func TestReconcilerSendsGoalLetter(t *testing.T) {
	r, messageBus, _ := seededGoalReconciler(t)
	if err := r.Reconcile(context.Background(), "", ""); err != nil {
		t.Fatal(err)
	}
	msg := onlyGoalMessage(t, messageBus, "worker")
	if msg.Kind != "task.goal" || msg.To != "agent:worker" || msg.From != SenderGoal || !msg.NeedsReply ||
		msg.Data["task_key"] != "T-1" || msg.Data["reason"] != "selected" {
		t.Fatalf("letter = %#v", msg)
	}
}

func TestReconcilerGoalGenerations(t *testing.T) {
	tests := []struct {
		name       string
		want       int
		wantReason string
		run        func(*testing.T, *Reconciler, *mail.Mail, *basestore.Store) error
	}{
		{
			name: "startup_duplicate", want: 1, wantReason: "selected",
			run: func(t *testing.T, r *Reconciler, _ *mail.Mail, _ *basestore.Store) error {
				if err := r.Reconcile(context.Background(), "", ""); err != nil {
					return err
				}
				return r.Reconcile(context.Background(), "", "")
			},
		},
		{
			name: "recovery_duplicate", want: 1, wantReason: "selected",
			run: func(t *testing.T, r *Reconciler, messageBus *mail.Mail, base *basestore.Store) error {
				seedTerminalIteration(t, base, "iter-7", "worker")
				if err := r.Reconcile(context.Background(), "", ""); err != nil {
					return err
				}
				restarted := NewReconciler(ReconcilerConfig{GoalStore: NewGoalStore(base.DB, base.Reader()), Agents: goalProjection(base), Mail: goalCore(t, base, messageBus), Clock: func() time.Time { return goalNow }})
				return restarted.Reconcile(context.Background(), "", "")
			},
		},
		{
			name: "terminal_iteration_once", want: 1, wantReason: "iteration_completed",
			run: func(t *testing.T, r *Reconciler, _ *mail.Mail, _ *basestore.Store) error {
				r.IterationCompleted("worker", "iter-7")
				r.IterationCompleted("worker", "iter-7")
				return nil
			},
		},
		{
			name: "waiting_customer", want: 0,
			run: func(t *testing.T, r *Reconciler, _ *mail.Mail, base *basestore.Store) error {
				s := r.store
				if _, err := s.ReconcileAgent(context.Background(), testGoalView(t, s, "worker"), goalNow); err != nil {
					return err
				}
				updateTask(t, s, "T-1", "status", "wait_customer")
				seedCustomerWait(t, s, "T-1", goalNow.Add(-time.Minute), false)
				return r.Reconcile(context.Background(), "", "")
			},
		},
		{
			name: "no_candidate", want: 0,
			run: func(t *testing.T, r *Reconciler, _ *mail.Mail, base *basestore.Store) error {
				updateTask(t, r.store, "T-1", "status", "done")
				return r.Reconcile(context.Background(), "", "")
			},
		},
		{
			name: "disabled_agent", want: 0,
			run: func(t *testing.T, r *Reconciler, _ *mail.Mail, base *basestore.Store) error {
				if _, err := base.DB.Exec(`UPDATE agents SET enabled=0 WHERE name='worker'`); err != nil {
					return err
				}
				return r.Reconcile(context.Background(), "", "")
			},
		},
		{
			name: "first_publish_fails", want: 1, wantReason: "selected",
			run: func(t *testing.T, seeded *Reconciler, messageBus *mail.Mail, base *basestore.Store) error {
				s := seeded.store
				seedAgent(t, s, "broken", goalNow.Add(-time.Hour))
				seedTask(t, s, "T-2", "agent:broken", "P0", "open", "2026-09-01T00:00:00Z")
				failing := &failOncePublisher{Mailroom: goalCore(t, base, messageBus), to: "agent:broken"}
				r := NewReconciler(ReconcilerConfig{GoalStore: s, Agents: goalProjection(base), Mail: failing, Clock: func() time.Time { return goalNow }})
				err := r.Reconcile(context.Background(), "", "")
				if err == nil || !strings.Contains(err.Error(), "broken") {
					t.Fatalf("Reconcile error = %v, want broken-agent publish error", err)
				}
				return nil
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, messageBus, base := seededGoalReconciler(t)
			if err := tt.run(t, r, messageBus, base); err != nil {
				t.Fatal(err)
			}
			messages := goalLetters(t, messageBus, "worker")
			if len(messages) != tt.want {
				t.Fatalf("message count = %d, want %d: %#v", len(messages), tt.want, messages)
			}
			if tt.wantReason != "" && messages[0].Data["reason"] != tt.wantReason {
				t.Fatalf("reason = %v, want %q", messages[0].Data["reason"], tt.wantReason)
			}
			if tt.name == "terminal_iteration_once" || tt.name == "recovery_duplicate" {
				var key string
				if err := base.DB.QueryRow(`SELECT idempotency_key FROM mail WHERE id=?`, messages[0].ID).Scan(&key); err != nil {
					t.Fatal(err)
				}
				if key != "task-goal:worker:T-1:1:iter-7" {
					t.Fatalf("idempotency key = %q", key)
				}
			}
		})
	}
}

func seedTerminalIteration(t *testing.T, base *basestore.Store, id, agentName string) {
	t.Helper()
	if _, err := base.DB.Exec(`INSERT INTO iterations(id,agent,trigger,status,started_at,ended_at)
		VALUES (?,?,'manual','done','2026-09-03T11:00:00Z','2026-09-03T11:01:00Z')`, id, agentName); err != nil {
		t.Fatal(err)
	}
}

func TestReconcilerSignalDoesNotBlockAndRunStops(t *testing.T) {
	r, _, _ := seededGoalReconciler(t)
	signaled := make(chan struct{})
	go func() {
		for range 1000 {
			r.Signal()
		}
		close(signaled)
	}()
	select {
	case <-signaled:
	case <-time.After(time.Second):
		t.Fatal("Signal blocked")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		r.Run(ctx)
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not stop")
	}
}

func TestGoalLetterSuppressedWhileOpen(t *testing.T) {
	r, messageBus, _ := seededGoalReconciler(t)
	if err := r.Reconcile(context.Background(), "worker", ""); err != nil {
		t.Fatal(err)
	}
	// Rendered into a prompt, still unanswered: the letter stays open.
	if _, err := messageBus.RenderBatch("worker", 10); err != nil {
		t.Fatal(err)
	}
	if err := r.Reconcile(context.Background(), "worker", "next"); err != nil {
		t.Fatal(err)
	}
	onlyGoalMessage(t, messageBus, "worker")
}

func TestReconcilerDeliversNewGoalAfterDeadLetteredCooldown(t *testing.T) {
	now := goalNow
	r, messageBus, base := seededGoalReconciler(t)
	r.clock = func() time.Time { return now }
	if err := r.Reconcile(context.Background(), "worker", ""); err != nil {
		t.Fatal(err)
	}
	for range 6 { // maxAttempts plus the render that dead-letters it.
		if _, err := messageBus.RenderBatch("worker", 10); err != nil {
			t.Fatal(err)
		}
	}
	s := r.store
	updateTask(t, s, "T-1", "status", "done")
	seedTask(t, s, "T-2", "agent:worker", "P0", "open", "2026-09-02T00:00:00Z")
	if err := r.Reconcile(context.Background(), "worker", "next"); err != nil {
		t.Fatal(err)
	}
	onlyGoalMessage(t, messageBus, "worker") // DLQ does not bypass cooldown.
	now = now.Add(time.Minute)
	if err := r.Reconcile(context.Background(), "worker", "next"); err != nil {
		t.Fatal(err)
	}
	messages, _, err := messageBus.List(mail.BoxInbox, "agent:worker", 10, "")
	if err != nil || len(messages) != 1 || messages[0].Data["task_key"] != "T-2" {
		t.Fatalf("inbox after cooldown = %#v, %v; want new goal T-2", messages, err)
	}
	var retained int
	if err := base.DB.QueryRow(`SELECT COUNT(*) FROM mail WHERE dead_reason='attempts'`).Scan(&retained); err != nil || retained != 1 {
		t.Fatalf("retained dead letters = %d, %v; want 1", retained, err)
	}
	now = now.Add(time.Minute)
	if err := r.Reconcile(context.Background(), "worker", "later"); err != nil {
		t.Fatal(err)
	}
	if messages := goalLetters(t, messageBus, "worker"); len(messages) != 2 {
		t.Fatalf("letters with an open new goal = %#v; want 2", messages)
	}
}

func TestReconcilerDeliversAgainAfterProcessedCooldown(t *testing.T) {
	now := goalNow
	r, messageBus, _ := seededGoalReconciler(t)
	r.clock = func() time.Time { return now }
	if err := r.Reconcile(context.Background(), "worker", ""); err != nil {
		t.Fatal(err)
	}
	first := onlyGoalMessage(t, messageBus, "worker")
	if _, _, err := messageBus.Reply(mail.ReplyRequest{As: "agent:worker", ID: first.ID, Text: "handled"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Reconcile(context.Background(), "worker", "next"); err != nil {
		t.Fatal(err)
	}
	if messages := goalLetters(t, messageBus, "worker"); len(messages) != 1 {
		t.Fatalf("letters before cooldown = %#v", messages)
	}
	now = now.Add(time.Minute)
	if err := r.Reconcile(context.Background(), "worker", "next"); err != nil {
		t.Fatal(err)
	}
	if messages := goalLetters(t, messageBus, "worker"); len(messages) != 2 {
		t.Fatalf("letters after cooldown = %#v", messages)
	}
}

// TestReconcilerDeliversAgainAfterIterationEndClosedTheGoal: the iteration end
// closes the Goal letter it covered; a task that still needs the agent gets a
// fresh Goal letter from the next reconciliation after the cooldown.
func TestReconcilerDeliversAgainAfterIterationEndClosedTheGoal(t *testing.T) {
	now := goalNow
	r, messageBus, base := seededGoalReconciler(t)
	core := goalCore(t, base, messageBus)
	r.clock = func() time.Time { return now }
	if err := r.Reconcile(context.Background(), "worker", ""); err != nil {
		t.Fatal(err)
	}
	onlyGoalMessage(t, messageBus, "worker")
	if n, err := core.CloseMail(context.Background(), iterationEndClose(t, base, "iter-8", now)); err != nil || n != 1 {
		t.Fatalf("closed = %d, %v", n, err)
	}
	now = now.Add(time.Minute)
	r.IterationCompleted("worker", "iter-8")
	messages := goalLetters(t, messageBus, "worker")
	if len(messages) != 2 || messages[0].Data["reason"] != "iteration_completed" || messages[0].AnsweredAt != "" {
		t.Fatalf("letters after the iteration end = %#v", messages)
	}
}

func seededGoalReconciler(t *testing.T) (*Reconciler, *mail.Mail, *basestore.Store) {
	t.Helper()
	base := openGoalStore(t)
	s := NewGoalStore(base.DB, base.Reader())
	seedAgent(t, s, "worker", goalNow.Add(-time.Hour))
	seedTask(t, s, "T-1", "agent:worker", "P0", "open", "2026-09-01T00:00:00Z")
	messageBus := mail.New(base, func() time.Time { return goalNow }, goalDirectory{base})
	r := NewReconciler(ReconcilerConfig{
		GoalStore: s, Agents: goalProjection(base), Mail: goalCore(t, base, messageBus), Clock: func() time.Time { return goalNow },
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	return r, messageBus, base
}

// goalDirectory knows the agents of the store; nothing else is addressed.
type goalDirectory struct{ base *basestore.Store }

func (d goalDirectory) AgentExists(name string) (bool, error) {
	var n int
	err := d.base.DB.QueryRow(`SELECT COUNT(*) FROM agents WHERE name=?`, name).Scan(&n)
	return n > 0, err
}
func (goalDirectory) InboxCap(string) (int, error)                   { return 0, nil }
func (goalDirectory) CustomerLogin() string                          { return "customer" }
func (goalDirectory) PluginInstalled(string) (bool, error)           { return false, nil }
func (d goalDirectory) PluginReceivesMail(name string) (bool, error) { return d.PluginInstalled(name) }
func (goalDirectory) GroupMembers(string) ([]string, bool, error)    { return nil, false, nil }

// goalLetters is every letter sent to agent, newest first.
func goalLetters(t *testing.T, m *mail.Mail, agent string) []mail.Letter {
	t.Helper()
	letters, _, err := m.List(mail.BoxAll, "agent:"+agent, 100, "")
	if err != nil {
		t.Fatal(err)
	}
	return letters
}

func onlyGoalMessage(t *testing.T, m *mail.Mail, agent string) mail.Letter {
	t.Helper()
	letters := goalLetters(t, m, agent)
	if len(letters) != 1 {
		t.Fatalf("letters = %#v, want one", letters)
	}
	return letters[0]
}

type failOncePublisher struct {
	tasks.Mailroom
	to     string
	failed bool
}

func (p *failOncePublisher) SendMail(ctx context.Context, req modproto.MailSendRequest) (modproto.MailSendResponse, error) {
	if req.To == p.to && !p.failed {
		p.failed = true
		return modproto.MailSendResponse{}, errors.New("injected send failure")
	}
	return p.Mailroom.SendMail(ctx, req)
}

// storeProjection is the AgentProjection the reconciler tests read: the real
// agent store's module views and history projections on the same database.
type storeProjection struct{ agents *agent.Store }

func goalProjection(base *basestore.Store) AgentProjection {
	return storeProjection{agents: agent.NewStore(base)}
}

func (p storeProjection) Agent(_ context.Context, name string) (modproto.AgentView, error) {
	a, err := p.agents.Get(name)
	if err != nil {
		return modproto.AgentView{}, err
	}
	return a.ModuleView(), nil
}

func (p storeProjection) Agents(context.Context) ([]modproto.AgentView, error) {
	agents, err := p.agents.List()
	if err != nil {
		return nil, err
	}
	views := make([]modproto.AgentView, len(agents))
	for i := range agents {
		views[i] = agents[i].ModuleView()
	}
	return views, nil
}

func (p storeProjection) RecentAgentIterations(_ context.Context, name string) ([]modproto.IterationView, error) {
	return p.agents.RecentModuleIterations(name)
}

func (p storeProjection) TerminalAgentIterations(_ context.Context, name string) ([]modproto.IterationView, error) {
	return p.agents.TerminalModuleIterations(name)
}

// unreachableProjection is an AgentProjection the core cannot answer.
type unreachableProjection struct{}

func (unreachableProjection) Agent(context.Context, string) (modproto.AgentView, error) {
	return modproto.AgentView{}, modkit.ErrCoreNotReady
}
func (unreachableProjection) Agents(context.Context) ([]modproto.AgentView, error) {
	return nil, modkit.ErrCoreNotReady
}
func (unreachableProjection) RecentAgentIterations(context.Context, string) ([]modproto.IterationView, error) {
	return nil, modkit.ErrCoreNotReady
}
func (unreachableProjection) TerminalAgentIterations(context.Context, string) ([]modproto.IterationView, error) {
	return nil, modkit.ErrCoreNotReady
}

// goalCore is the core's mail service m on base, reached through the real
// module API as the tasks module.
func goalCore(t *testing.T, base *basestore.Store, m *mail.Mail) tasks.Mailroom {
	t.Helper()
	api, token := goalAPI(t, base, m)
	return moduleapitest.Serve(t, api, token)
}

func goalAPI(t *testing.T, base *basestore.Store, m *mail.Mail) (http.Handler, string) {
	t.Helper()
	tokens, token := embeddedTasksToken(t)
	api := moduleapi.New(moduleapi.Config{Tokens: tokens, Mail: m, Removing: basestore.NewAgentReferences(base).Removing})
	t.Cleanup(api.StopOperations)
	return api, token
}

// oldGoalLetter is the letter the reconciler handed to the core mail service
// in process before it sent through the module API: the reference the
// letters sent now are compared with.
func oldGoalLetter(goal Goal, iterationID string) mail.Letter {
	return mail.Letter{
		IdempotencyKey: fmt.Sprintf("task-goal:%s:%s:%d:%s", goal.Agent, goal.TaskKey, goal.Revision, iterationID),
		From:           SenderGoal,
		To:             "agent:" + goal.Agent,
		Kind:           "task.goal",
		Subject:        "Goal " + goal.TaskKey,
		Body:           fmt.Sprintf("Work your Goal %s (%s): read the Goal block of this prompt.", goal.TaskKey, goal.Reason),
		Data:           map[string]any{"task_key": goal.TaskKey, "reason": goal.Reason},
		NeedsReply:     true,
	}
}

// goalMailRow is every column of the one mail row of base but id and seq.
func goalMailRow(t *testing.T, base *basestore.Store) []any {
	t.Helper()
	rows, err := base.DB.Query(`SELECT sender, recipient, subject, body, kind, data, needs_reply, in_reply_to,
		deadline, idempotency_key, produced_in_iteration, created_at, read_at, answered_at, answer_id,
		close_note, attempts, dead_at, dead_reason, instant, instant_state, instant_iteration, instant_at
		FROM mail`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	var out []any
	for rows.Next() {
		if out != nil {
			t.Fatal("more than one mail row")
		}
		out = make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range out {
			ptrs[i] = &out[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
	}
	if err := rows.Err(); err != nil || out == nil {
		t.Fatalf("mail row = %v, %v", out, err)
	}
	return out
}

// Every column of a Goal letter sent through the module API equals the one
// the in-process send of the same Goal wrote.
func TestGoalRowEqualsTheInProcessSend(t *testing.T) {
	t.Parallel()
	for _, iteration := range []string{"", "iter-7"} {
		r, _, base := seededGoalReconciler(t)
		if iteration != "" {
			seedTerminalIteration(t, base, iteration, "worker")
		}
		if err := r.Reconcile(context.Background(), "", ""); err != nil {
			t.Fatal(err)
		}
		ref := openGoalStore(t)
		refMail := mail.New(ref, func() time.Time { return goalNow }, goalDirectory{base})
		goal := Goal{Agent: "worker", TaskKey: "T-1", Revision: 1, Reason: "selected"}
		if _, err := refMail.Send(oldGoalLetter(goal, iteration)); err != nil {
			t.Fatal(err)
		}
		if got, want := goalMailRow(t, base), goalMailRow(t, ref); !reflect.DeepEqual(got, want) {
			t.Fatalf("iteration %q: row through the module API:\n%v\nrow of the in-process send:\n%v", iteration, got, want)
		}
	}
}

// The two mail facts of the Goal cooldown come from the core: an open Goal
// letter suppresses the next one, a dead one does not, and without a recorded
// delivery the cooldown runs from the newest Goal letter, dead or not.
func TestGoalDeliveryAllowedReadsLettersThroughTheCore(t *testing.T) {
	t.Parallel()
	base := openGoalStore(t)
	s := NewGoalStore(base.DB, base.Reader())
	seedAgent(t, s, "worker", goalNow.Add(-time.Hour))
	execGoalSQL(t, s, `UPDATE agents SET goal_delivery_cooldown_s=60, last_goal_delivery_at='' WHERE name='worker'`)
	sentAt := goalNow
	m := mail.New(base, func() time.Time { return sentAt }, goalDirectory{base})
	core := goalCore(t, base, m)
	ctx := context.Background()
	allowed := func(now time.Time) bool {
		t.Helper()
		ok, err := s.GoalDeliveryAllowed(ctx, core, testGoalView(t, s, "worker"), now)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !allowed(goalNow) {
		t.Fatal("no Goal letter and no delivery: want allowed")
	}
	// A letter of another kind counts for nothing.
	if _, err := m.Send(mail.Letter{From: "system:tasks", To: "agent:worker", Kind: "task.assigned", Body: "x"}); err != nil {
		t.Fatal(err)
	}
	if !allowed(goalNow) {
		t.Fatal("an open task.assigned letter suppressed the Goal")
	}
	letters, err := m.Send(mail.Letter{From: SenderGoal, To: "agent:worker", Kind: KindGoal, Body: "goal", NeedsReply: true})
	if err != nil {
		t.Fatal(err)
	}
	if allowed(goalNow.Add(time.Hour)) {
		t.Fatal("an open Goal letter did not suppress the next one")
	}
	if _, err := base.DB.Exec(`UPDATE mail SET dead_at=?, dead_reason='attempts' WHERE id=?`,
		basestore.FormatTime(goalNow), letters[0].ID); err != nil {
		t.Fatal(err)
	}
	// Dead: no longer open, but the cooldown runs from its created_at.
	if allowed(goalNow.Add(59 * time.Second)) {
		t.Fatal("the cooldown did not fall back to the newest Goal letter")
	}
	if !allowed(goalNow.Add(time.Minute)) {
		t.Fatal("a dead Goal letter suppressed the Goal after the cooldown")
	}
	// The newest letter decides: a later dead one moves the cooldown.
	sentAt = goalNow.Add(10 * time.Minute)
	later, err := m.Send(mail.Letter{From: SenderGoal, To: "agent:worker", Kind: KindGoal, Body: "goal 2", NeedsReply: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := base.DB.Exec(`UPDATE mail SET dead_at=?, dead_reason='attempts' WHERE id=?`,
		basestore.FormatTime(sentAt), later[0].ID); err != nil {
		t.Fatal(err)
	}
	if allowed(sentAt.Add(59*time.Second)) || !allowed(sentAt.Add(time.Minute)) {
		t.Fatal("the cooldown does not run from the newest Goal letter")
	}
	// A recorded delivery wins over the letters.
	if err := s.MarkGoalDelivered(context.Background(), testGoalView(t, s, "worker"), sentAt.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if allowed(sentAt.Add(time.Hour+59*time.Second)) || !allowed(sentAt.Add(time.Hour+time.Minute)) {
		t.Fatal("the cooldown does not run from last_goal_delivery_at")
	}
}

// notReadyRoom is a Mailroom without a connection yet.
type notReadyRoom struct{}

func (notReadyRoom) SendMail(context.Context, modproto.MailSendRequest) (modproto.MailSendResponse, error) {
	return modproto.MailSendResponse{}, modkit.ErrCoreNotReady
}
func (notReadyRoom) CloseMail(context.Context, modproto.MailCloseRequest) (int, error) {
	return 0, modkit.ErrCoreNotReady
}
func (notReadyRoom) Letters(context.Context, modproto.MailLettersQuery) ([]modproto.Letter, error) {
	return nil, modkit.ErrCoreNotReady
}
func (notReadyRoom) SetMailAddresses(context.Context, []string) error { return modkit.ErrCoreNotReady }
func (notReadyRoom) AddMailAddress(context.Context, string) error     { return modkit.ErrCoreNotReady }
func (notReadyRoom) MailPosition(context.Context) (int64, error)      { return 0, modkit.ErrCoreNotReady }

// A pass is logged at debug level only when every failure in it is an
// unreachable core; a real failure of another agent in the same pass is a
// warning.
func TestOnlyUnreachable(t *testing.T) {
	t.Parallel()
	unreachable := fmt.Errorf("send task goal for a: %w", modkit.ErrCoreNotReady)
	real := errors.New("reconcile task goal for b: disk I/O error")
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"one unreachable", unreachable, true},
		{"joined unreachable", errors.Join(unreachable, fmt.Errorf("read: %w", modkit.ErrCoreNotReady)), true},
		{"real", real, false},
		{"joined mixed", errors.Join(unreachable, real), false},
		{"nested mixed", errors.Join(errors.Join(unreachable), real), false},
	}
	for _, tc := range cases {
		if got := onlyUnreachable(tc.err); got != tc.want {
			t.Errorf("%s: onlyUnreachable(%v) = %v, want %v", tc.name, tc.err, got, tc.want)
		}
	}
	var logs strings.Builder
	r := &Reconciler{log: slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	r.logFailure(errors.Join(unreachable, real))
	if !strings.Contains(logs.String(), "level=WARN") || strings.Contains(logs.String(), "level=DEBUG") {
		t.Fatalf("a mixed pass logged:\n%s\nwant a warning", logs.String())
	}
}

// A pass that cannot reach the core arms another pass a second later.
func TestReconcilerRetriesSoonWhenTheCoreIsUnreachable(t *testing.T) {
	t.Parallel()
	base := openGoalStore(t)
	s := NewGoalStore(base.DB, base.Reader())
	seedAgent(t, s, "worker", goalNow.Add(-time.Hour))
	seedTask(t, s, "T-1", "agent:worker", "P0", "open", "2026-09-01T00:00:00Z")
	timers := &fakeTimers{}
	r := NewReconciler(ReconcilerConfig{
		GoalStore: s, Agents: unreachableProjection{}, Mail: notReadyRoom{}, Clock: func() time.Time { return goalNow },
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), AfterFunc: timers.after,
	})
	err := r.Reconcile(context.Background(), "", "")
	if !modkit.IsUnreachable(err) {
		t.Fatalf("Reconcile = %v, want an unreachable core", err)
	}
	if len(timers.armed) != 1 || timers.armed[0] != time.Second {
		t.Fatalf("armed timers = %v, want one pass in a second", timers.armed)
	}
}

// Reconcile waits on the adoption barrier at its entry: a pass, a signal
// pass and the inline iteration completion all send nothing while adoption
// is held, and a canceled pass sends nothing either.
func TestReconcileWaitsOnTheAdoptionBarrier(t *testing.T) {
	t.Parallel()
	base := openGoalStore(t)
	s := NewGoalStore(base.DB, base.Reader())
	seedAgent(t, s, "worker", goalNow.Add(-time.Hour))
	seedTask(t, s, "T-1", "agent:worker", "P0", "open", "2026-09-01T00:00:00Z")
	messageBus := mail.New(base, func() time.Time { return goalNow }, goalDirectory{base})
	barrier := make(chan struct{})
	r := NewReconciler(ReconcilerConfig{
		GoalStore: s, Agents: goalProjection(base), Mail: goalCore(t, base, messageBus),
		Clock: func() time.Time { return goalNow }, Adopted: barrier,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Reconcile(ctx, "", "") }()
	select {
	case err := <-done:
		t.Fatalf("Reconcile returned %v while adoption was held; want it waiting", err)
	case <-time.After(300 * time.Millisecond):
	}
	if letters := goalLetters(t, messageBus, "worker"); len(letters) != 0 {
		t.Fatalf("a Goal letter was sent before adoption: %+v", letters)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled Reconcile = %v; want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a canceled Reconcile did not return")
	}

	completed := make(chan struct{})
	go func() {
		r.IterationCompleted("worker", "iter-adopt")
		close(completed)
	}()
	select {
	case <-completed:
		t.Fatal("the inline iteration completion returned before adoption")
	case <-time.After(300 * time.Millisecond):
	}
	if letters := goalLetters(t, messageBus, "worker"); len(letters) != 0 {
		t.Fatalf("the inline completion sent before adoption: %+v", letters)
	}
	close(barrier)
	select {
	case <-completed:
	case <-time.After(10 * time.Second):
		t.Fatal("the inline completion did not run after adoption")
	}
	onlyGoalMessage(t, messageBus, "worker")
}

// configProjection is an AgentProjection whose Agent answers a configured
// error per name and a configured view otherwise.
type configProjection struct {
	views map[string]modproto.AgentView
	errs  map[string]error
}

func (p configProjection) Agent(_ context.Context, name string) (modproto.AgentView, error) {
	if err := p.errs[name]; err != nil {
		return modproto.AgentView{}, err
	}
	return p.views[name], nil
}

func (p configProjection) Agents(context.Context) ([]modproto.AgentView, error) { return nil, nil }

func (p configProjection) RecentAgentIterations(context.Context, string) ([]modproto.IterationView, error) {
	return nil, nil
}

func (p configProjection) TerminalAgentIterations(context.Context, string) ([]modproto.IterationView, error) {
	return nil, nil
}

// A deleted agent's agent.config_changed preload answers 404 not_found: the
// agent row and its PhaseCore Goal row are already gone, so the preparation
// is a logged no-op whose completion succeeds and resets nothing. Every
// other error still holds the caller.
func TestPrepareGoalConfigChangeDeletedAgentIsNoOp(t *testing.T) {
	t.Parallel()
	base := openGoalStore(t)
	s := NewGoalStore(base.DB, base.Reader())
	for _, agent := range []string{"gone", "worker"} {
		if _, err := s.db.Exec(`INSERT INTO task_agent_goals(agent, current_task_key, last_delivery_at)
			VALUES (?, 'T-1', '2026-09-03T12:00:00.000000000Z')`, agent); err != nil {
			t.Fatal(err)
		}
	}
	notFound := &modkit.CoreError{Status: 404, Code: "not_found", Msg: "agent gone does not exist"}
	worker := modproto.AgentView{Name: "worker", Enabled: true, Image: "basic:latest", GoalEnabled: true}
	var logs strings.Builder
	r := NewReconciler(ReconcilerConfig{
		GoalStore: s, Mail: notReadyRoom{}, Clock: func() time.Time { return goalNow },
		Agents: configProjection{
			views: map[string]modproto.AgentView{"worker": worker},
			errs: map[string]error{
				"gone":   notFound,
				"broken": &modkit.CoreError{Status: 500, Code: "internal", Msg: "boom"},
				"weird":  errors.New("core answered 404 not_found: agent weird does not exist"),
			},
		},
		Log: slog.New(slog.NewTextHandler(&logs, nil)),
	})

	for _, enabled := range []bool{false, true} {
		complete, err := r.PrepareGoalConfigChange(context.Background(), "gone", enabled, 1)
		if err != nil {
			t.Fatalf("deleted agent (enabled=%v): PrepareGoalConfigChange = %v; want a no-op completion", enabled, err)
		}
		if complete == nil || complete() != nil {
			t.Fatalf("deleted agent (enabled=%v): completion must succeed as a no-op", enabled)
		}
	}
	var key string
	if err := s.db.QueryRow(`SELECT current_task_key FROM task_agent_goals WHERE agent = 'gone'`).Scan(&key); err != nil || key != "T-1" {
		t.Fatalf("deleted agent's Goal row = %q, %v; want untouched T-1", key, err)
	}
	if !strings.Contains(logs.String(), "gone") {
		t.Fatalf("logs = %q; want the deleted agent named", logs.String())
	}

	for _, agent := range []string{"broken", "weird"} {
		if _, err := r.PrepareGoalConfigChange(context.Background(), agent, false, 1); err == nil {
			t.Fatalf("%s: a non-not-found error was treated as a deleted agent", agent)
		}
	}

	complete, err := r.PrepareGoalConfigChange(context.Background(), "worker", false, 1)
	if err != nil || complete == nil || complete() != nil {
		t.Fatalf("live agent disable = err %v; want a clearing completion", err)
	}
	if err := s.db.QueryRow(`SELECT current_task_key FROM task_agent_goals WHERE agent = 'worker'`).Scan(&key); err != nil || key != "" {
		t.Fatalf("live agent after disable = %q, %v; want cleared", key, err)
	}
}

// iterationEndClose is the close of the Goal letters the end of iteration id,
// finished at end, makes through the module API (tasks.RecordIterationEnd).
func iterationEndClose(t *testing.T, st *basestore.Store, id string, end time.Time) modproto.MailCloseRequest {
	t.Helper()
	finished, ok := iterationEnd(recordFinished(t, st, id, end))
	if !ok {
		t.Fatal("invalid iteration end")
	}
	finished.HarnessError = true // only the Goal letter
	req, err := tasks.IterationClose(finished)
	if err != nil {
		t.Fatal(err)
	}
	return req
}

func TestGoalSendLifetime(t *testing.T) {
	t.Parallel()
	for _, reason := range []string{"selected", "iteration_completed", "retry"} {
		t.Run(reason, func(t *testing.T) { checkGoalSendLifetime(t, reason, "before") })
	}
	for _, phase := range []string{"after", "lost"} {
		t.Run(phase, func(t *testing.T) { checkGoalSendLifetime(t, "retry", phase) })
	}
}

func checkGoalSendLifetime(t *testing.T, reason, phase string) {
	t.Helper()
	r, m, base := seededGoalReconciler(t)
	execGoalSQL(t, r.store, "UPDATE agents SET goal_config_revision=23 WHERE name='worker'")
	iteration := ""
	switch reason {
	case "iteration_completed":
		iteration = "completed"
	case "retry":
		seedIteration(t, base, "failed", agent.IterationTimeout, goalNow.Add(-time.Hour))
	}
	work, err := r.Prepare(t.Context(), "worker", iteration)
	if err != nil {
		t.Fatal(err)
	}
	var audits int
	r.auditRedelivery = func(context.Context, string, modproto.RedeliveryAuditRequest) error { audits++; return nil }
	core := r.mail
	api, token := goalAPI(t, base, m)
	entered, release := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	r.mail = moduleapitest.Serve(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != modproto.APIPrefix+"mail/send" {
			api.ServeHTTP(w, req)
			return
		}
		rec := httptest.NewRecorder()
		if phase != "before" {
			api.ServeHTTP(rec, req)
		}
		close(entered)
		select {
		case <-release:
		case <-ctx.Done():
			return
		}
		if phase == "before" {
			api.ServeHTTP(w, req)
			return
		}
		if phase == "lost" {
			panic(http.ErrAbortHandler)
		}
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
	}), token)
	done := make(chan error, 1)
	go func() { done <- r.Complete(ctx, work) }()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("send skipped: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// Probe the sole writer during the request and model replacement with
	// exactly the same configuration, creation time, and surviving mail.
	state, found, err := readGoalState(ctx, base.DB, work.view)
	if err != nil || !found || state.CurrentTaskKey != "T-1" || state.LastDeliveryAt != "" {
		t.Fatalf("selection: %+v %v", state, err)
	}
	if _, err := base.DB.ExecContext(ctx, "UPDATE agent_identities SET incarnation=lower(hex(randomblob(16))) WHERE name='worker'"); err != nil {
		t.Fatal(err)
	}
	close(release)
	err = <-done
	state, _, readErr := readGoalState(ctx, base.DB, work.view)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if phase != "after" && (state.LastDeliveryAt != "" || audits != 0) {
		t.Errorf("unconfirmed delivery: %+v, audits=%d", state, audits)
	}
	var ce *modkit.CoreError
	if phase == "before" {
		if !errors.As(err, &ce) || ce.Status != 409 || ce.Code != modproto.CodeGoalConflict || len(goalLetters(t, m, "worker")) != 0 {
			t.Fatalf("stale send: %v", err)
		}
		r.mail = core
		if err := r.Reconcile(ctx, "worker", iteration); err != nil {
			t.Fatalf("fresh pass: %v", err)
		}
		if got := onlyGoalMessage(t, m, "worker").Data["reason"]; got != reason {
			t.Errorf("fresh delivery reason = %v, want %s", got, reason)
		}
		return
	}
	if phase == "lost" {
		if !modkit.IsUnreachable(err) {
			t.Fatalf("lost response: %v", err)
		}
		r.stopRedeliveryTimer()
	} else if err != nil {
		t.Fatalf("already committed: %v", err)
	}
	original := onlyGoalMessage(t, m, "worker")
	req := goalLetter(Goal{Agent: "worker", TaskKey: "T-1", Revision: 1, Reason: "retry"}, "failed")
	req.IfGoal = &modproto.GoalMailCondition{Incarnation: work.view.Incarnation, GoalConfigRevision: 23}
	if _, err := core.SendMail(ctx, req); !errors.As(err, &ce) || ce.Code != modproto.CodeGoalConflict {
		t.Fatalf("stale duplicate: %v", err)
	}
	current, err := r.agents.Agent(ctx, "worker")
	if err != nil {
		t.Fatal(err)
	}
	req.IfGoal.Incarnation = current.Incarnation
	out, err := core.SendMail(ctx, req)
	if err != nil || len(out.Letters) != 1 || out.Letters[0].ID != original.ID {
		t.Fatalf("current duplicate: %+v %v", out, err)
	}
}

type unconfirmedGoalRoom struct {
	tasks.Mailroom
	called bool
	err    error
}

func (m *unconfirmedGoalRoom) SendMail(context.Context, modproto.MailSendRequest) (modproto.MailSendResponse, error) {
	m.called = true
	return modproto.MailSendResponse{}, m.err
}

func TestGoalSendConfirmation(t *testing.T) {
	t.Parallel()
	req := goalLetter(Goal{Agent: "worker"}, "")
	view := modproto.AgentView{Name: "worker", Incarnation: "0123456789abcdef0123456789abcdef"}
	room := &unconfirmedGoalRoom{}
	r := Reconciler{mail: room}
	for _, bad := range []modproto.AgentView{{Name: "worker"}, {Name: "other", Incarnation: view.Incarnation}} {
		if err := r.send(t.Context(), bad, req); err == nil || room.called {
			t.Fatalf("invalid recipient reached sender: %v", err)
		}
	}
	if err := r.send(t.Context(), view, req); err == nil {
		t.Error("empty delivery accepted")
	}
	room.err = &modkit.CoreError{Status: 409, Code: modproto.CodeInboxFull, Details: map[string]any{"letter": modproto.Letter{ID: "m-1", From: req.From, To: req.To, Kind: req.Kind}}}
	if err := r.send(t.Context(), view, req); err == nil {
		t.Error("live letter confirmed an inbox_full error")
	}
}
