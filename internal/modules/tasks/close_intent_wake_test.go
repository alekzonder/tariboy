package tasksmodule

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/backup"
	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/modevents"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/taskstest"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
)

// closeDownRoom is the core whose close calls cannot be reached.
type closeDownRoom struct{ tasks.Mailroom }

func (closeDownRoom) CloseMail(context.Context, modproto.MailCloseRequest) (int, error) {
	return 0, modkit.ErrCoreNotReady
}

// An iteration end whose close of the Goal letter could not reach the core
// leaves an intent; the publisher's pass that runs it wakes the Goal
// reconciler, which then sends the next Goal letter without waiting for its
// tick.
func TestCloseIntentOfAnIterationEndWakesTheGoalReconciler(t *testing.T) {
	t.Parallel()
	s, base := openGoalStore(t)
	seedAgent(t, base, "worker", goalNow.Add(-time.Hour))
	seedTask(t, s, "T-1", "agent:worker", "P0", "open", "2026-09-01T00:00:00Z")
	var mu sync.Mutex
	now := goalNow
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	messageBus := mail.New(base, clock, goalDirectory{base})
	core := goalCore(t, base, messageBus)
	r := NewReconciler(ReconcilerConfig{GoalStore: s, Agents: goalProjection(base), Mail: core, Clock: clock, Interval: time.Hour, Log: log})
	ctx := context.Background()
	if err := r.Reconcile(ctx, "", ""); err != nil {
		t.Fatal(err)
	}
	first := onlyGoalMessage(t, messageBus, "worker")

	svc := tasks.NewService(s.db, "customer", clock)
	svc.SetReader(s.read)
	svc.SetAgentSource(storetest.AgentSource(base.Reader()))
	svc.SetMailroom(closeDownRoom{core})
	seedTerminalIteration(t, base, "iter-1", "worker")
	end, ok := iterationEnd(recordFinished(t, base, "iter-1", goalNow.Add(time.Second)))
	if !ok {
		t.Fatal("invalid iteration end")
	}
	if err := svc.RecordIterationEnd(ctx, end); !tasks.MailUnreachable(err) {
		t.Fatalf("RecordIterationEnd = %v; want the unreachable close", err)
	}
	// The pass right after the iteration finds the Goal letter still open.
	r.IterationCompleted("worker", "iter-1")
	if letters := goalLetters(t, messageBus, "worker"); len(letters) != 1 {
		t.Fatalf("Goal letters before the intent ran = %d; want 1", len(letters))
	}

	mu.Lock()
	now = now.Add(2 * time.Minute) // past the delivery cooldown
	mu.Unlock()
	svc.SetMailroom(core)
	pub := NewPublisher(s.db, core, clock, log)
	pub.SetCloser(svc)
	pub.SetAfterCloses(r.Signal)
	if err := pub.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := messageBus.Show("agent:worker", first.ID); got.Open() || got.CloseNote != "iteration-end:iter-1" {
		t.Fatalf("first Goal letter = %+v; want closed by the intent", got)
	}
	select {
	case <-r.signals:
	default:
		t.Fatal("the pass that ran the close intent did not wake the Goal reconciler")
	}
	if err := r.Reconcile(ctx, "", ""); err != nil {
		t.Fatal(err)
	}
	if letters := goalLetters(t, messageBus, "worker"); len(letters) != 2 {
		t.Fatalf("Goal letters after the woken pass = %d; want 2", len(letters))
	}
}

// recordFinished appends a genuine source event before any replacement.
func recordFinished(t *testing.T, st *store.Store, id string, at time.Time) modproto.Event {
	t.Helper()
	e := finished("worker", id, "T-1", "completed")
	e.Data["prepared_at"] = store.FormatTime(at.Add(-time.Minute))
	e.Data["finished_at"] = store.FormatTime(at)
	tx, err := st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := modevents.AppendTx(tx, e.Type, e.Agent, e.Data, at); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow("SELECT last_insert_rowid()").Scan(&e.Seq); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return e
}

type lostCloseReply struct{ tasks.Mailroom }

func (r lostCloseReply) CloseMail(ctx context.Context, req modproto.MailCloseRequest) (int, error) {
	if _, err := r.Mailroom.CloseMail(ctx, req); err != nil {
		return 0, err
	}
	return 0, errors.New("lost close reply")
}

func TestIterationCloseLifetime(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"direct", "failed"} {
		for _, replace := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/replace=%t", phase, replace), func(t *testing.T) { checkIterationClose(t, phase, replace) })
		}
	}
}

