package scripts

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/testutil"
)

func discardLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// unreachableErr is a real transport failure of the module API client.
func unreachableErr(t *testing.T) error {
	t.Helper()
	_, err := modkit.NewClient(filepath.Join(t.TempDir(), "missing.sock"), "token").SendMail(context.Background(), modproto.MailSendRequest{})
	if !modkit.IsUnreachable(err) {
		t.Fatalf("err = %v, want an unreachable core", err)
	}
	return err
}

func resultFixture(t *testing.T, now time.Time) (*Store, string) {
	t.Helper()
	st := newContractStore(t, now)
	_, run, err := st.CreateOnce("alice", CreateOnce{Name: "check", Description: "check repo", Command: "make check"})
	if err != nil {
		t.Fatal(err)
	}
	if claimed, err := st.ClaimRun("alice", run.ID, now.Format(time.RFC3339), "/tmp/check.log"); err != nil || !claimed {
		t.Fatalf("claim=%v err=%v", claimed, err)
	}
	exit := 2
	if _, err := st.CompleteRun("alice", run.ID, Completion{Status: RunFailed, ExitCode: &exit, FinishedAt: now.Format(time.RFC3339), LogPath: "/tmp/check.log"}); err != nil {
		t.Fatal(err)
	}
	return st, run.ID
}

type outboxState struct {
	attempts                                       int
	publishedAt, nextAttempt, lastError, messageID string
}

func outboxOf(t *testing.T, st *Store, runID string) outboxState {
	t.Helper()
	var o outboxState
	if err := st.db.QueryRow(`SELECT attempts,published_at,next_attempt_at,last_error,message_id FROM script_result_outbox WHERE run_id=?`, runID).
		Scan(&o.attempts, &o.publishedAt, &o.nextAttempt, &o.lastError, &o.messageID); err != nil {
		t.Fatal(err)
	}
	return o
}

func TestPublisherFlushPublishesScriptResultWithRunIdempotency(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 8, 20, 8, 0, 0, 0, time.UTC)
	st, runID := resultFixture(t, now)
	core := newFakeCore()
	publisher := NewPublisher(st, core, func() time.Time { return now }, discardLog())
	if err := publisher.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	sent := core.mail()
	if len(sent) != 1 {
		t.Fatalf("messages=%d want 1", len(sent))
	}
	message := sent[0]
	if message.IdempotencyKey != "script-result:"+runID || message.To != "agent:alice" || message.From != SenderScripts || message.Kind != "script.result" || message.Notice || message.Instant {
		t.Fatalf("message=%#v", message)
	}
	if message.Data["run_id"] != runID || message.Data["exit_code"] != float64(2) || message.Data["log_path"] != "/tmp/check.log" {
		t.Fatalf("message data=%#v", message.Data)
	}
	if message.Text == "" || message.Text == "make check" {
		t.Fatalf("unsafe/empty message text=%q", message.Text)
	}
	// The subject and text are byte-identical to the daemon's letter.
	if want := "Script check failed"; message.Subject != want {
		t.Fatalf("subject=%q want %q", message.Subject, want)
	}
	if want := `Script "check" run ` + runID + ` finished failed with exit code 2. Log path: /tmp/check.log`; message.Text != want {
		t.Fatalf("text=%q want %q", message.Text, want)
	}
	o := outboxOf(t, st, runID)
	if o.publishedAt == "" || o.messageID == "" || o.attempts != 1 {
		t.Fatalf("published=%q message=%q attempts=%d", o.publishedAt, o.messageID, o.attempts)
	}
}

func TestPublisherTextWithoutExitCode(t *testing.T) {
	t.Parallel()
	data := map[string]any{"name": "n", "status": RunInterrupted, "run_id": "r", "log_path": "/l"}
	if got, want := resultText(data), `Script "n" run r finished interrupted. Log path: /l`; got != want {
		t.Fatalf("text=%q want %q", got, want)
	}
}

