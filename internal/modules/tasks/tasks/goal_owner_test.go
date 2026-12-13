package tasks

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/alekzonder/tariboy/internal/modproto"
)

// The local workflow fixture isolates the epoch check. Socket tests exercise
// real owner rows and the authenticated agent projection.
func selectionOwnerCheck(ctx context.Context, tx *sql.Tx, v modproto.AgentView) (uint64, error) {
	var generation GoalGeneration
	if err := tx.QueryRowContext(ctx, "SELECT generation FROM goal_owner_epoch WHERE singleton=1").Scan(&generation); err != nil {
		return 0, err
	}
	if captured := CapturedGoalGeneration(ctx); captured == nil || *captured != generation {
		return 0, errors.New("changed epoch")
	}
	return v.GoalConfigRevision, nil
}

func TestGoalOwnerAvailability(t *testing.T) {
	t.Parallel()
	svc, _ := selectionFixture(t, false)
	ctx := t.Context()
	actor := operatorOf(svc)
	setLocalGoalKey(t, svc, "dev-1", "busy")
	setLocalGoalKey(t, svc, "dev-2", "busy")
	task := mustCreateDev(t, svc, actor, "wait")
	setLocalGoalKey(t, svc, "dev-1", "")
	snap, err := svc.engine.snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	setLocalGoalKey(t, svc, "dev-1", "busy")
	setLocalGoalKey(t, svc, "dev-2", "")
	if _, err := svc.db.Exec("UPDATE goal_owner_epoch SET generation=generation+1"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.dispatchTask(ctx, snap, task.ID, nil); err == nil {
		t.Fatal("old generation selected a holder")
	}
	snap, err = svc.engine.snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	setLocalGoalKey(t, svc, "dev-1", "")
	setLocalGoalKey(t, svc, "dev-2", "busy")
	name, err := svc.dispatchTask(ctx, snap, task.ID, nil)
	if err != nil || name != "dev-1" {
		t.Fatalf("stale dispatch chose %q, err=%v", name, err)
	}
}

type ownerCloseRoom struct {
	Mailroom
	close func() error
}

func (r ownerCloseRoom) CloseMail(context.Context, modproto.MailCloseRequest) (int, error) {
	return 0, r.close()
}

func TestGoalOwnerWorkflowVisibility(t *testing.T) {
	t.Parallel()
	svc, _ := selectionFixture(t, false)
	ctx := t.Context()
	stale := errors.New("old view")
	svc.poolRefs.ownerRevision = func(ctx context.Context, tx *sql.Tx, v modproto.AgentView) (uint64, error) {
		if v.Name == "dev-2" {
			return 0, stale
		}
		return v.GoalConfigRevision, nil
	}
	if _, err := svc.engine.snapshot(ctx); !errors.Is(err, stale) {
		t.Fatalf("workflow accepted invalid owner: %v", err)
	}
	if _, err := svc.core.snapshot(ctx); err != nil {
		t.Fatalf("ordinary visibility: %v", err)
	}
}

func TestGoalOwnerManualSelection(t *testing.T) {
	t.Parallel()
	svc, _ := selectionFixture(t, false)
	ctx, actor := t.Context(), operatorOf(svc)
	task := mustCreateDev(t, svc, actor, "manual")
	snap, err := svc.engine.snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	setLocalGoalKey(t, svc, "dev-2", "busy")
	refuseStaleSelection(t, svc, task, func() error {
		_, err := svc.reassignWorkflow(ctx, actor, task.Key, "dev-2", snap)
		if !errors.Is(err, errWorkflowGoalChanged) || svc.db.Stats().InUse != 0 {
			t.Fatalf("expected a safe retry, got %v", err)
		}
		return err
	})
	got, err := svc.ReassignWorkflow(ctx, actor, task.Key, "dev-2")
	if err != nil || got.Assignee != "agent:dev-2" {
		t.Fatalf("manual handoff assignee=%q err=%v", got.Assignee, err)
	}
}

func TestGoalOwnerNoticeFailure(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"capture", "check", "cancellation", "replacement", "pending-toggle"} {
		for _, fail := range []bool{false, true} {
			name := phase
			if fail {
				name += "/remote-failure"
			}
			t.Run(name, func(t *testing.T) {
				svc, _ := selectionFixture(t, false)
				task := mustCreateDev(t, svc, operatorOf(svc), "test")
				end := iterationEnd("dev-1", task.Key)
				end.Recipient.GoalConfigRevision = 1
				remote := errors.New("remote failure")
				local := errors.New("local owner read failure")
				if phase == "capture" {
					if _, err := svc.db.Exec("DELETE FROM goal_owner_epoch"); err != nil {
						t.Fatal(err)
					}
					local = sql.ErrNoRows
				}
				if phase == "cancellation" {
					local = context.Canceled
				}
				closed := false
				svc.SetMailroom(ownerCloseRoom{close: func() error {
					closed = true
					if svc.db.Stats().InUse != 0 {
						t.Fatal("writer held while closing")
					}
					switch phase {
					case "check", "cancellation":
						svc.poolRefs.ownerRevision = func(context.Context, *sql.Tx, modproto.AgentView) (uint64, error) { return 0, local }
					case "replacement":
						svc.poolRefs.ownerRevision = func(context.Context, *sql.Tx, modproto.AgentView) (uint64, error) { return 0, ErrGoalLifetimeChanged }
					case "pending-toggle":
						svc.poolRefs.ownerRevision = func(context.Context, *sql.Tx, modproto.AgentView) (uint64, error) { return 0, nil }
					}
					if fail {
						return remote
					}
					return nil
				}})
				err := svc.RecordIterationEnd(t.Context(), end)
				operational := phase != "replacement" && phase != "pending-toggle"
				if !closed || errors.Is(err, remote) != fail || errors.Is(err, local) != operational || (!fail && !operational && err != nil) {
					t.Fatalf("closed=%v err=%v", closed, err)
				}
				pending := countRows(t, svc, `SELECT COUNT(*) FROM task_notification_outbox WHERE channel='agent:dev-1' AND message_type='task.assigned' AND published_at=''`)
				intents := countRows(t, svc, `SELECT COUNT(*) FROM task_mail_close_outbox`)
				if (pending == 1) != (phase != "pending-toggle") || (intents == 1) != fail || visitCounters(t, svc, task)[0] != 1 {
					t.Errorf("pending=%d intents=%d counters=%v", pending, intents, visitCounters(t, svc, task))
				}
				if fail {
					var seq int64
					if err := svc.db.QueryRow("SELECT json_extract(request, '$.if_recipient.source_seq') FROM task_mail_close_outbox").Scan(&seq); err != nil || seq != end.SourceSeq {
						t.Fatalf("intent sequence %d err=%v", seq, err)
					}
				}
			})
		}
	}
}

