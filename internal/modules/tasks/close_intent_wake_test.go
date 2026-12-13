package tasksmodule

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/backup"
	"github.com/alekzonder/tariboy/internal/mail"
	"github.com/alekzonder/tariboy/internal/modevents"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/moduleapi/moduleapitest"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/store/storetest"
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
	base := openGoalStore(t)
	s := NewGoalStore(base.DB, base.Reader())
	seedAgent(t, s, "worker", goalNow.Add(-time.Hour))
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

	svc := tasks.NewService(base.DB, "customer", clock)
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
	pub := NewPublisher(base.DB, core, clock, log)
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
	clock := func() time.Time { return goalNow }
	seedAgent(t, NewGoalStore(st.DB, st.Reader()), "worker", goalNow.Add(-time.Hour))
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
	svc := tasks.NewService(st.DB, "customer", clock)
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
		if err := st.DB.QueryRow("SELECT request FROM task_mail_close_outbox").Scan(&raw); err != nil {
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
		st, m = restartAndFlushCloses(t, path, clock)
	}
	var pending int
	if err := st.DB.QueryRow("SELECT count(*) FROM task_mail_close_outbox").Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("pending %d, %v", pending, err)
	}
	got, _, err := m.Show(letter.To, letter.ID)
	if err != nil || got.CreatedAt != letter.CreatedAt || got.Data["task_key"] != "T-1" || got.Open() != replace || (!replace && got.CloseNote != "iteration-end:iter") {
		t.Fatalf("after close: %+v, %v", got, err)
	}
}

// Reopen the store and run a fresh publisher with only the intent on disk.
func restartAndFlushCloses(t *testing.T, path string, clock func() time.Time) (*store.Store, *mail.Mail) {
	t.Helper()
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	m := mail.New(st, clock, goalDirectory{st})
	core := moduleapitest.NewCore(t, st, m, moduleapitest.TasksIdentity())
	svc := tasks.NewService(st.DB, "customer", clock)
	svc.SetMailroom(core)
	pub := NewPublisher(st.DB, core, clock, slog.Default())
	pub.SetCloser(svc)
	if err := pub.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	return st, m
}
