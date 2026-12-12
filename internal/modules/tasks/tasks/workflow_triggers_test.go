package tasks

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/mail"
	"github.com/alekzonder/tariboy/internal/modproto"
	basestore "github.com/alekzonder/tariboy/internal/store"
)

func triggerFixture(t *testing.T) (*Service, Actor) {
	t.Helper()
	svc := newTestService(t)
	operator := CustomerActor("customer")
	if _, err := svc.CreateQueue(context.Background(), operator, CreateQueueInput{Prefix: "DEV", Name: "Development"}); err != nil {
		t.Fatal(err)
	}
	seedAgent(t, svc, "dev-a", "")
	return svc, operator
}

func mustCreateTrigger(t *testing.T, svc *Service, operator Actor, pattern string) QueueWorkflowTrigger {
	t.Helper()
	trigger, err := svc.CreateQueueWorkflowTrigger(context.Background(), operator, "DEV", CreateQueueWorkflowTriggerInput{Pattern: pattern, Action: "create_task"})
	if err != nil {
		t.Fatal(err)
	}
	return trigger
}

func countTasksMentioning(t *testing.T, svc *Service, text string) int {
	t.Helper()
	return len(tasksMentioning(t, svc, "DEV", text))
}

// queueDirectory knows the plugin metrics; a queue is an address the
// service registered.
type queueDirectory struct{}

func (queueDirectory) AgentExists(string) (bool, error)               { return false, nil }
func (queueDirectory) InboxCap(string) (int, error)                   { return 0, nil }
func (queueDirectory) CustomerLogin() string                          { return "customer" }
func (queueDirectory) PluginInstalled(name string) (bool, error)      { return name == "metrics", nil }
func (d queueDirectory) PluginReceivesMail(name string) (bool, error) { return d.PluginInstalled(name) }
func (queueDirectory) GroupMembers(string) ([]string, bool, error)    { return nil, false, nil }

