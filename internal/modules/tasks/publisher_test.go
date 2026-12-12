package tasksmodule

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/mail"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/moduleapi/moduleapitest"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
)

// notifyDirectory is the mail directory of the tests: every agent exists
// except the gone ones, the customer is login, and an agent's inbox holds at
// most inboxCap open letters (zero: no cap).
type notifyDirectory struct {
	login    string
	gone     map[string]bool
	inboxCap int
}

func (d notifyDirectory) AgentExists(name string) (bool, error)     { return !d.gone[name], nil }
func (d notifyDirectory) InboxCap(string) (int, error)              { return d.inboxCap, nil }
func (d notifyDirectory) CustomerLogin() string                     { return d.login }
func (notifyDirectory) PluginInstalled(string) (bool, error)        { return false, nil }
func (notifyDirectory) PluginReceivesMail(string) (bool, error)     { return false, nil }
func (notifyDirectory) GroupMembers(string) ([]string, bool, error) { return nil, false, nil }

// recordingRoom passes every call to the real core through the module API
// and records the send requests; with fail set it fails a send without
// passing it on, as a core that answers an error.
type recordingRoom struct {
	tasks.Mailroom
	mu    sync.Mutex
	sends []modproto.MailSendRequest
	fail  bool
	// beforeSend, when set, runs once before the next send is passed on.
	beforeSend func()
}

func (r *recordingRoom) SendMail(ctx context.Context, req modproto.MailSendRequest) (modproto.MailSendResponse, error) {
	r.mu.Lock()
	r.sends = append(r.sends, req)
	fail, before := r.fail, r.beforeSend
	r.beforeSend = nil
	r.mu.Unlock()
	if before != nil {
		before()
	}
	if fail {
		return modproto.MailSendResponse{}, errors.New("mail unavailable")
	}
	return r.Mailroom.SendMail(ctx, req)
}

func (r *recordingRoom) calls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.sends)
}

// notifyFixture is a tasks service and a publisher on one store, sending
// through the real module API to the real mail service, as the tasks module.
type notifyFixture struct {
	st   *store.Store
	now  time.Time
	svc  *tasks.Service
	mail *mail.Mail
	room *recordingRoom
	logs *bytes.Buffer
	pub  *Publisher
}

func newNotifyFixture(t *testing.T, dir notifyDirectory) *notifyFixture {
	t.Helper()
	f := &notifyFixture{st: storetest.Open(t), now: time.Date(2026, 7, 31, 13, 0, 0, 0, time.UTC), logs: &bytes.Buffer{}}
	clock := func() time.Time { return f.now }
	f.svc = tasks.NewService(f.st.DB, "customer", clock)
	f.svc.SetAgentSource(storetest.AgentSource(f.st.Reader()))
	f.mail = mail.New(f.st, clock, dir)
	f.room = &recordingRoom{Mailroom: moduleapitest.NewCore(t, f.st, f.mail, moduleapitest.TasksIdentity())}
	f.pub = NewPublisher(f.st.DB, f.room, clock, slog.New(slog.NewTextHandler(f.logs, nil)))
	return f
}