func TestIterationCloseLostReply(t *testing.T) {
	t.Parallel()
	for _, replace := range []bool{false, true} {
		t.Run(fmt.Sprintf("replace=%t", replace), func(t *testing.T) { checkIterationClose(t, "lost", replace) })
	}
}

func checkIterationClose(t *testing.T, phase string, replace bool) {
	t.Helper()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "tariboyd.db")
	st := storetest.OpenAt(t, path)
	privatePath := filepath.Join(t.TempDir(), "tasks.db")
	private := taskstest.OpenAt(t, privatePath)
	clock := func() time.Time { return goalNow }
	seedAgent(t, st, "worker", goalNow.Add(-time.Hour))
	m := mail.New(st, clock, goalDirectory{st})
	core := moduleapitest.NewCore(t, st, m, moduleapitest.TasksIdentity())
	letters, err := m.Send(mail.Letter{To: "agent:worker", From: SenderGoal, Kind: KindGoal, Body: "work", Data: map[string]any{"task_key": "T-1"}})
	if err != nil || len(letters) != 1 {
		t.Fatalf("send: %v, %v", letters, err)
	}
	letter := letters[0]
	var archive bytes.Buffer
	dir := t.TempDir()
	if _, err := backup.Build(&archive, st, dir, "worker", backup.Options{}, clock); err != nil {
		t.Fatal(err)
	}
	event := recordFinished(t, st, "iter", goalNow)
	restore := func() {
		t.Helper()
		if _, err := backup.Restore(&archive, st, dir, backup.RestoreOptions{Force: true}); err != nil {
			t.Fatal(err)
		}
		if v, err := core.Agent(ctx, "worker"); err != nil || v.EventAfter != event.Seq {
			t.Fatalf("boundary %d, want %d: %v", v.EventAfter, event.Seq, err)
		}
	}
	svc := testService(private, st, clock)
	var room tasks.Mailroom = core
	switch phase {
	case "direct":
		if replace {
			restore()
		}
	case "failed":
		room = closeDownRoom{core}
	case "lost":
		room = lostCloseReply{core}
	}
	svc.SetMailroom(room)
	end, ok := iterationEnd(event)
	if !ok {
		t.Fatal("invalid event")
	}
	err = svc.RecordIterationEnd(ctx, end)
	if (err == nil) != (phase == "direct") {
		t.Fatalf("record end: %v", err)
	}
	if phase != "direct" {
		if got, _, err := m.Show(letter.To, letter.ID); err != nil || got.Open() != (phase == "failed") {
			t.Fatalf("before retry: %+v, %v", got, err)
		}
		var raw string
		if err := private.Reader().QueryRow("SELECT request FROM task_mail_close_outbox").Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var req modproto.MailCloseRequest
		if err := json.Unmarshal([]byte(raw), &req); err != nil || req.IfRecipient == nil || req.IfRecipient.SourceSeq != event.Seq {
			t.Errorf("persisted request %s, %v", raw, err)
		}
		if replace {
			restore()
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		if err := private.Close(); err != nil {
			t.Fatal(err)
		}
		private = taskstest.OpenAt(t, privatePath)
		m = restartAndFlushCloses(t, path, private, clock)
	}
	var pending int
	if err := private.Reader().QueryRow("SELECT count(*) FROM task_mail_close_outbox").Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("pending %d, %v", pending, err)
	}
	got, _, err := m.Show(letter.To, letter.ID)
	if err != nil || got.CreatedAt != letter.CreatedAt || got.Data["task_key"] != "T-1" || got.Open() != replace || (!replace && got.CloseNote != "iteration-end:iter") {
		t.Fatalf("after close: %+v, %v", got, err)
	}
}

// Reopen the store and run a fresh publisher with only the intent on disk.
func restartAndFlushCloses(t *testing.T, path string, private *taskstest.Store, clock func() time.Time) *mail.Mail {
	t.Helper()
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	m := mail.New(st, clock, goalDirectory{st})
	core := moduleapitest.NewCore(t, st, m, moduleapitest.TasksIdentity())
	svc := testService(private, st, clock)
	svc.SetMailroom(core)
	pub := NewPublisher(private.DB, core, clock, slog.Default())
	pub.SetCloser(svc)
	if err := pub.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	return m
}