func TestGoalOwnerNoticeSQLFailure(t *testing.T) {
	t.Parallel()
	svc, _ := selectionFixture(t, false)
	task := mustCreateDev(t, svc, operatorOf(svc), "test")
	end := iterationEnd("dev-1", task.Key)
	if _, err := svc.db.Exec(`CREATE TRIGGER reject_notice BEFORE UPDATE OF published_at ON task_notification_outbox BEGIN SELECT RAISE(ABORT,'cannot suppress notice'); END`); err != nil {
		t.Fatal(err)
	}
	remote := errors.New("remote failure")
	svc.SetMailroom(ownerCloseRoom{close: func() error { return remote }})
	err := svc.RecordIterationEnd(t.Context(), end)
	if !errors.Is(err, remote) || IterationCloseDeferred(err) || countRows(t, svc, "SELECT count(*) FROM task_mail_close_outbox") != 1 || visitCounters(t, svc, task)[0] != 1 {
		t.Fatalf("failed to preserve intent and idle count on suppression failure: %v", err)
	}
}

func TestGoalOwnerNoticeOutboxSignal(t *testing.T) {
	t.Parallel()
	svc, _ := selectionFixture(t, false)
	task := mustCreateDev(t, svc, operatorOf(svc), "test")
	end := iterationEnd("dev-1", task.Key)
	remote := errors.New("remote failure")
	svc.SetMailroom(ownerCloseRoom{close: func() error { return remote }})
	signals := 0
	svc.SetOutboxSignal(func() {
		signals++
		if pending := countRows(t, svc, `SELECT COUNT(*) FROM task_notification_outbox WHERE channel='agent:dev-1' AND message_type='task.assigned' AND published_at=''`); pending != 0 {
			t.Errorf("unpublished notices at signal = %d", pending)
		}
	})
	if err := svc.RecordIterationEnd(t.Context(), end); !IterationCloseDeferred(err) || signals != 1 {
		t.Fatalf("signals=%d err=%v", signals, err)
	}
}

func TestGoalOwnerNoticeRepeatedFailure(t *testing.T) {
	t.Parallel()
	svc, _ := selectionFixture(t, false)
	task := mustCreateDev(t, svc, operatorOf(svc), "test")
	end := iterationEnd("dev-1", task.Key)
	local, remote := errors.New("read error"), errors.New("remote failure")
	svc.poolRefs.ownerRevision = func(context.Context, *sql.Tx, modproto.AgentView) (uint64, error) { return 0, local }
	svc.SetMailroom(ownerCloseRoom{close: func() error { return remote }})
	for range 3 {
		if err := svc.RecordIterationEnd(t.Context(), end); !errors.Is(err, remote) || !errors.Is(err, local) {
			t.Fatal(err)
		}
	}
	if n := countRows(t, svc, "SELECT count(*) FROM task_mail_close_outbox"); n != 1 || visitCounters(t, svc, task)[0] != 1 {
		t.Fatalf("replayed close intents=%d counters=%v", n, visitCounters(t, svc, task))
	}
}
