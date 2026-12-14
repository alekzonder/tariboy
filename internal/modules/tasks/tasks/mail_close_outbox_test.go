package tasks_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	tasksmodule "github.com/alekzonder/tariboy/internal/modules/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/taskstest"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
)

// intentDirectory accepts every agent and the customer "customer".
type intentDirectory struct{}

func (intentDirectory) AgentExists(string) (bool, error)            { return true, nil }
func (intentDirectory) InboxCap(string) (int, error)                { return 0, nil }
func (intentDirectory) CustomerLogin() string                       { return "customer" }
func (intentDirectory) PluginInstalled(string) (bool, error)        { return false, nil }
func (intentDirectory) PluginReceivesMail(string) (bool, error)     { return false, nil }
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
	st       *taskstest.Store
	core     *store.Store
	now      time.Time
	svc      *tasks.Service
	mail     *mail.Mail
	room     *closeRoom
	pub      *tasksmodule.Publisher
	task     tasks.Task
	question string // the id of the question letter
}

func newIntentFixture(t *testing.T) *intentFixture {
	t.Helper()
	f := &intentFixture{st: taskstest.Open(t), core: storetest.Open(t), now: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)}
	clock := func() time.Time { return f.now }
	f.svc = tasks.NewService(f.st.DB, "customer", clock)
	f.svc.SetAgentSource(storetest.AgentSource(f.core.Reader()))
	f.mail = mail.New(f.core, clock, intentDirectory{})
	f.room = &closeRoom{Mailroom: moduleapitest.NewCore(t, f.core, f.mail, moduleapitest.TasksIdentity())}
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
	f.pub = tasksmodule.NewPublisher(f.st.DB, f.room, clock, slog.New(slog.NewTextHandler(io.Discard, nil)))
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