// Sequential because each private fixture isolates the process environment.
// Ending the interrupt subtest stops the runtime, closes both databases and
// releases the SDK lock before a new owner opens the same installation.
func TestQuestionCloseRestart(t *testing.T) {
	for _, path := range []string{"eager", "in-flight"} {
		for _, fault := range []string{"lost reply", "before delete"} {
			t.Run(path+"/"+fault, func(t *testing.T) {
				cfg := startupConfig(t)
				cfg.CustomerLogin = "customer"
				file, dir := filepath.Join(t.TempDir(), "core.db"), privateDatabaseDir(t)
				var request, first string
				if !t.Run("interrupt", func(t *testing.T) {
					h := newPrivateFixtureAt(t, storetest.OpenAt(t, file), dir)
					request, first = h.interruptQuestion(cfg, path, fault)
				}) || request == "" {
					return
				}
				core, err := store.Open(file)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { core.Close() })
				h := newPrivateFixtureAt(t, core, dir)
				h.retryQuestion(cfg, request, first)
			})
		}
	}
}

// Intercept only the first close reply, after the authenticated handler has
// committed. The SDK still has to decode the actual socket response.
func (h *privateFixture) questionRuntime(cfg RuntimeConfig, fault string, closed int) (*Runtime, <-chan string) {
	t := h.t
	t.Helper()
	calls := make(chan string, 1)
	var seen atomic.Bool
	env := h.recoveryCore(func(api http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Path != modproto.APIPrefix+"mail/close" {
				api.ServeHTTP(w, req)
				return
			}
			if h.db.writer.Stats().InUse != 0 || h.db.reader.Stats().InUse != 0 || h.core.DB.Stats().InUse != 0 {
				t.Error("SQL held during question close")
			}
			var raw bytes.Buffer
			req.Body = io.NopCloser(io.TeeReader(req.Body, &raw))
			rec := httptest.NewRecorder()
			api.ServeHTTP(rec, req)
			select {
			case calls <- strings.TrimSpace(raw.String()):
			default:
				t.Error("unexpected second close in one pass")
			}
			want := fmt.Sprintf(`{"ok":true,"result":{"closed":%d}}`, closed)
			if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != want {
				t.Errorf("close reply: %d %s, want 200 %s", rec.Code, rec.Body.String(), want)
			}
			if !seen.Swap(true) {
				switch fault {
				case "lost reply":
					panic(http.ErrAbortHandler)
				case "malformed":
					_, _ = io.WriteString(w, `{"ok":true,"result":{}}`)
					return
				}
			}
			_, _ = w.Write(rec.Body.Bytes())
		})
	}, nil)
	r, _, _ := h.startMailRuntime(cfg, modkit.NewClient(env.Socket, env.Token))
	return r, calls
}

// Dismiss after the publisher has read the pending notification but before
// the core has stored a letter. Only the notification ID is known yet.
type questionInFlight struct {
	tasks.Mailroom
	dismiss func()
}

func (m questionInFlight) SendMail(ctx context.Context, req modproto.MailSendRequest) (modproto.MailSendResponse, error) {
	if req.Kind == kindTaskQuestion {
		m.dismiss()
	}
	return m.Mailroom.SendMail(ctx, req)
}

func askQuestion(t *testing.T, r *Runtime, body string) string {
	t.Helper()
	if _, err := r.service.AddComment(t.Context(), tasks.AgentActor("worker"), "T-2",
		tasks.AddCommentInput{Body: "@user:customer " + body}); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := r.cfg.Read.QueryRow(`SELECT notification_id FROM task_notification_outbox
		WHERE message_type='task.question' AND published_at=''`).Scan(&id); err != nil || !strings.HasPrefix(id, "tn-") {
		t.Fatalf("question notification %q: %v", id, err)
	}
	return id
}

const questionIntents = "SELECT id||':'||request FROM task_mail_close_outbox ORDER BY id"
const questionLetters = `SELECT idempotency_key||':'||close_note||':'||(answered_at='' AND dead_at='')
	FROM mail WHERE kind='task.question' ORDER BY seq`