func TestPublisherLeavesFailedRowPendingUntilBackoff(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 8, 20, 8, 0, 0, 0, time.UTC)
	st, runID := resultFixture(t, now)
	core := newFakeCore()
	core.failMail(&modkit.CoreError{Status: 500, Code: "internal", Msg: "mail unavailable"})
	publisher := NewPublisher(st, core, func() time.Time { return now }, discardLog())
	if err := publisher.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	o := outboxOf(t, st, runID)
	if o.attempts != 1 || o.publishedAt != "" || o.nextAttempt <= modkit.FormatTime(now) || o.lastError == "" {
		t.Fatalf("attempts=%d published=%q next=%q error=%q", o.attempts, o.publishedAt, o.nextAttempt, o.lastError)
	}
	if err := publisher.Flush(context.Background()); err != nil || len(core.mail()) != 1 {
		t.Fatalf("retry before backoff messages=%d err=%v", len(core.mail()), err)
	}
	now = now.Add(3 * time.Second)
	if err := publisher.Flush(context.Background()); err != nil || len(core.mail()) != 2 {
		t.Fatalf("retry after backoff messages=%d err=%v", len(core.mail()), err)
	}
}

func TestPublisherRetryUsesStableIdempotencyKey(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 8, 20, 8, 0, 0, 0, time.UTC)
	st, _ := resultFixture(t, now)
	core := newFakeCore()
	core.failMail(&modkit.CoreError{Status: 500, Code: "internal", Msg: "mail unavailable"})
	publisher := NewPublisher(st, core, func() time.Time { return now }, discardLog())
	if err := publisher.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	now = now.Add(3 * time.Second)
	if err := publisher.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	sent := core.mail()
	if len(sent) != 2 || sent[0].IdempotencyKey != sent[1].IdempotencyKey {
		t.Fatalf("idempotency keys=%#v", sent)
	}
}

func TestPublisherPublishesAfterDefinitionRemoval(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 8, 20, 8, 0, 0, 0, time.UTC)
	st, runID := resultFixture(t, now)
	var scriptID string
	if err := st.db.QueryRow(`SELECT script_id FROM script_result_outbox WHERE run_id=?`, runID).Scan(&scriptID); err != nil {
		t.Fatal(err)
	}
	if err := st.RemoveDefinition("alice", scriptID); err != nil {
		t.Fatal(err)
	}
	core := newFakeCore()
	publisher := NewPublisher(st, core, func() time.Time { return now }, discardLog())
	if err := publisher.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if sent := core.mail(); len(sent) != 1 || sent[0].Data["run_id"] != runID {
		t.Fatalf("messages after definition removal=%#v", sent)
	}
}

// A row becomes due exactly at next_attempt_at, compared by time within the
// same second: 10ns is before an 11ns attempt.
func TestPublisherDueComparesSameSecondByTime(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 8, 20, 8, 0, 0, 0, time.UTC)
	st, runID := resultFixture(t, base)
	if _, err := st.db.Exec(`UPDATE script_result_outbox SET next_attempt_at=? WHERE run_id=?`, modkit.FormatTime(base.Add(11)), runID); err != nil {
		t.Fatal(err)
	}
	now := base.Add(10)
	core := newFakeCore()
	publisher := NewPublisher(st, core, func() time.Time { return now }, discardLog())
	if err := publisher.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(core.mail()) != 0 {
		t.Fatalf("published %d messages before next_attempt_at", len(core.mail()))
	}
	now = base.Add(11)
	if err := publisher.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(core.mail()) != 1 {
		t.Fatalf("messages at next_attempt_at = %d, want 1", len(core.mail()))
	}
	if o := outboxOf(t, st, runID); o.publishedAt != modkit.FormatTime(now) {
		t.Fatalf("published_at = %q, want %q", o.publishedAt, modkit.FormatTime(now))
	}
}