// answerOffline answers while the core is unreachable, so the close the
// answer runs after its commit fails and its intent stays for the worker.
func (f *intentFixture) answerOffline(t *testing.T, svc *tasks.Service) int64 {
	t.Helper()
	f.room.mu.Lock()
	f.room.unreachable = true
	f.room.mu.Unlock()
	defer func() {
		f.room.mu.Lock()
		f.room.unreachable = false
		f.room.mu.Unlock()
	}()
	return f.answer(t, svc)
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

func intents(t *testing.T, st *taskstest.Store) []intentRow {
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

// The answer closes the letter through the module API right after its
// commit: no pass of the worker runs, and no intent is left.
func TestAnswerClosesTheQuestionAtOnce(t *testing.T) {
	t.Parallel()
	f := newIntentFixture(t)
	comment := f.answer(t, f.svc)
	if l := f.letter(t); l.Open() || l.CloseNote != fmt.Sprintf("task-comment:%d", comment) {
		t.Fatalf("question letter after the answer = %+v; want closed with task-comment:%d", l, comment)
	}
	if rows := intents(t, f.st); len(rows) != 0 {
		t.Fatalf("intents after the answer = %+v; want none", rows)
	}
	want := modproto.MailCloseRequest{IDs: []string{f.question}, Kinds: []string{"task.question"},
		To: "user:customer", Note: fmt.Sprintf("task-comment:%d", comment)}
	if f.room.closeCalls() != 1 || !reflect.DeepEqual(f.room.closes[0], want) {
		t.Fatalf("close calls = %+v; want one %+v", f.room.closes, want)
	}
}

// When the close after the commit fails, the answer still succeeds; its
// intent stays as written, with no attempt counted, and the worker runs it.
func TestAnswerClosesTheQuestionAfterFlush(t *testing.T) {
	t.Parallel()
	f := newIntentFixture(t)
	comment := f.answerOffline(t, f.svc)
	if l := f.letter(t); !l.Open() {
		t.Fatalf("an unreachable core closed the letter: %+v", l)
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
	comment := f.answerOffline(t, f.svc)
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
	comment := f.answerOffline(t, f.svc)
	restarted := tasks.NewService(f.st.DB, "customer", func() time.Time { return f.now })
	restarted.SetAgentSource(storetest.AgentSource(f.core.Reader()))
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
	f.answerOffline(t, f.svc)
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
	f.answerOffline(t, f.svc)
	f.room.unreachable = true
	if _, err := f.svc.AddComment(ctx, tasks.CustomerActor("customer"), other.Key, tasks.AddCommentInput{Body: "Yes"}); err != nil {
		t.Fatal(err)
	}
	f.room.unreachable = false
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
	comment := f.answerOffline(t, f.svc)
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

// The signal runs after the commit and after the close the command runs: what
// it wakes sees the intent only when that close failed.
func TestOutboxSignalRunsAfterTheCommit(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		offline bool
		want    int
	}{{"closed at once", false, 0}, {"left to the worker", true, 1}} {
		f := newIntentFixture(t)
		var seen []int
		f.svc.SetOutboxSignal(func() {
			var n int
			if err := f.st.DB.QueryRow(`SELECT COUNT(*) FROM task_mail_close_outbox`).Scan(&n); err != nil {
				t.Error(err)
			}
			seen = append(seen, n)
		})
		if c.offline {
			f.answerOffline(t, f.svc)
		} else {
			f.answer(t, f.svc)
		}
		if len(seen) == 0 || seen[len(seen)-1] != c.want {
			t.Fatalf("%s: signal saw intents %v; want a last call that sees %d", c.name, seen, c.want)
		}
	}
}

func TestIterationCloseRetryReplies(t *testing.T) {
	t.Parallel()
	for _, reply := range []string{`{"closed":0}`, `{"closed":1}`, `{}`, `{"closed":-1}`, `{"closed":"0"}`, `{"closed":null}`, `{"closed":0,"closed":1}`} {
		t.Run(reply, func(t *testing.T) {
			f := newIntentFixture(t)
			const raw = `{"to":"agent:worker","kinds":["task.goal"],"data":{"task_key":"T-1"},` +
				`"created_before":"2026-09-03T12:00:00Z","if_recipient":{"source_seq":93},"note":"iteration-end:it"}`
			if _, err := f.st.DB.Exec(`INSERT INTO task_mail_close_outbox(request,created_at,next_attempt_at) VALUES (?,'','')`, raw); err != nil {
				t.Fatal(err)
			}
			client := moduleapitest.Serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ctx, cancel := context.WithTimeout(r.Context(), time.Second)
				defer cancel()
				if _, err := f.st.DB.ExecContext(ctx, "SELECT 1"); err != nil {
					t.Errorf("writer held: %v", err)
				}
				_, _ = io.WriteString(w, `{"ok":true,"result":`+reply+"}")
			}), "test")
			room := &closeRoom{Mailroom: client}
			f.svc.SetMailroom(room)
			n := f.flush(t, f.svc)
			rows := intents(t, f.st)
			if room.closeCalls() != 1 || room.closes[0].IfRecipient == nil || room.closes[0].IfRecipient.SourceSeq != 93 {
				t.Fatalf("requests %+v", room.closes)
			}
			if reply == `{"closed":0}` || reply == `{"closed":1}` {
				if n != 1 || len(rows) != 0 {
					t.Fatalf("ran %d, rows %+v", n, rows)
				}
			} else if n != 0 || len(rows) != 1 || rows[0].Request != raw || rows[0].Attempts != 1 || rows[0].LastError == "" {
				t.Fatalf("ran %d, rows %+v", n, rows)
			}
		})
	}
}

func TestIterationCloseMalformedConditionNeverDispatched(t *testing.T) {
	t.Parallel()
	f := newIntentFixture(t)
	invalid := []string{`null`, `{}`, `{"source_seq":null}`, `{"source_seq":-1}`, `{"source_seq":2,"source_seq":3}`, `null,"if_recipient":{"source_seq":1}`}
	for _, condition := range invalid {
		req := `{"to":"agent:worker","note":"iteration-end:it","if_recipient":` + condition + "}"
		if _, err := f.st.DB.Exec(`INSERT INTO task_mail_close_outbox(request,created_at,next_attempt_at) VALUES (?,'','')`, req); err != nil {
			t.Fatal(err)
		}
	}
	if n := f.flush(t, f.svc); n != 0 || f.room.closeCalls() != 0 {
		t.Fatalf("ran %d, calls %d", n, f.room.closeCalls())
	}
	rows := intents(t, f.st)
	if len(rows) != len(invalid) {
		t.Fatalf("rows %+v", rows)
	}
	for _, row := range rows {
		if row.Attempts != 1 || row.LastError == "" {
			t.Fatalf("missing backoff: %+v", row)
		}
	}
}

