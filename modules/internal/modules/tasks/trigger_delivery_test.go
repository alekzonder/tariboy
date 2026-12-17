package tasksmodule

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/workflowimage"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// Sequential because the private fixture owns its environment. Recover and
// register normally but drive delivery and maintenance by hand, without workers.
type triggerFixture struct {
	*privateFixture
	cfg         RuntimeConfig
	coreClient  *modkit.Client
	svc         *tasks.Service
	client      *modulehost.Client
	stopRuntime func()
	actor       tasks.Actor
	trigger     tasks.QueueWorkflowTrigger
	letter      mail.Letter
}

func newTriggerFixture(t *testing.T) *triggerFixture {
	t.Helper()
	h := newPrivateFixture(t)
	h.privateExec("INSERT INTO installation VALUES(1,'id')")
	env := h.recoveryCore(nil, nil)
	f := &triggerFixture{
		privateFixture: h, cfg: startupConfig(t), coreClient: modkit.NewClient(env.Socket, env.Token),
		actor: tasks.CustomerActor("alice"),
	}
	f.startRuntime()
	f.trigger = f.createTrigger()
	f.letter = f.send()
	return f
}

func (f *triggerFixture) startRuntime() {
	t := f.t
	t.Helper()
	r, p, stop := f.startMailRuntime(f.cfg, f.coreClient)
	f.stopRuntime = stop
	f.svc = r.service
	path := filepath.Join(testutil.ShortDir(t), "delivery.sock")
	servePoolSocket(t, path, p.Module.Handler())
	f.client = modulehost.NewClientWithTimeout(path, 10*time.Second)
}

// Recover and register as at startup. The test drives the publisher and
// delivery itself so it can interrupt a pass at a specific acknowledgement.
func (h *privateFixture) startMailRuntime(cfg RuntimeConfig, core *modkit.Client) (*Runtime, *Process, func()) {
	t := h.t
	t.Helper()
	p := NewProcess(cfg, "id")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	r, err := p.recoverRuntime(ctx, h.db, core)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	stop := sync.OnceFunc(func() {
		cancel()
		if _, err := p.stop(t.Context(), []byte("{}")); err != nil {
			t.Error(err)
		}
		p.admitted.Wait()
		r.stopRecovery()
	})
	t.Cleanup(stop)
	if !p.register(ctx, r) {
		t.Fatal("could not register private Tasks")
	}
	return r, p, stop
}

func (f *triggerFixture) createTrigger() tasks.QueueWorkflowTrigger {
	f.t.Helper()
	trigger, err := f.svc.CreateQueueWorkflowTrigger(f.t.Context(), f.actor, "TASK",
		tasks.CreateQueueWorkflowTriggerInput{Pattern: "system:*", Action: "create_task"})
	if err != nil {
		f.t.Fatal(err)
	}
	return trigger
}

func (f *triggerFixture) send() mail.Letter {
	f.t.Helper()
	m := mail.New(f.core, time.Now, goalDirectory{f.core})
	sent, err := m.Send(mail.Letter{From: "system:test", To: "queue:TASK", Kind: "issue.created", Subject: "New issue", Body: "Details"})
	if err != nil {
		f.t.Fatal(err)
	}
	return sent[0]
}

func (f *triggerFixture) key() string {
	return fmt.Sprintf("workflow-trigger:%d:%s", f.trigger.ID, f.letter.ID)
}

func (f *triggerFixture) deliver() {
	f.t.Helper()
	// Withhold the ACK by leaving the core cursor untouched.
	if err := f.client.Deliver(f.t.Context(), f.letter); err != nil {
		f.t.Fatal(err)
	}
}