// TestQueueTriggerFiresForQueueRecipient: a letter to queue:DEV from a sender
// the trigger's glob matches, with the trigger's correlation key, creates one
// task titled by its subject; a letter to another queue, from another sender
// or with another key creates none.
func TestQueueTriggerFiresForQueueRecipient(t *testing.T) {
	t.Parallel()
	svc, operator := triggerFixture(t)
	if _, err := svc.CreateQueue(context.Background(), operator, CreateQueueInput{Prefix: "OPS", Name: "Ops"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateQueueWorkflowTrigger(context.Background(), operator, "DEV",
		CreateQueueWorkflowTriggerInput{Pattern: "plugin:*", CorrelationKey: "issue-7", Action: "create_task"}); err != nil {
		t.Fatal(err)
	}
	m := mail.New(&basestore.Store{DB: svc.db}, svc.clock, queueDirectory{})
	send := func(to, subject, key string) mail.Letter {
		t.Helper()
		out, err := m.Send(mail.Letter{From: "plugin:metrics", To: to, Subject: subject, Body: "details",
			Kind: "issue.created", Data: map[string]any{"correlation_key": key}})
		if err != nil {
			t.Fatal(err)
		}
		if out[0].AnsweredAt == "" {
			t.Fatalf("a letter to a queue is stored open: %+v", out[0])
		}
		return out[0]
	}
	fires := send("queue:DEV", "Fix production", "issue-7")
	send("queue:OPS", "Other queue", "issue-7")
	send("queue:DEV", "Other key", "issue-8")
	if n := deliverPending(t, svc); n != 3 {
		t.Fatalf("delivered %d letters; want 3", n)
	}
	// A letter delivered again creates nothing new.
	if err := svc.DeliverQueueLetter(context.Background(), moduleLetter(fires)); err != nil {
		t.Fatal(err)
	}
	tasks := queueTasks(t, svc, "DEV")
	if len(tasks) != 1 || tasks[0].Title != "Fix production" || !strings.Contains(tasks[0].Description, fires.ID) ||
		!strings.Contains(tasks[0].Description, "plugin:metrics") {
		t.Fatalf("DEV tasks = %#v; want one task from %s", tasks, fires.ID)
	}
	if n := len(queueTasks(t, svc, "OPS")); n != 0 {
		t.Fatalf("OPS tasks = %d; OPS has no trigger", n)
	}
}

// TestQueueLettersApplyInCommitSequenceNotTimestampOrID: the letters of a
// queue reach the module in seq order, so their tasks are created in commit
// order, whatever their ids and times.
func TestQueueLettersApplyInCommitSequenceNotTimestampOrID(t *testing.T) {
	t.Parallel()
	svc, operator := triggerFixture(t)
	mustCreateTrigger(t, svc, operator, "plugin:*")
	at := "2099-01-01T00:00:00Z"
	// Ids that sort against commit order and one shared time: mail chooses
	// both itself, so the rows are written directly.
	for _, id := range []string{"z-first", "a-second"} {
		sendQueueLetter(t, svc, queueLetter{ID: id, Sender: "plugin:metrics", CreatedAt: at, Kind: "alert"})
	}
	if n := deliverPending(t, svc); n != 2 {
		t.Fatalf("delivered %d letters; want 2", n)
	}
	var first, second int64
	if tasks := tasksMentioning(t, svc, "DEV", "z-first"); len(tasks) == 1 {
		first = tasks[0].ID
	}
	if tasks := tasksMentioning(t, svc, "DEV", "a-second"); len(tasks) == 1 {
		second = tasks[0].ID
	}
	if first == 0 || second == 0 || first > second {
		t.Fatalf("task ids first/second = %d/%d; want commit order", first, second)
	}
}

// TestTriggerActivationSequenceExcludesEarlierCommittedLetter: a trigger
// starts at the position of the core when it is created. A letter committed
// before the command was called never fires it, even when it reaches the
// module after the trigger exists; a letter committed after it does.
func TestTriggerActivationSequenceExcludesEarlierCommittedLetter(t *testing.T) {
	t.Parallel()
	svc, operator := triggerFixture(t)
	oldSequence := sendQueueLetter(t, svc, queueLetter{ID: "trigger-before", CreatedAt: "2099-01-01T00:00:00Z", Body: "trigger-before"})
	trigger := mustCreateTrigger(t, svc, operator, "plugin:*")
	newSequence := sendQueueLetter(t, svc, queueLetter{ID: "trigger-after", CreatedAt: "2099-01-01T00:00:00Z", Body: "trigger-after"})
	if trigger.CreatedAfterSequence != oldSequence || newSequence <= trigger.CreatedAfterSequence {
		t.Fatalf("trigger watermark=%d old/new=%d/%d", trigger.CreatedAfterSequence, oldSequence, newSequence)
	}
	if n := deliverPending(t, svc); n != 2 {
		t.Fatalf("delivered %d letters; want 2", n)
	}
	if oldTasks, newTasks := countTasksMentioning(t, svc, "trigger-before"), countTasksMentioning(t, svc, "trigger-after"); oldTasks != 0 || newTasks != 1 {
		t.Fatalf("triggered tasks old/new=%d/%d; want 0/1", oldTasks, newTasks)
	}
}

// TestTriggerPositionIsReadBeforeItsTransaction: the position of the core is
// read before the trigger's transaction opens, so no call to the core is made
// while it holds the write connection; a core that cannot answer refuses the
// command and writes no trigger.
func TestTriggerPositionIsReadBeforeItsTransaction(t *testing.T) {
	t.Parallel()
	svc, operator := triggerFixture(t)
	room := &positionRoom{Mailroom: svc.mail}
	svc.SetMailroom(room)
	room.position = func() (int64, error) {
		// The single write connection is free: a write succeeds at once.
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if _, err := svc.db.ExecContext(ctx, `UPDATE task_queues SET name = name WHERE prefix = 'DEV'`); err != nil {
			return 0, err
		}
		return 41, nil
	}
	trigger := mustCreateTrigger(t, svc, operator, "plugin:*")
	if trigger.CreatedAfterSequence != 41 || !trigger.ActivationSequenceSet {
		t.Fatalf("trigger = %#v; want created after 41", trigger)
	}
	room.position = func() (int64, error) { return 0, coreDown{} }
	if _, err := svc.CreateQueueWorkflowTrigger(context.Background(), operator, "DEV",
		CreateQueueWorkflowTriggerInput{Pattern: "plugin:metrics", Action: "create_task"}); !MailUnreachable(err) {
		t.Fatalf("create with the core down = %v; want unreachable", err)
	}
	listed, err := svc.ListQueueWorkflowTriggers(context.Background(), operator, "DEV")
	if err != nil || len(listed) != 1 {
		t.Fatalf("triggers = %#v, %v; want only the first", listed, err)
	}
}

// positionRoom answers MailPosition with position.
type positionRoom struct {
	Mailroom
	position func() (int64, error)
}

func (r *positionRoom) MailPosition(context.Context) (int64, error) { return r.position() }

func TestNewTriggerAtSequenceZeroUsesCommitOrderNotExternalTimestamp(t *testing.T) {
	t.Parallel()
	svc, operator := triggerFixture(t)
	clearMessages(t, svc)
	trigger := mustCreateTrigger(t, svc, operator, "plugin:*")
	if trigger.CreatedAfterSequence != 0 || !trigger.ActivationSequenceSet {
		t.Fatalf("new zero-sequence trigger = %#v", trigger)
	}
	sendQueueLetter(t, svc, queueLetter{ID: "first-after-activation", CreatedAt: "2000-01-01T00:00:00Z", Body: "first-after-activation"})
	deliverPending(t, svc)
	if tasks := countTasksMentioning(t, svc, "first-after-activation"); tasks != 1 {
		t.Fatalf("first post-activation letter with an old time created %d tasks; want 1", tasks)
	}
}

func TestLegacyTargetWithoutActivationMarkerUsesTimestampBoundary(t *testing.T) {
	t.Parallel()
	created := "2026-08-07T12:00:00.000000000Z"
	if workflowTargetEligible(10, 0, false, "2026-08-07T11:59:59.000000000Z", created) {
		t.Fatal("legacy target accepted an event older than its creation time")
	}
	if !workflowTargetEligible(10, 0, false, "2026-08-07T12:00:01.000000000Z", created) {
		t.Fatal("legacy target rejected an event newer than its creation time")
	}
}

// An observation's event_at comes from outside: any RFC 3339 offset is read
// as its instant, and a value that is not a time is refused.
func TestWorkflowObservationEventAtAcceptsAnyOffset(t *testing.T) {
	t.Parallel()
	svc, operator := triggerFixture(t)
	created := time.Date(2026, 8, 7, 12, 0, 0, 0, time.UTC)
	svc.clock = func() time.Time { return created }
	mustCreateTrigger(t, svc, operator, "plugin:*")
	observe := func(id, eventAt string) error {
		return svc.ApplyWorkflowObservation(context.Background(), ApplyWorkflowObservationInput{
			EventID: id, EventAt: eventAt, Sender: "plugin:issue-provider", Queue: "DEV", Kind: "issue.created", Body: id})
	}
	// 13:59:59+02:00 is one second before the trigger was created.
	if err := observe("before-creation", "2026-08-07T13:59:59+02:00"); err != nil {
		t.Fatal(err)
	}
	// 14:00:00.5+02:00 is half a second after it.
	if err := observe("after-creation", "2026-08-07T14:00:00.5+02:00"); err != nil {
		t.Fatal(err)
	}
	if n := countTasksMentioning(t, svc, "before-creation"); n != 0 {
		t.Fatalf("an event before the trigger created %d tasks", n)
	}
	if n := countTasksMentioning(t, svc, "after-creation"); n != 1 {
		t.Fatalf("an event after the trigger created %d tasks; want 1", n)
	}
	err := observe("garbage", "yesterday")
	if ErrorCode(err) != "invalid_observation" || err.Error() != "event_at must be an RFC 3339 time" {
		t.Fatalf("event_at that is not a time: %v", err)
	}
}

func TestQueueWorkflowTriggerCreatesFlexibleTaskIdempotently(t *testing.T) {
	t.Parallel()
	svc, operator := triggerFixture(t)
	if _, err := svc.CreateQueueWorkflowTrigger(context.Background(), operator, "DEV", CreateQueueWorkflowTriggerInput{Pattern: "plugin:*", Action: "run_script"}); ErrorCode(err) != "invalid_trigger_action" {
		t.Fatalf("invalid action error = %v", err)
	}
	for _, pattern := range []string{"issue-provider:*", "group:dev", "plugin:", "plugin:a*", "queue:DEV"} {
		if _, err := svc.CreateQueueWorkflowTrigger(context.Background(), operator, "DEV", CreateQueueWorkflowTriggerInput{Pattern: pattern, Action: "create_task"}); ErrorCode(err) != "invalid_sender_pattern" {
			t.Fatalf("pattern %q error = %v; want invalid_sender_pattern", pattern, err)
		}
	}
	if _, err := svc.CreateQueueWorkflowTrigger(context.Background(), operator, "DEV", CreateQueueWorkflowTriggerInput{Pattern: "plugin:*", CorrelationKey: "issue-7", Action: "create_task"}); err != nil {
		t.Fatal(err)
	}
	at := svc.now()
	fromUser := modproto.Letter{ID: "user-event", Seq: 1000, From: "user:someone", To: "queue:DEV", Kind: "issue.created",
		Data: map[string]any{"correlation_key": "issue-7"}, Subject: "From a user", CreatedAt: at}
	if err := svc.DeliverQueueLetter(context.Background(), fromUser); err != nil {
		t.Fatal(err)
	}
	// The same letter delivered twice, as after a crash between the module's
	// answer and the core's cursor move.
	in := modproto.Letter{ID: "issue-provider-event-7", Seq: 1001, From: "plugin:issue-provider", To: "queue:DEV",
		Kind: "issue.created", Data: map[string]any{"correlation_key": "issue-7"}, Subject: "Fix production", CreatedAt: at}
	for range 2 {
		if err := svc.DeliverQueueLetter(context.Background(), in); err != nil {
			t.Fatal(err)
		}
	}
	var flexible, users int
	for _, task := range queueTasks(t, svc, "DEV") {
		if task.Title == "Fix production" && task.Status == StatusOpen && task.WorkflowDigest == "" {
			flexible++
		}
		if task.Title == "From a user" {
			users++
		}
	}
	if flexible != 1 {
		t.Fatalf("trigger tasks = %d", flexible)
	}
	if users != 0 {
		t.Fatalf("tasks from a sender the glob does not match = %d; want 0", users)
	}
}

func TestQueueWorkflowTriggerIsOperatorOnlyAndPersistent(t *testing.T) {
	t.Parallel()
	svc, operator := triggerFixture(t)
	in := CreateQueueWorkflowTriggerInput{Pattern: "plugin:*", CorrelationKey: "issue", Action: "create_task"}
	if _, err := svc.CreateQueueWorkflowTrigger(context.Background(), AgentActor("dev-a"), "DEV", in); ErrorCode(err) != "forbidden" {
		t.Fatalf("agent trigger error = %v; want forbidden", err)
	}
	created, err := svc.CreateQueueWorkflowTrigger(context.Background(), operator, "DEV", in)
	if err != nil {
		t.Fatal(err)
	}
	listed, err := svc.ListQueueWorkflowTriggers(context.Background(), operator, "DEV")
	if err != nil || len(listed) != 1 || listed[0].ID != created.ID {
		t.Fatalf("listed = %#v, %v", listed, err)
	}
	restarted := NewService(svc.db, "customer", svc.clock)
	withDBAgentSource(restarted)
	recovered, err := restarted.ListQueueWorkflowTriggers(context.Background(), operator, "DEV")
	if err != nil || len(recovered) != 1 || recovered[0].ID != created.ID {
		t.Fatalf("restart recovery = %#v, %v", recovered, err)
	}
	if err := svc.DeleteQueueWorkflowTrigger(context.Background(), AgentActor("dev-a"), "DEV", created.ID); ErrorCode(err) != "forbidden" {
		t.Fatalf("agent delete = %v", err)
	}
	if err := svc.DeleteQueueWorkflowTrigger(context.Background(), operator, "DEV", created.ID); err != nil {
		t.Fatal(err)
	}
}

// TestDeliverQueueLetterAnswers pins what a delivery answers. The worker it
// replaces skipped a letter to a recipient that is not a queue and applied a
// letter to a queue without a matching trigger as nothing; it stopped its
// pass, to try the letter again, on any failure to apply one. So a letter
// that does nothing answers nil, and a failure to apply answers the error:
// the host keeps the letter and delivers it again.
func TestDeliverQueueLetterAnswers(t *testing.T) {
	t.Parallel()
	svc, operator := triggerFixture(t)
	ctx := context.Background()
	if _, err := svc.CreateQueue(ctx, operator, CreateQueueInput{Prefix: "OPS", Name: "Ops"}); err != nil {
		t.Fatal(err)
	}
	mustCreateTrigger(t, svc, operator, "plugin:*")
	at := svc.now()
	for _, l := range []modproto.Letter{
		// No trigger on OPS.
		{ID: "to-ops", Seq: 10, From: "plugin:metrics", To: "queue:OPS", Kind: "alert", CreatedAt: at},
		// A sender the glob does not match.
		{ID: "from-user", Seq: 11, From: "user:customer", To: "queue:DEV", Kind: "alert", CreatedAt: at},
		// Not a queue: never an address of the module, skipped.
		{ID: "not-a-queue", Seq: 12, From: "plugin:metrics", To: "ticket:a", Kind: "alert", CreatedAt: at},
	} {
		if err := svc.DeliverQueueLetter(ctx, l); err != nil {
			t.Fatalf("%s: %v; want nil", l.ID, err)
		}
	}
	// A letter whose data is missing still creates its task.
	if err := svc.DeliverQueueLetter(ctx, modproto.Letter{ID: "no-data", Seq: 13, From: "plugin:metrics", To: "queue:DEV",
		Kind: "alert", Body: "no-data", CreatedAt: at}); err != nil {
		t.Fatal(err)
	}
	if n := countTasksMentioning(t, svc, "no-data"); n != 1 {
		t.Fatalf("tasks of a letter without data = %d; want 1", n)
	}
	if n := len(queueTasks(t, svc, "DEV")) + len(queueTasks(t, svc, "OPS")); n != 1 {
		t.Fatalf("tasks = %d; want only the one of no-data", n)
	}
	// A trigger that cannot be applied fails the delivery.
	if _, err := svc.db.Exec(`UPDATE task_queue_workflow_triggers SET action = 'run_script'`); err != nil {
		t.Fatal(err)
	}
	err := svc.DeliverQueueLetter(ctx, modproto.Letter{ID: "broken", Seq: 14, From: "plugin:metrics", To: "queue:DEV", Kind: "alert", CreatedAt: at})
	if ErrorCode(err) != "invalid_trigger_action" {
		t.Fatalf("delivery with a broken trigger = %v; want invalid_trigger_action", err)
	}
	// So does a database that cannot be read.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	err = svc.DeliverQueueLetter(cancelled, modproto.Letter{ID: "late", Seq: 15, From: "plugin:metrics", To: "queue:DEV", Kind: "alert", CreatedAt: at})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("delivery with the database unavailable = %v; want the error", err)
	}
}