const legacyGoalClose = `{"note":"iteration-end:private-id","to":"agent:worker","kinds":["task.goal"],"data":{"task_key":"T-1"},"created_before":"2026-09-03T12:00:00.123Z"}`

func TestLegacyCloseMixedBatch(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path, corePath := filepath.Join(dir, "tasks.db"), filepath.Join(dir, "core.db")
	st := taskstest.OpenAt(t, path)
	core := storetest.OpenAt(t, corePath)
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	add := func(raw string) {
		t.Helper()
		if _, err := st.DB.Exec(`INSERT INTO task_mail_close_outbox(request,created_at,next_attempt_at) VALUES (?,'','')`, raw); err != nil {
			t.Fatal(err)
		}
	}
	for range 101 {
		add(legacyGoalClose)
	}
	add(`{"ids":["m-1"],"note":"task-comment:1"}`)
	add(`{"kinds":["task.goal"],"to":"agent:worker","note":"unrelated"}`)
	room := &closeRoom{Mailroom: moduleapitest.NewCore(t, core, mail.New(core, clock, intentDirectory{}), moduleapitest.TasksIdentity())}
	var log bytes.Buffer
	svc := tasks.NewService(st.DB, "customer", clock)
	svc.SetMailroom(room)
	svc.SetLogger(slog.New(slog.NewTextHandler(&log, nil)))
	if n, err := svc.FlushMailCloses(t.Context()); err != nil || n != 0 || room.closeCalls() != 0 {
		t.Fatalf("no resolver ran %d, calls %d, %v", n, room.closeCalls(), err)
	}
	if !strings.Contains(log.String(), `msg="iteration close recipient lifetime unknown" intent=1`) || strings.Contains(log.String(), "private-id") || strings.Contains(log.String(), "worker") {
		t.Fatalf("unexpected warning %q", log.String())
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if err := core.Close(); err != nil {
		t.Fatal(err)
	}
	st = taskstest.OpenAt(t, path)
	core, err := store.Open(corePath)
	if err != nil {
		t.Fatal(err)
	}
	defer core.Close()
	svc = tasks.NewService(st.DB, "customer", clock)
	room = &closeRoom{Mailroom: moduleapitest.NewCore(t, core, mail.New(core, clock, intentDirectory{}), moduleapitest.TasksIdentity())}
	svc.SetMailroom(room)
	svc.SetLogger(slog.New(slog.DiscardHandler))
	if n, err := svc.FlushMailCloses(t.Context()); err != nil || n != 2 || room.closeCalls() != 2 || !slices.Equal(room.closes[0].IDs, []string{"m-1"}) || room.closes[1].Note != "unrelated" || room.closes[1].IfRecipient != nil {
		t.Fatalf("second page ran %d, calls %+v, %v", n, room.closes, err)
	}
	rows := intents(t, st)
	if len(rows) != 101 {
		t.Fatalf("pending %d", len(rows))
	}
	for _, r := range rows {
		if r.Request != legacyGoalClose || r.LastError != "iteration close recipient lifetime unknown" || r.Attempts != 1 || r.NextAttemptAt != modkit.FormatTime(now.Add(2*time.Second)) {
			t.Fatalf("bad retry %+v", r)
		}
	}
}

func TestLegacyCloseMalformed(t *testing.T) {
	t.Parallel()
	f := newIntentFixture(t)
	bad := []string{`{`, `null`}
	for _, pair := range [][2]string{
		{"private-id", ""}, {"agent:worker", "agent:Worker"}, {"agent:worker", "agent: worker"},
		{"T-1", " T-1"}, {"T-1", " "}, {`"task_key":"T-1"`, `"task_key":"wrong","task_key":"T-1"`},
		{`"task_key":"T-1"`, `"other":"value","task_key":"T-1"`},
		{".123Z", ".1230Z"}, {".123Z", ".123+00:00"}, {"2026-09-03T12:00:00.123Z", "0001-01-01T00:00:00Z"},
		{`"task.goal"`, `"task.goal","task.answered","task.assigned"`},
		{`"to"`, `"To"`}, {`"to"`, `"to":"agent:other","to"`},
		{"{", `{"ids":[],`}, {"{", `{"ids":["m-1"],`}, {"{", `{"author":["agent:worker"],`}, {"{", `{"unknown":true,`},
		{"{", `{"if_recipient":null,`}, {"{", `{"if_recipient":{"source_seq":42},"ids":["m-1"],`},
		{"{", `{"if_recipient":{"source_seq":0},`},
		{`"iteration-end:private-id"`, `"iteration-end:private-id","note":"unrelated"`},
	} {
		bad = append(bad, strings.Replace(legacyGoalClose, pair[0], pair[1], 1))
	}
	for _, raw := range bad {
		if _, err := f.st.DB.Exec(`INSERT INTO task_mail_close_outbox(request,created_at,next_attempt_at) VALUES (?,'','')`, raw); err != nil {
			t.Fatal(err)
		}
	}
	if n := f.flush(t, f.svc); n != 0 || f.room.closeCalls() != 0 {
		t.Fatalf("ran %d, calls %d", n, f.room.closeCalls())
	}
	rows := intents(t, f.st)
	if len(rows) != len(bad) {
		t.Fatalf("pending %d", len(rows))
	}
	for i, r := range rows {
		if r.Request != bad[i] || r.Attempts != 1 || r.LastError == "" || r.LastError == "iteration close recipient lifetime unknown" {
			t.Fatalf("malformed %+v", r)
		}
	}
}

func TestLegacyCloseResolverFailure(t *testing.T) {
	t.Parallel()
	f := newIntentFixture(t)
	for _, raw := range []string{legacyGoalClose, `{"ids":["m-2"],"note":"task-comment:1"}`} {
		if _, err := f.st.DB.Exec(`INSERT INTO task_mail_close_outbox(request,created_at,next_attempt_at) VALUES (?,'','')`, raw); err != nil {
			t.Fatal(err)
		}
	}
	before := intents(t, f.st)
	evidence := tasks.LegacyCloseEvidence{Err: modkit.ErrCoreNotReady}
	f.svc.SetLegacyCloseResolver(func(_ context.Context, batch map[int64]modproto.MailCloseRequest) map[int64]tasks.LegacyCloseEvidence {
		if len(batch) != 1 || !tasks.IsLegacyIterationClose(batch[1]) {
			t.Fatalf("batch %+v", batch)
		}
		return map[int64]tasks.LegacyCloseEvidence{1: evidence}
	})
	if n := f.flush(t, f.svc); n != 0 || f.room.closeCalls() != 0 || !slices.Equal(intents(t, f.st), before) {
		t.Fatalf("unreachable registry: ran %d, rows %+v", n, intents(t, f.st))
	}
	evidence = tasks.LegacyCloseEvidence{SourceSeq: 47}
	if n := f.flush(t, f.svc); n != 1 || f.room.closeCalls() != 1 || f.room.closes[0].Note != "task-comment:1" {
		t.Fatalf("unproven sequence: ran %d, calls %+v", n, f.room.closes)
	}
	f.now = f.now.Add(2 * time.Second)
	evidence = tasks.LegacyCloseEvidence{}
	if n := f.flush(t, f.svc); n != 1 || f.room.closeCalls() != 2 || f.room.closes[1].IfRecipient == nil || f.room.closes[1].IfRecipient.SourceSeq != 0 {
		t.Fatalf("retry: ran %d, calls %+v", n, f.room.closes)
	}
}
