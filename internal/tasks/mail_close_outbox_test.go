package tasks_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/mail"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/moduleapi/moduleapitest"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/store/storetest"
	"github.com/alekzonder/tariboy/internal/tasknotify"
	"github.com/alekzonder/tariboy/internal/tasks"
)

// intentDirectory accepts every agent and the customer "customer".
type intentDirectory struct{}

func (intentDirectory) AgentExists(string) (bool, error)            { return true, nil }
func (intentDirectory) InboxCap(string) (int, error)                { return 0, nil }
func (intentDirectory) CustomerLogin() string                       { return "customer" }
func (intentDirectory) PluginInstalled(string) (bool, error)        { return false, nil }
func (intentDirectory) PluginReceivesMail(string) (bool, error)     { return false, nil }
func (intentDirectory) QueueExists(string) (bool, error)            { return false, nil }
func (intentDirectory) GroupMembers(string) ([]string, bool, error) { return nil, false, nil }

// closeRoom passes every call to the real core through the module API. It
// counts the close calls; failCloses makes that many close calls fail with an
// answer of the core, and unreachable fails every close as a core that is not
// listening.
type closeRoom struct {
	tasks.Mailroom
	mu          sync.Mutex
	closes      []modproto.MailCloseRequest
	failCloses  int
	refuse      func(modproto.MailCloseRequest) bool
	unreachable bool
}

func (r *closeRoom) CloseMail(ctx context.Context, req modproto.MailCloseRequest) (int, error) {
	r.mu.Lock()
	r.closes = append(r.closes, req)
	unreachable, fail := r.unreachable, r.failCloses > 0 || (r.refuse != nil && r.refuse(req))
	if r.failCloses > 0 {
		r.failCloses--
	}
	r.mu.Unlock()
	if unreachable {
		return 0, modkit.ErrCoreNotReady
	}
	if fail {
		return 0, &modkit.CoreError{Status: http.StatusInternalServerError, Code: "internal", Msg: "close failed"}
	}
	return r.Mailroom.CloseMail(ctx, req)
}

func (r *closeRoom) closeCalls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.closes)
}

// intentFixture is a tasks service whose mail goes through the real module
// API to the real mail service, with a task DEV-… whose assignee asked the
// customer a question the customer got as a letter.
type intentFixture struct {
	st       *store.Store
	now      time.Time
	svc      *tasks.Service
	mail     *mail.Mail
	room     *closeRoom
	pub      *tasknotify.Publisher
	task     tasks.Task
	question string // the id of the question letter
}

func newIntentFixture(t *testing.T) *intentFixture {
	t.Helper()
	f := &intentFixture{st: storetest.Open(t), now: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)}
	clock := func() time.Time { return f.now }
	f.svc = tasks.NewService(f.st.DB, "customer", clock)
	f.mail = mail.New(f.st, clock, intentDirectory{})
	f.room = &closeRoom{Mailroom: moduleapitest.NewCore(t, f.st, f.mail, moduleapitest.TasksIdentity())}
	f.svc.SetMailroom(f.room)
	ctx := context.Background()
	customer := tasks.CustomerActor("customer")
	if _, err := f.svc.CreateQueue(ctx, customer, tasks.CreateQueueInput{Prefix: "DEV", Name: "Development"}); err != nil {
		t.Fatal(err)
	}
	task, err := f.svc.CreateTask(ctx, customer, tasks.CreateTaskInput{Queue: "DEV", Title: "ask", Assignee: "requester"})
	if err != nil {
		t.Fatal(err)
	}
	f.task = task
	if _, err := f.svc.AddComment(ctx, tasks.AgentActor("requester"), task.Key,
		tasks.AddCommentInput{Body: "Need input from @user:customer"}); err != nil {
		t.Fatal(err)
	}
	f.pub = tasknotify.New(f.st.DB, f.room, clock, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := f.pub.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := f.st.DB.QueryRow(`SELECT published_message FROM task_notification_outbox
		WHERE message_type = 'task.question' AND published_at <> ''`).Scan(&id); err != nil || id == "" {
		t.Fatalf("question letter = %q, %v", id, err)
	}
	f.question = id
	return f
}

// answer is the customer's answer on the task; it returns the comment id.
func (f *intentFixture) answer(t *testing.T, svc *tasks.Service) int64 {
	t.Helper()
	res, err := svc.AddComment(context.Background(), tasks.CustomerActor("customer"), f.task.Key,
		tasks.AddCommentInput{Body: "Approved"})
	if err != nil {
		t.Fatal(err)
	}
	return res.Comment.ID
}