func TestTriggerDeliveryRetention(t *testing.T) {
	f := newTriggerFixture(t)
	var got [3]int
	for i := range got {
		if i == 2 {
			f.privateExec(`UPDATE task_idempotency SET created_at='2001-01-01T00:00:00Z'
				WHERE actor=? AND action='create_task' AND idempotency_key=?`, f.trigger.CreatedBy, f.key())
			deleted, err := f.svc.CleanupExpired(t.Context(), time.Date(2002, 1, 1, 0, 0, 0, 0, time.UTC))
			if err != nil || deleted["task_idempotency"] != 1 || deleted["tasks"] != 0 {
				t.Fatalf("cleanup: %v, %v", deleted, err)
			}
		}
		f.deliver()
		if err := f.db.reader.QueryRow("SELECT count(*) FROM tasks").Scan(&got[i]); err != nil {
			t.Fatal(err)
		}
	}
	if got != [3]int{1, 1, 1} {
		t.Fatalf("task counts = %v, want [1 1 1]", got)
	}
}

func (f *triggerFixture) checkMark() {
	f.t.Helper()
	checkSchemaRows(f.t, f.db.reader, "SELECT trigger_id||':'||last_applied_seq FROM trigger_delivery",
		fmt.Sprintf("%d:%d", f.trigger.ID, f.letter.Seq))
}

// Include allocation counters, even after the task and event rows are pruned.
const triggerEffects = `SELECT json_array(
	(SELECT count(*) FROM tasks),
	(SELECT count(*) FROM task_idempotency),
	(SELECT count(*) FROM task_events),
	(SELECT count(*) FROM task_notification_outbox),
	(SELECT seq FROM sqlite_sequence WHERE name='tasks'),
	(SELECT seq FROM sqlite_sequence WHERE name='task_events'))`

func (f *triggerFixture) unchanged() func() {
	t := f.t
	before := schemaRows(t, f.db.reader, triggerEffects)
	var wakes atomic.Int32
	f.svc.SetGoalSignal(func() { wakes.Add(1) })
	f.svc.SetOutboxSignal(func() { wakes.Add(1) })
	return func() {
		t.Helper()
		checkSchemaRows(t, f.db.reader, triggerEffects, before...)
		if n := wakes.Load(); n != 0 {
			t.Errorf("unexpected wakes: %d", n)
		}
	}
}

func TestTriggerDeliveryPruned(t *testing.T) {
	f := newTriggerFixture(t)
	f.seed("INSERT INTO agents(name,image_ref) VALUES ('triage','bare')")
	f.privateExec("UPDATE task_queues SET responsible_agent='triage' WHERE prefix='TASK'")
	f.deliver()
	f.checkMark()
	checkSchemaRows(t, f.db.reader, "SELECT count(*) FROM task_notification_outbox", "1")
	var key string
	if err := f.db.reader.QueryRow("SELECT task_key FROM tasks").Scan(&key); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CompleteTask(t.Context(), f.actor, key, tasks.CompleteInput{Revision: 1}); err != nil {
		t.Fatal(err)
	}
	deleted, err := f.svc.CleanupExpired(t.Context(), time.Now().Add(time.Hour))
	if err != nil || deleted["tasks"] != 1 || deleted["task_idempotency"] != 1 {
		t.Fatalf("cleanup: %v, %v", deleted, err)
	}
	f.checkMark()
	f.stopRuntime()
	f.reopen()
	f.startRuntime()
	f.checkMark()
	check := f.unchanged()
	f.deliver()
	check()
	if err := f.svc.DeleteQueueWorkflowTrigger(t.Context(), f.actor, "TASK", f.trigger.ID); err != nil {
		t.Fatal(err)
	}
	checkSchemaRows(t, f.db.reader, "SELECT trigger_id FROM trigger_delivery")
	old := f.trigger
	f.trigger = f.createTrigger()
	if f.trigger.ID <= old.ID || f.trigger.CreatedAfterSequence != f.letter.Seq {
		t.Fatalf("replacement trigger: %+v", f.trigger)
	}
	f.deliver()
	check()
	f.letter = f.send()
	f.deliver()
	f.checkMark()
	checkSchemaRows(t, f.db.reader, "SELECT count(*) FROM tasks", "1")
}