func (h *privateFixture) interruptQuestion(cfg RuntimeConfig, path, fault string) (string, string) {
	t := h.t
	h.privateExec("INSERT INTO installation VALUES(1,'id')")
	h.goalAt(9)
	seedTask(t, h.db.goals, "T-1", "agent:worker", "P0", "open", modkit.FormatTime(goalNow))
	seedTask(t, h.db.goals, "T-2", "agent:worker", "P2", "open", modkit.FormatTime(goalNow))
	r, calls := h.questionRuntime(cfg, fault, 1)
	first := askQuestion(t, r, "first?")
	dismiss := func() {
		t.Helper()
		res, err := r.service.DismissWaits(t.Context(), tasks.CustomerActor("customer"), "T-2")
		if err != nil || len(res.ResolvedWaits) != 1 {
			t.Fatalf("dismissed %d waits: %v", len(res.ResolvedWaits), err)
		}
	}
	if fault == "before delete" {
		// Interrupt the local acknowledgement after a valid confirmation.
		// The temporary trigger disappears when the writer closes.
		h.privateExec(`CREATE TEMP TABLE confirmed(id INTEGER);
			CREATE TEMP TRIGGER interrupt_close BEFORE DELETE ON task_mail_close_outbox
			BEGIN
				INSERT INTO confirmed VALUES(OLD.id);
				SELECT RAISE(FAIL,'interrupted delete');
			END`)
	}
	if path == "in-flight" {
		r.publisher.mail = questionInFlight{r.publisher.mail, dismiss}
	}
	err := r.publisher.Flush(t.Context())
	wantErr := path == "in-flight" && fault == "before delete"
	if (err != nil) != wantErr || (wantErr && !strings.Contains(err.Error(), "interrupted delete")) {
		t.Fatalf("notification pass: %v", err)
	}
	want := fmt.Sprintf(`{"kinds":["task.question"],"to":"user:customer","data":{"notification_id":%q,"task_key":"T-2"},"note":"task-wait-dismissed"}`, first)
	if path == "eager" {
		dismiss()
		var id string
		if err := h.db.reader.QueryRow("SELECT published_message FROM task_notification_outbox WHERE notification_id=?", first).Scan(&id); err != nil || id == "" {
			t.Fatalf("published question %q: %v", id, err)
		}
		want = fmt.Sprintf(`{"ids":[%q],"kinds":["task.question"],"to":"user:customer","note":"task-wait-dismissed"}`, id)
	}
	if fault == "before delete" {
		checkSchemaRows(t, h.db.writer, "SELECT id FROM confirmed", "1")
	}
	if got := awaitRecovery(t, calls); got != want {
		t.Fatalf("close request %s, want %s", got, want)
	}
	checkSchemaRows(t, h.db.reader, questionIntents, "1:"+want)
	checkSchemaRows(t, h.core.Reader(), questionLetters, first+":task-wait-dismissed:0")
	return want, first
}

func (h *privateFixture) retryQuestion(cfg RuntimeConfig, request, first string) {
	t := h.t
	ctx := t.Context()
	r, calls := h.questionRuntime(cfg, "malformed", 0)
	checkSchemaRows(t, h.db.reader, questionIntents, "1:"+request)
	second := askQuestion(t, r, "second?")
	// Leave another, later intent in the same outbox. Make only the first
	// due on demand, without waiting for the worker's retry timer.
	const other = `{"ids":["other"],"kinds":["task.question"],"to":"user:customer","note":"task-wait-dismissed"}`
	h.privateExec(`INSERT INTO task_mail_close_outbox(request,created_at,next_attempt_at)
		SELECT ?,created_at,'9999-01-01T00:00:00.000000000Z' FROM task_mail_close_outbox`, other)
	if err := r.goal.Reconcile(ctx, "", ""); err != nil && !errors.Is(err, modkit.ErrCoreNotReady) {
		t.Fatal(err)
	}
	checkSchemaRows(t, h.core.Reader(), recoveryLetters)
	retry := func() {
		t.Helper()
		h.privateExec("UPDATE task_mail_close_outbox SET next_attempt_at=created_at WHERE id=1")
		if err := r.publisher.Flush(ctx); err != nil {
			t.Fatal(err)
		}
		if got := awaitRecovery(t, calls); got != request {
			t.Fatalf("retry: %s, want %s", got, request)
		}
		checkSchemaRows(t, h.core.Reader(), questionLetters, first+":task-wait-dismissed:0", second+"::1")
	}
	retry() // Missing closed count.
	checkSchemaRows(t, h.db.reader, questionIntents, "1:"+request, "2:"+other)
	checkSchemaRows(t, h.db.reader, "SELECT attempts FROM task_mail_close_outbox WHERE id=1 AND last_error<>''", "1")
	// Discard the startup wake. The next one must come from the retry.
	select {
	case <-r.goal.signals:
	default:
	}
	retry() // Explicit zero.
	checkSchemaRows(t, h.db.reader, questionIntents, "2:"+other)
	select {
	case <-r.goal.signals:
	default:
		t.Fatal("confirmed close retry did not wake the Goal reconciler")
	}
	if err := r.goal.Reconcile(ctx, "", ""); err != nil {
		t.Fatal(err)
	}
	checkSchemaRows(t, h.core.Reader(), recoveryLetters, "task-goal:worker:T-1:1:")
}