func (f *intentFixture) letter(t *testing.T) mail.Letter {
	t.Helper()
	l, _, err := f.mail.Show("user:customer", f.question)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func (f *intentFixture) flush(t *testing.T, svc *tasks.Service) int {
	t.Helper()
	n, err := svc.FlushMailCloses(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// intentRow is one row of task_mail_close_outbox.
type intentRow struct {
	Request, CreatedAt, NextAttemptAt, LastError string
	Attempts                                     int
}

func intents(t *testing.T, st *store.Store) []intentRow {
	t.Helper()
	rows, err := st.DB.Query(`SELECT request, created_at, attempts, next_attempt_at, last_error
		FROM task_mail_close_outbox ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []intentRow
	for rows.Next() {
		var r intentRow
		if err := rows.Scan(&r.Request, &r.CreatedAt, &r.Attempts, &r.NextAttemptAt, &r.LastError); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestAnswerClosesTheQuestionAfterFlush(t *testing.T) {
	t.Parallel()
	f := newIntentFixture(t)
	comment := f.answer(t, f.svc)
	if l := f.letter(t); !l.Open() {
		t.Fatalf("the answer closed the letter inside its transaction: %+v", l)
	}
	rows := intents(t, f.st)
	if len(rows) != 1 {
		t.Fatalf("intents = %+v; want one", rows)
	}
	want := fmt.Sprintf(`{"ids":[%q],"kinds":["task.question"],"to":"user:customer","note":"task-comment:%d"}`,
		f.question, comment)
	if rows[0].Request != want || rows[0].Attempts != 0 || rows[0].NextAttemptAt != store.FormatTime(f.now) {
		t.Fatalf("intent = %+v; want request %s due now", rows[0], want)
	}
	if n := f.flush(t, f.svc); n != 1 {
		t.Fatalf("flush ran %d; want 1", n)
	}
	if l := f.letter(t); l.Open() || l.CloseNote != fmt.Sprintf("task-comment:%d", comment) {
		t.Fatalf("question letter after the flush = %+v", l)
	}
	if rows := intents(t, f.st); len(rows) != 0 {
		t.Fatalf("intents after the flush = %+v; want none", rows)
	}
}

func TestCloseIntentSurvivesAFailedCall(t *testing.T) {
	t.Parallel()
	f := newIntentFixture(t)
	comment := f.answer(t, f.svc)
	f.room.failCloses = 1
	if n := f.flush(t, f.svc); n != 0 {
		t.Fatalf("a failed flush ran %d", n)
	}
	rows := intents(t, f.st)
	if len(rows) != 1 || rows[0].Attempts != 1 || rows[0].LastError != "close failed" ||
		rows[0].NextAttemptAt != store.FormatTime(f.now.Add(2*time.Second)) {
		t.Fatalf("intent after a failed call = %+v; want attempts 1, due in 2s", rows)
	}
	if l := f.letter(t); !l.Open() {
		t.Fatalf("letter closed by a failed call: %+v", l)
	}
	// Not due yet: nothing is called.
	calls := f.room.closeCalls()
	if n := f.flush(t, f.svc); n != 0 || f.room.closeCalls() != calls {
		t.Fatalf("a flush before the intent is due ran %d, calls %d -> %d", n, calls, f.room.closeCalls())
	}
	f.now = f.now.Add(2 * time.Second)
	if n := f.flush(t, f.svc); n != 1 {
		t.Fatalf("the due flush ran %d; want 1", n)
	}
	if l := f.letter(t); l.Open() || l.CloseNote != fmt.Sprintf("task-comment:%d", comment) {
		t.Fatalf("question letter = %+v", l)
	}
	calls = f.room.closeCalls()
	if n := f.flush(t, f.svc); n != 0 || f.room.closeCalls() != calls {
		t.Fatalf("a third flush ran %d and called the core %d times", n, f.room.closeCalls()-calls)
	}
}

func TestCloseIntentRunsOnceAcrossRestart(t *testing.T) {
	t.Parallel()
	f := newIntentFixture(t)
	comment := f.answer(t, f.svc)
	restarted := tasks.NewService(f.st.DB, "customer", func() time.Time { return f.now })
	restarted.SetMailroom(f.room)
	if n := f.flush(t, restarted); n != 1 {
		t.Fatalf("the restarted service ran %d; want 1", n)
	}
	if l := f.letter(t); l.Open() || l.CloseNote != fmt.Sprintf("task-comment:%d", comment) {
		t.Fatalf("question letter = %+v", l)
	}
	calls := f.room.closeCalls()
	if n := f.flush(t, f.svc); n != 0 || f.room.closeCalls() != calls {
		t.Fatalf("the first service ran the intent again: %d, calls %d -> %d", n, calls, f.room.closeCalls())
	}
}

func TestUnreachableCoreKeepsTheIntentUntouched(t *testing.T) {
	t.Parallel()
	f := newIntentFixture(t)
	f.answer(t, f.svc)
	before := intents(t, f.st)
	f.room.unreachable = true
	if n := f.flush(t, f.svc); n != 0 {
		t.Fatalf("flush ran %d against an unreachable core", n)
	}
	if after := intents(t, f.st); len(after) != 1 || after[0] != before[0] {
		t.Fatalf("intent after an unreachable core = %+v; want %+v", after, before)
	}
	f.room.unreachable = false
	if n := f.flush(t, f.svc); n != 1 || f.letter(t).Open() {
		t.Fatalf("flush once the core is back ran %d; letter %+v", n, f.letter(t))
	}
}

// A request the core refuses every time backs off on its own; the intents
// after it still run.
func TestARefusedIntentDoesNotBlockTheNext(t *testing.T) {
	t.Parallel()
	f := newIntentFixture(t)
	ctx := context.Background()
	// A second task whose question the customer also answers.
	other, err := f.svc.CreateTask(ctx, tasks.CustomerActor("customer"), tasks.CreateTaskInput{Queue: "DEV", Title: "other", Assignee: "requester"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddComment(ctx, tasks.AgentActor("requester"), other.Key,
		tasks.AddCommentInput{Body: "Also @user:customer"}); err != nil {
		t.Fatal(err)
	}
	f.answer(t, f.svc)
	if _, err := f.svc.AddComment(ctx, tasks.CustomerActor("customer"), other.Key, tasks.AddCommentInput{Body: "Yes"}); err != nil {
		t.Fatal(err)
	}
	f.room.refuse = func(req modproto.MailCloseRequest) bool { return slices.Contains(req.IDs, f.question) }
	if n := f.flush(t, f.svc); n != 1 {
		t.Fatalf("flush ran %d; want the second intent", n)
	}
	rows := intents(t, f.st)
	if len(rows) != 1 || rows[0].Attempts != 1 {
		t.Fatalf("intents = %+v; want the refused one, attempts 1", rows)
	}
}

// An intent that backs off while the asker asks again on the task closes
// only the letters it names: the newer question stays open.
func TestABackedOffIntentLeavesANewerQuestionOpen(t *testing.T) {
	t.Parallel()
	f := newIntentFixture(t)
	ctx := context.Background()
	comment := f.answer(t, f.svc)
	f.room.failCloses = 1
	if n := f.flush(t, f.svc); n != 0 {
		t.Fatalf("a failed flush ran %d", n)
	}
	if _, err := f.svc.AddComment(ctx, tasks.AgentActor("requester"), f.task.Key,
		tasks.AddCommentInput{Body: "One more thing, @user:customer"}); err != nil {
		t.Fatal(err)
	}
	if err := f.pub.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	var newer string
	if err := f.st.DB.QueryRow(`SELECT published_message FROM task_notification_outbox
		WHERE message_type = 'task.question' AND published_message NOT IN ('', ?)`, f.question).Scan(&newer); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(2 * time.Second)
	if n := f.flush(t, f.svc); n != 1 {
		t.Fatalf("the retry ran %d; want 1", n)
	}
	if l := f.letter(t); l.Open() || l.CloseNote != fmt.Sprintf("task-comment:%d", comment) {
		t.Fatalf("the answered question = %+v", l)
	}
	if l, _, err := f.mail.Show("user:customer", newer); err != nil || !l.Open() {
		t.Fatalf("the newer question = %+v, %v; want open", l, err)
	}
}

// The signal runs after the commit: what it wakes sees the intent.
func TestOutboxSignalRunsAfterTheCommit(t *testing.T) {
	t.Parallel()
	f := newIntentFixture(t)
	var seen []int
	f.svc.SetOutboxSignal(func() {
		var n int
		if err := f.st.DB.QueryRow(`SELECT COUNT(*) FROM task_mail_close_outbox`).Scan(&n); err != nil {
			t.Error(err)
		}
		seen = append(seen, n)
	})
	f.answer(t, f.svc)
	if len(seen) == 0 || seen[len(seen)-1] != 1 {
		t.Fatalf("signal saw intents %v; want a call after the commit that sees 1", seen)
	}
}