func TestTriggerDeliveryCommandKey(t *testing.T) {
	f := newTriggerFixture(t)
	task, err := f.svc.CreateTask(t.Context(), f.actor, tasks.CreateTaskInput{Queue: "TASK", Title: "Ordinary command", IdempotencyKey: f.key()})
	if err != nil {
		t.Fatal(err)
	}
	checkSchemaRows(t, f.db.reader, "SELECT trigger_id FROM trigger_delivery")
	check := f.unchanged()
	var response string
	if err := f.db.reader.QueryRow("SELECT response FROM task_idempotency").Scan(&response); err != nil {
		t.Fatal(err)
	}
	f.privateExec("UPDATE task_idempotency SET response='{'")
	if err := f.client.Deliver(t.Context(), f.letter); err == nil {
		t.Fatal("accepted malformed command result")
	}
	checkSchemaRows(t, f.db.reader, "SELECT trigger_id FROM trigger_delivery")
	f.privateExec("UPDATE task_idempotency SET response=?", response)
	f.deliver()
	f.checkMark()
	check()
	checkSchemaRows(t, f.db.reader, "SELECT task_key FROM tasks", task.Key)
}

func TestTriggerDeliveryRollback(t *testing.T) {
	f := newTriggerFixture(t)
	f.deliver()
	f.checkMark()
	previous := f.letter.Seq
	f.letter = f.send()
	f.privateExec(`INSERT INTO task_idempotency VALUES
		('user:other','create_task',?,'{','now'),('user:alice','another_action',?,'{','now');
		CREATE TRIGGER fail_delivery BEFORE INSERT ON task_idempotency
		BEGIN SELECT RAISE(FAIL,'after task creation'); END`, f.key(), f.key())
	check := f.unchanged()
	if err := f.client.Deliver(t.Context(), f.letter); err == nil {
		t.Fatal("ignored failed key insert")
	}
	check()
	checkSchemaRows(t, f.db.reader, "SELECT last_applied_seq FROM trigger_delivery", fmt.Sprint(previous))
	f.privateExec("DROP TRIGGER fail_delivery")
	f.deliver()
	f.checkMark()
	checkSchemaRows(t, f.db.reader, "SELECT author||':'||title FROM tasks", "user:alice:New issue", "user:alice:New issue")
	checkSchemaRows(t, f.db.reader, `SELECT idempotency_key FROM task_idempotency
		WHERE actor='user:alice' AND action='create_task' ORDER BY rowid DESC LIMIT 1`, f.key())
}