func (f *notifyFixture) flush(t *testing.T) {
	t.Helper()
	if err := f.pub.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// storedLetter is the part of a mail row a notification decides.
type storedLetter struct {
	ID, From, To, Kind, Subject, Body string
	Data                              map[string]any
	NeedsReply                        bool
	Key                               string
	DeadReason                        string
}

// storedLetters reads every row of the mail table in the order written.
func storedLetters(t *testing.T, st *store.Store) []storedLetter {
	t.Helper()
	rows, err := st.DB.Query(`SELECT id, sender, recipient, kind, subject, body, data, needs_reply,
		COALESCE(idempotency_key, ''), dead_reason FROM mail ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []storedLetter
	for rows.Next() {
		var l storedLetter
		var data string
		if err := rows.Scan(&l.ID, &l.From, &l.To, &l.Kind, &l.Subject, &l.Body, &data, &l.NeedsReply, &l.Key, &l.DeadReason); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(data), &l.Data); err != nil {
			t.Fatal(err)
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestNotificationOutboxSendsFromCausingPrincipal(t *testing.T) {
	t.Parallel()
	f := newNotifyFixture(t, notifyDirectory{login: "customer"})
	ctx := context.Background()
	customer := tasks.CustomerActor("customer")
	if _, err := f.svc.CreateQueue(ctx, customer, tasks.CreateQueueInput{
		Prefix: "NOTE", Name: "Notify", ResponsibleAgent: "triager",
	}); err != nil {
		t.Fatal(err)
	}
	_, _ = f.svc.CreateTask(ctx, customer, tasks.CreateTaskInput{
		Queue: "NOTE", Title: "unassigned",
	})
	assigned, _ := f.svc.CreateTask(ctx, customer, tasks.CreateTaskInput{
		Queue: "NOTE", Title: "assigned", Assignee: "worker",
	})
	_, err := f.svc.AddComment(ctx, tasks.AgentActor("worker"), assigned.Key, tasks.AddCommentInput{
		Body: "Question for @user:customer",
	})
	if err != nil {
		t.Fatal(err)
	}
	f.flush(t)
	if _, err := f.svc.AddComment(ctx, customer, assigned.Key, tasks.AddCommentInput{
		Body: "Answer",
	}); err != nil {
		t.Fatal(err)
	}
	f.flush(t)

	type route struct{ from, to string }
	got := map[string]route{}
	letters := storedLetters(t, f.st)
	for _, message := range letters {
		got[message.Kind] = route{message.From, message.To}
		if message.Key == "" || message.Data["task_key"] == nil {
			t.Fatalf("%s has no idempotency key or task key: %+v", message.Kind, message)
		}
		if message.NeedsReply != (message.Kind == "task.question") {
			t.Fatalf("%s needs_reply = %v", message.Kind, message.NeedsReply)
		}
	}
	want := map[string]route{
		"task.triage":   {"user:customer", "agent:triager"},
		"task.assigned": {"user:customer", "agent:worker"},
		"task.question": {"agent:worker", "user:customer"},
		"task.answered": {"user:customer", "agent:worker"},
	}
	for kind, r := range want {
		if got[kind] != r {
			t.Fatalf("%s = %+v; want %+v (all=%v)", kind, got[kind], r, got)
		}
	}
	for _, message := range letters {
		if message.Data["task_title"] == nil {
			t.Fatalf("%s has no task title: %+v", message.Kind, message.Data)
		}
		var subject, body string
		switch message.Kind {
		case "task.question":
			subject = "Question on " + assigned.Key + ": assigned"
			body = "agent:worker asked for an answer on " + assigned.Key + "\n\nQuestion for @user:customer"
		case "task.answered":
			subject, body = "Answer on "+assigned.Key+": assigned", "user:customer answered on "+assigned.Key+"\n\nAnswer"
		default:
			continue
		}
		if message.Subject != subject || message.Body != body {
			t.Fatalf("%s subject = %q body = %q; want %q %q", message.Kind, message.Subject, message.Body, subject, body)
		}
	}
	count := f.room.calls()
	f.flush(t)
	if f.room.calls() != count {
		t.Fatalf("second flush published %d more messages", f.room.calls()-count)
	}
}

// oldNotificationLetter is the letter the publisher handed to the core mail
// service in process before it sent through the module API: the reference
// the letters sent now are compared with.
func oldNotificationLetter(id, channel, typ, text string, data map[string]any) mail.Letter {
	from, _ := data["from"].(string)
	if from == "" {
		from = SenderTasks
	}
	key, _ := data["task_key"].(string)
	if title, _ := data["task_title"].(string); title != "" {
		key += ": " + title
	}
	return mail.Letter{
		IdempotencyKey: id, From: from, To: channel, Kind: typ,
		Subject: notificationSubject(typ, key), Body: text, Data: data,
		NeedsReply: typ == kindTaskQuestion,
	}
}

// fullRow is every column of a mail row but id and seq.
type fullRow []any

func mailRows(t *testing.T, st *store.Store) []fullRow {
	t.Helper()
	rows, err := st.DB.Query(`SELECT sender, recipient, subject, body, kind, data, needs_reply, in_reply_to,
		deadline, idempotency_key, produced_in_iteration, created_at, read_at, answered_at, answer_id,
		close_note, attempts, dead_at, dead_reason, instant, instant_state, instant_iteration, instant_at
		FROM mail ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	var out []fullRow
	for rows.Next() {
		row := make(fullRow, len(cols))
		ptrs := make([]any, len(cols))
		for i := range row {
			ptrs[i] = &row[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// Every column of a notification letter sent through the module API equals
// the one the in-process send of the same outbox row wrote.
func TestNotificationRowsEqualTheInProcessSend(t *testing.T) {
	t.Parallel()
	f := newNotifyFixture(t, notifyDirectory{login: "customer"})
	ctx := context.Background()
	customer := tasks.CustomerActor("customer")
	if _, err := f.svc.CreateQueue(ctx, customer, tasks.CreateQueueInput{
		Prefix: "NOTE", Name: "Notify", ResponsibleAgent: "triager",
	}); err != nil {
		t.Fatal(err)
	}
	assigned, err := f.svc.CreateTask(ctx, customer, tasks.CreateTaskInput{Queue: "NOTE", Title: "assigned", Assignee: "worker"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddComment(ctx, tasks.AgentActor("worker"), assigned.Key, tasks.AddCommentInput{Body: "Question for @user:customer"}); err != nil {
		t.Fatal(err)
	}
	type outbox struct{ id, channel, typ, text, data string }
	rows, err := f.st.DB.Query(`SELECT notification_id, channel, message_type, text, data
		FROM task_notification_outbox ORDER BY event_sequence, notification_id`)
	if err != nil {
		t.Fatal(err)
	}
	var pending []outbox
	for rows.Next() {
		var o outbox
		if err := rows.Scan(&o.id, &o.channel, &o.typ, &o.text, &o.data); err != nil {
			t.Fatal(err)
		}
		pending = append(pending, o)
	}
	rows.Close()
	f.flush(t)

	ref := storetest.Open(t)
	refMail := mail.New(ref, func() time.Time { return f.now }, notifyDirectory{login: "customer"})
	for _, o := range pending {
		data := map[string]any{}
		if err := json.Unmarshal([]byte(o.data), &data); err != nil {
			t.Fatal(err)
		}
		if _, err := refMail.Send(oldNotificationLetter(o.id, o.channel, o.typ, o.text, data)); err != nil {
			t.Fatal(err)
		}
	}
	got, want := mailRows(t, f.st), mailRows(t, ref)
	if len(got) == 0 || len(got) != len(pending) || !reflect.DeepEqual(got, want) {
		t.Fatalf("rows through the module API:\n%v\nrows of the in-process send:\n%v", got, want)
	}
}

func TestFailedPublishIsRetriedAfterBackoff(t *testing.T) {
	t.Parallel()
	f := newNotifyFixture(t, notifyDirectory{login: "customer"})
	ctx := context.Background()
	customer := tasks.CustomerActor("customer")
	_, _ = f.svc.CreateQueue(ctx, customer, tasks.CreateQueueInput{
		Prefix: "RETRY", Name: "Retry", ResponsibleAgent: "triager",
	})
	_, _ = f.svc.CreateTask(ctx, customer, tasks.CreateTaskInput{
		Queue: "RETRY", Title: "retry me",
	})

	f.room.fail = true
	f.flush(t)
	if f.room.calls() != 1 {
		t.Fatalf("attempts = %d; want 1", f.room.calls())
	}
	f.room.fail = false
	f.flush(t)
	if f.room.calls() != 1 {
		t.Fatalf("retried before backoff elapsed")
	}
	f.now = f.now.Add(3 * time.Second)
	f.flush(t)
	if f.room.calls() != 2 {
		t.Fatalf("attempts after backoff = %d; want 2", f.room.calls())
	}
	if letters := storedLetters(t, f.st); len(letters) != 1 || letters[0].Kind != "task.triage" {
		t.Fatalf("letters = %+v; want the triage letter", letters)
	}
}

// A retry due 11ns after a second is not due 10ns after it, although the
// RFC 3339 text of the two times has different widths.
func TestRetryIsNotPublishedBeforeItIsDueWithinOneSecond(t *testing.T) {
	t.Parallel()
	f := newNotifyFixture(t, notifyDirectory{login: "customer"})
	second := f.now
	ctx := context.Background()
	customer := tasks.CustomerActor("customer")
	_, _ = f.svc.CreateQueue(ctx, customer, tasks.CreateQueueInput{
		Prefix: "RETRY", Name: "Retry", ResponsibleAgent: "triager",
	})
	_, _ = f.svc.CreateTask(ctx, customer, tasks.CreateTaskInput{
		Queue: "RETRY", Title: "retry me",
	})
	if _, err := f.st.DB.Exec("UPDATE task_notification_outbox SET next_attempt_at = ?",
		store.FormatTime(second.Add(11*time.Nanosecond))); err != nil {
		t.Fatal(err)
	}
	f.now = second.Add(10 * time.Nanosecond)
	f.flush(t)
	if f.room.calls() != 0 {
		t.Fatalf("published %d messages before they were due", f.room.calls())
	}
	f.now = second.Add(11 * time.Nanosecond)
	f.flush(t)
	if f.room.calls() != 1 || len(storedLetters(t, f.st)) != 1 {
		t.Fatalf("published %d messages when due; want 1", f.room.calls())
	}
}

// A question answered on the task before the outbox sent it never arrives;
// a sender that can no longer send falls back to system:tasks.
func TestAnsweredQuestionIsNotSentAndUnknownSenderFallsBack(t *testing.T) {
	t.Parallel()
	// The mail service knows another customer: user:customer is an unknown
	// sender.
	f := newNotifyFixture(t, notifyDirectory{login: "operator"})
	ctx := context.Background()
	customer := tasks.CustomerActor("customer")
	if _, err := f.svc.CreateQueue(ctx, customer, tasks.CreateQueueInput{Prefix: "NOTE", Name: "Notify"}); err != nil {
		t.Fatal(err)
	}
	task, err := f.svc.CreateTask(ctx, customer, tasks.CreateTaskInput{Queue: "NOTE", Title: "t", Assignee: "worker"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddComment(ctx, tasks.AgentActor("worker"), task.Key, tasks.AddCommentInput{Body: "@user:customer ?"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddComment(ctx, customer, task.Key, tasks.AddCommentInput{Body: "yes"}); err != nil {
		t.Fatal(err)
	}
	f.flush(t)
	letters := storedLetters(t, f.st)
	for _, message := range letters {
		if message.Kind == "task.question" {
			t.Fatalf("an answered question was sent: %+v", message)
		}
		if message.From != SenderTasks {
			t.Fatalf("%s from %s; want the system:tasks fallback", message.Kind, message.From)
		}
	}
	if len(letters) != 2 {
		t.Fatalf("sent %d letters; want the assignment and the answer", len(letters))
	}
}

// A recipient deleted after the enqueue is a permanent error: the row is
// closed as failed after one attempt and logged once.
func TestOutboxStopsOnUnknownRecipient(t *testing.T) {
	t.Parallel()
	f := newNotifyFixture(t, notifyDirectory{login: "customer", gone: map[string]bool{"triager": true}})
	ctx := context.Background()
	customer := tasks.CustomerActor("customer")
	_, _ = f.svc.CreateQueue(ctx, customer, tasks.CreateQueueInput{
		Prefix: "GONE", Name: "Gone", ResponsibleAgent: "triager",
	})
	_, _ = f.svc.CreateTask(ctx, customer, tasks.CreateTaskInput{Queue: "GONE", Title: "orphan"})

	for range 2 {
		f.flush(t)
		f.now = f.now.Add(time.Hour)
	}
	if f.room.calls() != 1 {
		t.Fatalf("send attempts = %d; want 1", f.room.calls())
	}
	if letters := storedLetters(t, f.st); len(letters) != 0 {
		t.Fatalf("letters = %+v; want none", letters)
	}
	var published, message, lastError string
	if err := f.st.DB.QueryRow(`SELECT published_at, published_message, last_error FROM task_notification_outbox
		WHERE channel = 'agent:triager'`).Scan(&published, &message, &lastError); err != nil {
		t.Fatal(err)
	}
	if published == "" || message != "" || lastError != `unknown recipient "agent:triager"` {
		t.Fatalf("row = published %q, message %q, last_error %q; want it closed as failed", published, message, lastError)
	}
	if n := strings.Count(f.logs.String(), "task notification dropped"); n != 1 {
		t.Fatalf("drop logged %d times; want once:\n%s", n, f.logs.String())
	}
}

// The core keeps a notification under its outbox id: tn- is a legacy key
// prefix of the tasks module, so the key is not namespaced.
func TestPublisherKeepsTheStoredKey(t *testing.T) {
	t.Parallel()
	f := newNotifyFixture(t, notifyDirectory{login: "customer"})
	ctx := context.Background()
	customer := tasks.CustomerActor("customer")
	if _, err := f.svc.CreateQueue(ctx, customer, tasks.CreateQueueInput{Prefix: "KEY", Name: "Key"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateTask(ctx, customer, tasks.CreateTaskInput{Queue: "KEY", Title: "t", Assignee: "worker"}); err != nil {
		t.Fatal(err)
	}
	f.flush(t)
	var id, published string
	if err := f.st.DB.QueryRow(`SELECT notification_id, published_message FROM task_notification_outbox`).Scan(&id, &published); err != nil {
		t.Fatal(err)
	}
	letters := storedLetters(t, f.st)
	if len(letters) != 1 || !strings.HasPrefix(id, "tn-") || letters[0].Key != id || letters[0].ID != published {
		t.Fatalf("letters = %+v; want one keyed %q with id %q", letters, id, published)
	}
}

// A recipient whose inbox is at its cap gets the letter stored dead: the
// row counts as published with the id of the dead letter and is not sent
// again.
func TestPublisherInboxFullMarksPublished(t *testing.T) {
	t.Parallel()
	f := newNotifyFixture(t, notifyDirectory{login: "customer", inboxCap: 1})
	if _, err := f.mail.Send(mail.Letter{From: "user:customer", To: "agent:worker", Body: "first", NeedsReply: true}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	customer := tasks.CustomerActor("customer")
	if _, err := f.svc.CreateQueue(ctx, customer, tasks.CreateQueueInput{Prefix: "FULL", Name: "Full"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateTask(ctx, customer, tasks.CreateTaskInput{Queue: "FULL", Title: "t", Assignee: "worker"}); err != nil {
		t.Fatal(err)
	}
	f.flush(t)
	letters := storedLetters(t, f.st)
	if len(letters) != 2 || letters[1].Kind != "task.assigned" || letters[1].DeadReason != mail.DeadQueueLimit {
		t.Fatalf("letters = %+v; want the assignment stored dead", letters)
	}
	var published, message, lastError string
	var attempts int
	if err := f.st.DB.QueryRow(`SELECT published_at, published_message, last_error, attempts FROM task_notification_outbox`).
		Scan(&published, &message, &lastError, &attempts); err != nil {
		t.Fatal(err)
	}
	if published == "" || message != letters[1].ID || lastError != "" || attempts != 1 {
		t.Fatalf("row = published %q, message %q, last_error %q, attempts %d; want published with %s",
			published, message, lastError, attempts, letters[1].ID)
	}
	calls := f.room.calls()
	f.now = f.now.Add(time.Hour)
	f.flush(t)
	if f.room.calls() != calls {
		t.Fatalf("a published row was sent again")
	}
}

// lateRoom is a Mailroom that is not ready until it is bound, as the
// daemon's core client before the module has its token.
type lateRoom struct {
	tasks.Mailroom
	mu    sync.Mutex
	ready bool
}

func (r *lateRoom) SendMail(ctx context.Context, req modproto.MailSendRequest) (modproto.MailSendResponse, error) {
	r.mu.Lock()
	ready := r.ready
	r.mu.Unlock()
	if !ready {
		return modproto.MailSendResponse{}, modkit.ErrCoreNotReady
	}
	return r.Mailroom.SendMail(ctx, req)
}

// A core that cannot be reached yet is not an attempt: the row keeps its
// attempts, due time and error, and the next flush sends it.
func TestPublisherUnreachableCoreIsNotAnAttempt(t *testing.T) {
	t.Parallel()
	f := newNotifyFixture(t, notifyDirectory{login: "customer"})
	late := &lateRoom{Mailroom: f.room}
	var logs bytes.Buffer
	f.pub = NewPublisher(f.st.DB, late, func() time.Time { return f.now }, slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	ctx := context.Background()
	customer := tasks.CustomerActor("customer")
	if _, err := f.svc.CreateQueue(ctx, customer, tasks.CreateQueueInput{Prefix: "LATE", Name: "Late"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateTask(ctx, customer, tasks.CreateTaskInput{Queue: "LATE", Title: "a", Assignee: "worker"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateTask(ctx, customer, tasks.CreateTaskInput{Queue: "LATE", Title: "b", Assignee: "worker"}); err != nil {
		t.Fatal(err)
	}
	type state struct {
		attempts      int
		next, lastErr string
		published     string
	}
	read := func() []state {
		rows, err := f.st.DB.Query(`SELECT attempts, next_attempt_at, last_error, published_at
			FROM task_notification_outbox ORDER BY event_sequence, notification_id`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []state
		for rows.Next() {
			var s state
			if err := rows.Scan(&s.attempts, &s.next, &s.lastErr, &s.published); err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
		return out
	}
	before := read()
	f.flush(t)
	if after := read(); !reflect.DeepEqual(after, before) || len(after) != 2 {
		t.Fatalf("rows after an unreachable core = %+v; want unchanged %+v", after, before)
	}
	if n := strings.Count(logs.String(), "level=DEBUG"); n != 1 || strings.Contains(logs.String(), "level=WARN") {
		t.Fatalf("want one debug line for the deferred pass:\n%s", logs.String())
	}
	late.mu.Lock()
	late.ready = true
	late.mu.Unlock()
	f.flush(t)
	if letters := storedLetters(t, f.st); len(letters) != 2 {
		t.Fatalf("letters after the core answers = %+v; want both", letters)
	}
	for _, s := range read() {
		if s.attempts != 1 || s.published == "" {
			t.Fatalf("row after the core answers = %+v; want published at the first attempt", s)
		}
	}
}

// A system sender the tasks module does not declare is refused by the core
// (403 forbidden). The letter keeps its sender: the row backs off as a failed
// attempt, visible in last_error, and nothing goes out as system:tasks.
func TestPublisherUndeclaredSystemSenderBacksOff(t *testing.T) {
	t.Parallel()
	f := newNotifyFixture(t, notifyDirectory{login: "customer"})
	at := store.FormatTime(f.now)
	ctx := context.Background()
	customer := tasks.CustomerActor("customer")
	if _, err := f.svc.CreateQueue(ctx, customer, tasks.CreateQueueInput{Prefix: "SYS", Name: "System"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateTask(ctx, customer, tasks.CreateTaskInput{Queue: "SYS", Title: "t", Assignee: "worker"}); err != nil {
		t.Fatal(err)
	}
	// The notification is caused by a system principal tasks does not
	// declare as a sender.
	if _, err := f.st.DB.Exec(`UPDATE task_notification_outbox
		SET notification_id = 'tn-undeclared', data = json_set(data, '$.from', 'system:tariboyd')`); err != nil {
		t.Fatal(err)
	}
	f.flush(t)
	if letters := storedLetters(t, f.st); len(letters) != 0 {
		t.Fatalf("letters = %+v; want none", letters)
	}
	for _, req := range f.room.sends {
		if req.From == SenderTasks {
			t.Fatalf("sent as %s: %+v", SenderTasks, req)
		}
	}
	var attempts int
	var next, published, lastError string
	if err := f.st.DB.QueryRow(`SELECT attempts, next_attempt_at, published_at, last_error
		FROM task_notification_outbox WHERE notification_id = 'tn-undeclared'`).
		Scan(&attempts, &next, &published, &lastError); err != nil {
		t.Fatal(err)
	}
	if attempts != 1 || next <= at || published != "" || !strings.Contains(lastError, "may not send as system:tariboyd") {
		t.Fatalf("row = attempts %d, next %q, published %q, last_error %q; want one failed attempt backed off",
			attempts, next, published, lastError)
	}
}

// The state after an answer that raced a send: the pass had read the
// question row, the answer marked the row sent and wrote its close intents,
// and the pass sends the question anyway. One pass sends, then closes, so it
// leaves the letter stored and closed.
func TestPassSendsBeforeItCloses(t *testing.T) {
	t.Parallel()
	f := newNotifyFixture(t, notifyDirectory{login: "customer"})
	f.svc.SetMailroom(f.room)
	f.pub.SetCloser(f.svc)
	ctx := context.Background()
	customer := tasks.CustomerActor("customer")
	if _, err := f.svc.CreateQueue(ctx, customer, tasks.CreateQueueInput{Prefix: "NOTE", Name: "Notify"}); err != nil {
		t.Fatal(err)
	}
	task, err := f.svc.CreateTask(ctx, customer, tasks.CreateTaskInput{Queue: "NOTE", Title: "t", Assignee: "worker"})
	if err != nil {
		t.Fatal(err)
	}
	f.flush(t) // the assignment
	if _, err := f.svc.AddComment(ctx, tasks.AgentActor("worker"), task.Key, tasks.AddCommentInput{Body: "@user:customer ?"}); err != nil {
		t.Fatal(err)
	}
	var answer tasks.CommentResult
	f.room.mu.Lock()
	f.room.beforeSend = func() {
		var err error
		if answer, err = f.svc.AddComment(ctx, customer, task.Key, tasks.AddCommentInput{Body: "yes"}); err != nil {
			t.Error(err)
		}
	}
	f.room.mu.Unlock()
	f.flush(t)
	var id, published, lastError string
	if err := f.st.DB.QueryRow(`SELECT notification_id, published_at, last_error FROM task_notification_outbox
		WHERE message_type = 'task.question'`).Scan(&id, &published, &lastError); err != nil {
		t.Fatal(err)
	}
	if published == "" || lastError != "answered before delivery" {
		t.Fatalf("question row = published %q, last_error %q; want it marked by the answer", published, lastError)
	}
	var letterID string
	if err := f.st.DB.QueryRow(`SELECT id FROM mail WHERE idempotency_key = ?`, id).Scan(&letterID); err != nil {
		t.Fatalf("the question in flight was not sent: %v", err)
	}
	got, _, err := f.mail.Show("user:customer", letterID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Open() || got.CloseNote != fmt.Sprintf("task-comment:%d", answer.Comment.ID) {
		t.Fatalf("question letter after one pass = %+v; want closed by the answer", got)
	}
	var intents int
	if err := f.st.DB.QueryRow(`SELECT COUNT(*) FROM task_mail_close_outbox`).Scan(&intents); err != nil || intents != 0 {
		t.Fatalf("intents left = %d, %v; want none", intents, err)
	}
}

// countingCloser counts the passes of a publisher: each pass runs the close
// intents once.
type countingCloser struct {
	Closer
	mu     sync.Mutex
	passes int
}

func (c *countingCloser) FlushMailCloses(ctx context.Context) (int, error) {
	c.mu.Lock()
	c.passes++
	c.mu.Unlock()
	return c.Closer.FlushMailCloses(ctx)
}

func (c *countingCloser) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.passes
}

// Signal makes Run pass at once; the tick here never comes during the test.
func TestSignalRunsAPassAtOnce(t *testing.T) {
	t.Parallel()
	f := newNotifyFixture(t, notifyDirectory{login: "customer"})
	f.svc.SetMailroom(f.room)
	closer := &countingCloser{Closer: f.svc}
	f.pub.SetCloser(closer)
	f.pub.tick = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.pub.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	if !testutil.WaitFor(5*time.Second, func() bool { return closer.count() == 1 }) {
		t.Fatal("Run made no first pass")
	}
	customer := tasks.CustomerActor("customer")
	if _, err := f.svc.CreateQueue(ctx, customer, tasks.CreateQueueInput{Prefix: "NOTE", Name: "Notify"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateTask(ctx, customer, tasks.CreateTaskInput{Queue: "NOTE", Title: "t", Assignee: "worker"}); err != nil {
		t.Fatal(err)
	}
	if got := storedLetters(t, f.st); len(got) != 0 {
		t.Fatalf("letters before the signal = %+v", got)
	}
	f.pub.Signal()
	f.pub.Signal() // never blocks
	if !testutil.WaitFor(5*time.Second, func() bool { return len(storedLetters(t, f.st)) == 1 }) {
		t.Fatalf("no pass after Signal: passes %d", closer.count())
	}
}

// fakeQueueAddresses counts the syncs and repairs; a sync fails as an
// unreachable core while down is above zero, counting down.
type fakeQueueAddresses struct {
	mu      sync.Mutex
	down    int
	syncs   int
	repairs int
}

func (a *fakeQueueAddresses) SyncQueueAddresses(context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.syncs++
	if a.down > 0 {
		a.down--
		return modkit.ErrCoreNotReady
	}
	return nil
}

func (a *fakeQueueAddresses) RepairQueueAddresses(context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.repairs++
	return nil
}

func (a *fakeQueueAddresses) counts() (syncs, repairs int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.syncs, a.repairs
}

// Run registers every queue once at start, waiting for a core that does not
// listen yet, and reports it on QueueAddressesSynced; then every pass repairs
// the addresses a failed registration left stale.
func TestRunSyncsQueueAddressesAtStartAndRepairsOnEachPass(t *testing.T) {
	t.Parallel()
	f := newNotifyFixture(t, notifyDirectory{login: "customer"})
	addresses := &fakeQueueAddresses{down: 2}
	f.pub.SetQueueAddresses(addresses)
	f.pub.tick = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.pub.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	select {
	case <-f.pub.QueueAddressesSynced():
	case <-time.After(10 * time.Second):
		t.Fatal("the start-up sync did not end")
	}
	if syncs, _ := addresses.counts(); syncs != 3 {
		t.Fatalf("syncs = %d; want 3: two unreachable, then the one that succeeds", syncs)
	}
	if !testutil.WaitFor(5*time.Second, func() bool { _, repairs := addresses.counts(); return repairs == 1 }) {
		t.Fatal("the first pass did not repair the addresses")
	}
	f.pub.Signal()
	if !testutil.WaitFor(5*time.Second, func() bool { _, repairs := addresses.counts(); return repairs == 2 }) {
		t.Fatal("a pass after Signal did not repair the addresses")
	}
}

// ranCloser reports n close intents run by each pass.
type ranCloser struct{ n int }

func (c ranCloser) FlushMailCloses(context.Context) (int, error) { return c.n, nil }

// A pass calls afterCloses only when it ran a close intent.
func TestFlushCallsAfterClosesOnlyWhenAnIntentRan(t *testing.T) {
	t.Parallel()
	f := newNotifyFixture(t, notifyDirectory{login: "customer"})
	for _, n := range []int{0, 1} {
		calls := 0
		f.pub.SetCloser(ranCloser{n: n})
		f.pub.SetAfterCloses(func() { calls++ })
		if err := f.pub.Flush(context.Background()); err != nil {
			t.Fatal(err)
		}
		if calls != n {
			t.Fatalf("a pass that ran %d intents called afterCloses %d times", n, calls)
		}
	}
}

// passLog records the steps of the passes of a publisher in order.
type passLog struct {
	mu    sync.Mutex
	steps []string
}

func (l *passLog) add(step string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.steps = append(l.steps, step)
}

func (l *passLog) get() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.steps...)
}

// loggedAddresses records each sync and repair of the queue addresses.
type loggedAddresses struct{ log *passLog }

func (a loggedAddresses) SyncQueueAddresses(context.Context) error {
	a.log.add("addresses")
	return nil
}

func (a loggedAddresses) RepairQueueAddresses(context.Context) error {
	a.log.add("addresses")
	return nil
}

// loggedLimits records each sync of the budget limits; a sync answers the
// next of errs while there is one.
type loggedLimits struct {
	log  *passLog
	mu   sync.Mutex
	errs []error
}

func (l *loggedLimits) SyncBudgetLimits(context.Context) error {
	l.log.add("limits")
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.errs) == 0 {
		return nil
	}
	err := l.errs[0]
	l.errs = l.errs[1:]
	return err
}

// loggedCloser records each run of the close intents.
type loggedCloser struct{ log *passLog }

func (c loggedCloser) FlushMailCloses(context.Context) (int, error) {
	c.log.add("close")
	return 0, nil
}

// newLoggedPass is a fixture whose publisher records its steps, with one
// notification due to send; the limit syncs answer limitErrs first.
func newLoggedPass(t *testing.T, limitErrs ...error) (*notifyFixture, *passLog) {
	t.Helper()
	f := newNotifyFixture(t, notifyDirectory{login: "customer"})
	log := &passLog{}
	f.pub.SetQueueAddresses(loggedAddresses{log: log})
	f.pub.SetLimits(&loggedLimits{log: log, errs: limitErrs})
	f.pub.SetCloser(loggedCloser{log: log})
	ctx := context.Background()
	customer := tasks.CustomerActor("customer")
	if _, err := f.svc.CreateQueue(ctx, customer, tasks.CreateQueueInput{Prefix: "NOTE", Name: "Notify"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateTask(ctx, customer, tasks.CreateTaskInput{Queue: "NOTE", Title: "t", Assignee: "worker"}); err != nil {
		t.Fatal(err)
	}
	f.room.mu.Lock()
	f.room.beforeSend = func() { log.add("send") }
	f.room.mu.Unlock()
	return f, log
}

// A pass repairs the queue addresses, syncs the budget limits, sends, then
// closes.
func TestPassSyncsTheLimitsAfterTheAddressesBeforeTheSends(t *testing.T) {
	t.Parallel()
	f, log := newLoggedPass(t)
	f.flush(t)
	if got, want := log.get(), []string{"addresses", "limits", "send", "close"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("pass = %v; want %v", got, want)
	}
}

// A set of limits the core refuses fails the pass's result but not the
// pass: it still sends and closes.
func TestARefusedLimitSetDoesNotStopThePass(t *testing.T) {
	t.Parallel()
	refused := &modkit.CoreError{Status: 400, Code: "invalid_argument", Msg: "limit task:1: values: 100001 values"}
	f, log := newLoggedPass(t, refused)
	err := f.pub.Flush(context.Background())
	if !errors.Is(err, refused) {
		t.Fatalf("Flush = %v; want the refusal", err)
	}
	if got, want := log.get(), []string{"addresses", "limits", "send", "close"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("pass = %v; want %v", got, want)
	}
}

// A limits sync that finds the core unreachable does not end the pass and
// is not in its error: a PUT that timed out says nothing of the sends and
// closes, which the core may still answer.
func TestAnUnreachableCoreAtTheLimitsDoesNotEndThePass(t *testing.T) {
	t.Parallel()
	f, log := newLoggedPass(t, modkit.ErrCoreNotReady)
	f.flush(t)
	if got, want := log.get(), []string{"addresses", "limits", "send", "close"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("pass = %v; want %v", got, want)
	}
	if got := storedLetters(t, f.st); len(got) != 1 {
		t.Fatalf("letters after the pass = %+v; want the notification sent", got)
	}
}

// runPublisher runs f.pub until stop or the end of the test; stop returns
// once Run has returned.
func runPublisher(t *testing.T, f *notifyFixture) (stop func()) {
	t.Helper()
	f.pub.tick = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.pub.Run(ctx)
	}()
	stop = func() {
		cancel()
		<-done
	}
	t.Cleanup(stop)
	return stop
}

// Run's start-up step syncs the budget limits after the queue addresses,
// waiting for a core that does not listen yet, before it reports
// QueueAddressesSynced, which the daemon's ready report waits for.
func TestRunSyncsTheLimitsAtStartBeforeTheSyncedReport(t *testing.T) {
	t.Parallel()
	f, log := newLoggedPass(t, modkit.ErrCoreNotReady, modkit.ErrCoreNotReady)
	runPublisher(t, f)
	select {
	case <-f.pub.QueueAddressesSynced():
	case <-time.After(10 * time.Second):
		t.Fatal("the start-up sync did not end")
	}
	want := []string{"addresses", "limits", "limits", "limits"}
	if got := log.get(); len(got) < len(want) || !reflect.DeepEqual(got[:len(want)], want) {
		t.Fatalf("steps at the synced report = %v; want them to start with %v", got, want)
	}
}

// A set the core refuses at start is logged at Warn and does not hold the
// synced report.
func TestARefusedLimitSetAtStartIsLoggedAndReported(t *testing.T) {
	t.Parallel()
	refused := &modkit.CoreError{Status: 400, Code: "invalid_argument", Msg: "too many limits"}
	f, log := newLoggedPass(t, refused)
	stop := runPublisher(t, f)
	select {
	case <-f.pub.QueueAddressesSynced():
	case <-time.After(10 * time.Second):
		t.Fatal("the start-up sync did not end")
	}
	stop()
	if got := log.get(); len(got) < 2 || got[1] != "limits" {
		t.Fatalf("steps = %v; want the limits synced at start", got)
	}
	if logs := f.logs.String(); !strings.Contains(logs, "level=WARN") || !strings.Contains(logs, "too many limits") {
		t.Fatalf("logs = %s; want the refusal at Warn", logs)
	}
}

// A limits step that has found the core unreachable for a minute or more is
// logged at Warn, at most once a minute while it lasts; a sync that does not
// find the core unreachable ends the outage, and the next one counts anew.
func TestAnUnreachableLimitsStepIsWarnedAfterAMinute(t *testing.T) {
	t.Parallel()
	const line = "task budget limits not synced: the core cannot be reached"
	down := modkit.ErrCoreNotReady
	// Offsets in seconds from the first pass, the answer of the limits
	// step at it, and how many Warn lines the log holds after it.
	passes := []struct {
		at    int
		err   error
		warns int
	}{
		{0, down, 0}, {30, down, 0}, {60, down, 1}, {90, down, 1}, {119, down, 1}, {120, down, 2},
		{130, nil, 2},
		{140, down, 2}, {190, down, 2}, {200, down, 3},
	}
	errs := make([]error, len(passes))
	for i, p := range passes {
		errs[i] = p.err
	}
	f, _ := newLoggedPass(t, errs...)
	start := f.now
	for _, p := range passes {
		f.now = start.Add(time.Duration(p.at) * time.Second)
		f.flush(t)
		if got := strings.Count(f.logs.String(), line); got != p.warns {
			t.Fatalf("after the pass at +%ds: %d Warn lines; want %d\n%s", p.at, got, p.warns, f.logs.String())
		}
	}
	logs := f.logs.String()
	if !strings.Contains(logs, "level=WARN") || !strings.Contains(logs, "since=") || !strings.Contains(logs, "err=") {
		t.Fatalf("logs = %s; want the Warn with the error and since when", logs)
	}
}

// Flush itself waits on the adoption barrier or its context: a direct flush
// sends nothing while adoption is held, and a canceled flush sends nothing
// either.
func TestFlushWaitsOnTheAdoptionBarrier(t *testing.T) {
	t.Parallel()
	f := newNotifyFixture(t, notifyDirectory{login: "customer"})
	ctx := context.Background()
	customer := tasks.CustomerActor("customer")
	if _, err := f.svc.CreateQueue(ctx, customer, tasks.CreateQueueInput{Prefix: "WAIT", Name: "Wait", ResponsibleAgent: "triager"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateTask(ctx, customer, tasks.CreateTaskInput{Queue: "WAIT", Title: "held"}); err != nil {
		t.Fatal(err)
	}
	barrier := make(chan struct{})
	f.pub.SetAdoptionBarrier(barrier)

	flushCtx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- f.pub.Flush(flushCtx) }()
	select {
	case err := <-done:
		t.Fatalf("Flush returned %v while the barrier was held; want it waiting", err)
	case <-time.After(300 * time.Millisecond):
	}
	if f.room.calls() != 0 || len(storedLetters(t, f.st)) != 0 {
		t.Fatalf("a flush sent before adoption: calls %d, letters %+v", f.room.calls(), storedLetters(t, f.st))
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled Flush = %v; want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a canceled Flush did not return")
	}
	if f.room.calls() != 0 {
		t.Fatalf("the canceled flush sent %d letters; want none", f.room.calls())
	}
	close(barrier)
	f.flush(t)
	if len(storedLetters(t, f.st)) != 1 {
		t.Fatalf("letters after adoption = %+v; want the notification sent", storedLetters(t, f.st))
	}
}

// Run's start-up sync also waits on the barrier: nothing of the publisher
// reaches the core before adoption, and the synced report follows it.
func TestRunSyncWaitsOnTheAdoptionBarrier(t *testing.T) {
	t.Parallel()
	f := newNotifyFixture(t, notifyDirectory{login: "customer"})
	addresses := &fakeQueueAddresses{}
	f.pub.SetQueueAddresses(addresses)
	f.pub.tick = time.Hour
	barrier := make(chan struct{})
	f.pub.SetAdoptionBarrier(barrier)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.pub.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	select {
	case <-f.pub.QueueAddressesSynced():
		t.Fatal("the start-up sync ended before adoption")
	case <-time.After(300 * time.Millisecond):
	}
	if syncs, repairs := addresses.counts(); syncs != 0 || repairs != 0 {
		t.Fatalf("syncs %d, repairs %d before adoption; want none", syncs, repairs)
	}
	close(barrier)
	select {
	case <-f.pub.QueueAddressesSynced():
	case <-time.After(10 * time.Second):
		t.Fatal("the start-up sync did not end after adoption")
	}
	if syncs, _ := addresses.counts(); syncs != 1 {
		t.Fatalf("syncs after adoption = %d; want 1", syncs)
	}
}

func TestPublisherWarnsAndDeliversMalformedData(t *testing.T) {
	t.Parallel()
	f := newNotifyFixture(t, notifyDirectory{login: "customer"})
	customer := tasks.CustomerActor("customer")
	if _, err := f.svc.CreateQueue(t.Context(), customer, tasks.CreateQueueInput{Prefix: "NOTE", Name: "Notify"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateTask(t.Context(), customer, tasks.CreateTaskInput{Queue: "NOTE", Title: "t", Assignee: "worker"}); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := f.st.DB.QueryRow(`UPDATE task_notification_outbox SET data = '{' WHERE published_at = '' RETURNING notification_id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	f.flush(t)
	if !strings.Contains(f.logs.String(), `level=WARN msg="notification data is not valid JSON" row=`+id) {
		t.Fatalf("missing warning for %s: %s", id, f.logs.String())
	}
	if letters := storedLetters(t, f.st); len(letters) != 1 || letters[0].Key != id || letters[0].From != SenderTasks {
		t.Fatalf("letters = %+v; want one from %s keyed %q", letters, SenderTasks, id)
	}
}