// A failed publish schedules the retry in the stored format.
func TestPublisherBackoffIsCanonical(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 8, 20, 8, 0, 0, 0, time.UTC)
	st, runID := resultFixture(t, now)
	core := newFakeCore()
	core.failMail(&modkit.CoreError{Status: 500, Code: "internal", Msg: "mail unavailable"})
	publisher := NewPublisher(st, core, func() time.Time { return now }, discardLog())
	if err := publisher.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if want := modkit.FormatTime(now.Add(2 * time.Second)); outboxOf(t, st, runID).nextAttempt != want {
		t.Fatalf("next_attempt_at = %q, want %q", outboxOf(t, st, runID).nextAttempt, want)
	}
}

// An unreachable core is no attempt: the row stays due, with no error and no
// back-off, and is sent once the core answers. A published row is never sent
// again.
func TestPublisherUnreachableCoreIsARetryNotAnAttempt(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 8, 20, 8, 0, 0, 0, time.UTC)
	st, runID := resultFixture(t, now)
	core := newFakeCore()
	down := unreachableErr(t)
	core.failMail(down, down)
	publisher := NewPublisher(st, core, func() time.Time { return now }, discardLog())
	for range 2 {
		if err := publisher.Flush(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	o := outboxOf(t, st, runID)
	if o.attempts != 0 || o.lastError != "" || o.publishedAt != "" || o.nextAttempt != modkit.FormatTime(now) {
		t.Fatalf("after unreachable core: %#v", o)
	}
	for range 3 {
		if err := publisher.Flush(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if sent := core.mail(); len(sent) != 3 {
		t.Fatalf("send attempts = %d, want 2 unreachable and 1 delivered", len(sent))
	}
	if o := outboxOf(t, st, runID); o.attempts != 1 || o.publishedAt == "" {
		t.Fatalf("after delivery: %#v", o)
	}
}

// A full inbox stores the letter dead, which the daemon's mail service
// reported as a sent letter: the row is published, not retried.
func TestPublisherInboxFullIsPublished(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 8, 20, 8, 0, 0, 0, time.UTC)
	st, runID := resultFixture(t, now)
	core := newFakeCore()
	core.failMail(&modkit.CoreError{Status: 409, Code: "inbox_full", Msg: "the inbox of agent:alice is full; the letter is stored dead"})
	publisher := NewPublisher(st, core, func() time.Time { return now }, discardLog())
	if err := publisher.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if o := outboxOf(t, st, runID); o.attempts != 1 || o.publishedAt == "" || o.lastError != "" {
		t.Fatalf("after inbox_full: %#v", o)
	}
}

// An unknown recipient is an error like any other: counted and backed off.
func TestPublisherUnknownRecipientBacksOff(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 8, 20, 8, 0, 0, 0, time.UTC)
	st, runID := resultFixture(t, now)
	core := newFakeCore()
	core.failMail(&modkit.CoreError{Status: 400, Code: "unknown_recipient", Msg: `unknown recipient "agent:alice"`})
	publisher := NewPublisher(st, core, func() time.Time { return now }, discardLog())
	if err := publisher.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if o := outboxOf(t, st, runID); o.attempts != 1 || o.publishedAt != "" || o.lastError == "" || o.nextAttempt != modkit.FormatTime(now.Add(2*time.Second)) {
		t.Fatalf("after unknown recipient: %#v", o)
	}
}

func TestPublisherRunSendsOnWake(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 8, 20, 8, 0, 0, 0, time.UTC)
	st := newContractStore(t, now)
	core := newFakeCore()
	publisher := NewPublisher(st, core, func() time.Time { return now }, discardLog())
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { publisher.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	_, run, err := st.CreateOnce("alice", CreateOnce{Name: "n", Description: "d", Command: "true"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CancelRun("alice", run.ID, now.Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	publisher.Wake()
	if !testutil.WaitFor(3*time.Second, func() bool { return len(core.mail()) == 1 }) {
		t.Fatalf("letters = %d, want 1", len(core.mail()))
	}
}