func TestTriggerDeliverySequence(t *testing.T) {
	f := newTriggerFixture(t)
	if !f.trigger.ActivationSequenceSet || f.trigger.CreatedAfterSequence != 0 {
		t.Fatalf("activation: %+v", f.trigger)
	}
	for _, seq := range []int64{0, -1} {
		bad := f.letter
		bad.Seq = seq
		if err := f.client.Deliver(t.Context(), bad); err == nil {
			t.Errorf("accepted seq %d", seq)
		}
	}
	checkSchemaRows(t, f.db.reader, "SELECT task_key FROM tasks")
	first := f.letter
	f.seed("UPDATE sqlite_sequence SET seq=9007199254740992 WHERE name='mail'")
	f.letter = f.send()
	if f.letter.Seq != 9007199254740993 {
		t.Fatalf("sequence: %d", f.letter.Seq)
	}
	f.deliver()
	f.checkMark()
	check := f.unchanged()
	f.deliver()
	if err := f.client.Deliver(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	check()
	f.checkMark()
	// Direct observations only use their sequence for activation.
	if err := f.svc.ApplyWorkflowObservation(t.Context(), tasks.ApplyWorkflowObservationInput{
		EventID: first.ID, Sequence: first.Seq, Sender: first.From, Queue: "TASK", Kind: first.Kind,
	}); err != nil {
		t.Fatal(err)
	}
	checkSchemaRows(t, f.db.reader, "SELECT count(*) FROM tasks", "2")
	f.checkMark()
}

func (f *triggerFixture) bindWorkflow() {
	t := f.t
	t.Helper()
	images, _ := supervisorImage(t)
	if err := (&workflowimage.Registry{Store: images, DB: f.db.writer}).Reconcile(); err != nil {
		t.Fatal(err)
	}
	f.privateExec(`INSERT INTO task_queue_workflows SELECT 'TASK',digest,1,'now','' FROM task_workflow_images`)
}

type triggerAgents struct {
	*modkit.Client
	before func(context.Context)
}

func (a triggerAgents) Agents(ctx context.Context) ([]modproto.AgentView, error) {
	a.before(ctx)
	return a.Client.Agents(ctx)
}

func TestTriggerDeliveryEnvironmentRetry(t *testing.T) {
	f := newTriggerFixture(t)
	f.bindWorkflow()
	f.privateExec(`INSERT INTO task_workflow_images SELECT 'new',name,'2.0.0',manifest,built_at FROM task_workflow_images;
		UPDATE task_queue_workflows SET workflow_tag='latest'`)
	f.svc.SetWorkflowResolver(func(string) (string, error) { return "new", nil })
	calls := 0
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.svc.SetGlobalEnv(func(context.Context) ([]string, error) {
		calls++
		if f.db.writer.Stats().InUse != 0 || f.db.reader.Stats().InUse != 0 || f.core.DB.Stats().InUse != 0 {
			t.Error("SQL held during environment lookup")
		}
		checkSchemaRows(t, f.db.reader, "SELECT trigger_id FROM trigger_delivery")
		if calls == 1 {
			cancel()
		}
		return nil, nil
	})
	letter := modproto.Letter{ID: f.letter.ID, Seq: f.letter.Seq, From: f.letter.From, To: f.letter.To, Subject: f.letter.Subject}
	if err := f.svc.DeliverQueueLetter(ctx, letter); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled delivery: %v", err)
	}
	checkSchemaRows(t, f.db.reader, "SELECT trigger_id FROM trigger_delivery")
	checkSchemaRows(t, f.db.reader, "SELECT task_key FROM tasks")
	if err := f.svc.DeliverQueueLetter(t.Context(), letter); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("environment lookups = %d", calls)
	}
	f.checkMark()
	checkSchemaRows(t, f.db.reader, "SELECT count(*) FROM tasks", "1")
	// A committed delivery must not need another remote availability read.
	f.svc.SetAgentSource(nil)
	f.deliver()
}

func TestTriggerDeliveryRemoved(t *testing.T) {
	f := newTriggerFixture(t)
	f.bindWorkflow()
	f.svc.SetAgentSource(triggerAgents{f.coreClient, func(ctx context.Context) {
		if err := f.svc.DeleteQueueWorkflowTrigger(ctx, f.actor, "TASK", f.trigger.ID); err != nil {
			t.Error(err)
		}
	}})
	check := f.unchanged()
	f.deliver()
	check()
	checkSchemaRows(t, f.db.reader, "SELECT trigger_id FROM trigger_delivery")
	checkSchemaRows(t, f.db.reader, "SELECT id FROM task_queue_workflow_triggers")
}

func TestTriggerDeliveryConcurrent(t *testing.T) {
	f := newTriggerFixture(t)
	f.bindWorkflow()
	reached, release := make(chan struct{}, 2), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	f.svc.SetAgentSource(triggerAgents{f.coreClient, func(ctx context.Context) {
		reached <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
	}})
	var wakes atomic.Int32
	f.svc.SetGoalSignal(func() { wakes.Add(1) })
	done := make(chan error, 2)
	for range 2 {
		go func() { done <- f.client.Deliver(t.Context(), f.letter) }()
	}
	for range 2 {
		awaitRecovery(t, reached)
	}
	unblock()
	for range 2 {
		if err := awaitRecovery(t, done); err != nil {
			t.Error(err)
		}
	}
	f.checkMark()
	checkSchemaRows(t, f.db.reader, "SELECT count(*) FROM tasks", "1")
	checkSchemaRows(t, f.db.reader, "SELECT count(*) FROM task_idempotency", "1")
	if n := wakes.Load(); n != 1 {
		t.Errorf("goal wakes = %d", n)
	}
}
