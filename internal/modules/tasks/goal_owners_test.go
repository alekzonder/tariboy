package tasksmodule

import (
	"context"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
)

const oldGoalID = "0123456789abcdef0123456789abcdef"
const newGoalID = "1123456789abcdef0123456789abcdef"

func ownerFixture(t *testing.T) (*GoalStore, modproto.AgentView) {
	t.Helper()
	db := openTestDatabase(t, privateDatabaseDir(t))
	s := db.goals
	v := modproto.AgentView{Name: "worker", Incarnation: oldGoalID, EventAfter: 4, GoalConfigRevision: 7, Enabled: true, GoalEnabled: true, GoalDeliveryCooldownS: 1}
	execGoalSQL(t, s, `INSERT INTO goal_owners(agent,incarnation,event_after,applied_revision) VALUES ('worker','`+oldGoalID+`',4,7)`)
	seedTask(t, s, "T-1", "agent:worker", "P2", "open", modkit.FormatTime(goalNow))
	return s, v
}

var replacementKeys = []string{"absent", "", "T-new"}

func replacementDelivery(key string) string {
	if key == "T-new" {
		return modkit.FormatTime(goalNow.Add(-time.Hour))
	}
	return ""
}

// Model the commit of a same-name replacement while an operation is delayed.
func replaceDuringGoal(t *testing.T, s *GoalStore, id, key string) {
	t.Helper()
	if s.db.Stats().InUse != 0 || s.read.Stats().InUse != 0 {
		t.Fatal("Tasks connection held over external work")
	}
	ctx := t.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "UPDATE goal_owner_epoch SET generation=generation+1"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, "UPDATE goal_owners SET incarnation=? WHERE agent='worker'", id); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM task_agent_goals WHERE agent='worker'"); err != nil {
		t.Fatal(err)
	}
	if key != "absent" {
		if _, err := tx.ExecContext(ctx, "INSERT INTO task_agent_goals VALUES ('worker',?,?)", key, replacementDelivery(key)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func checkReplacementGoal(t *testing.T, s *GoalStore, key string) {
	t.Helper()
	state, found, err := readGoalState(t.Context(), s.read, modproto.AgentView{Name: "worker"})
	if err != nil || found != (key != "absent") || found && (state.CurrentTaskKey != key || state.LastDeliveryAt != replacementDelivery(key)) {
		t.Fatalf("replacement %q changed to %+v found=%v err=%v", key, state, found, err)
	}
}

func TestGoalOwnerDelayedWrite(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"absent", "", "T-1"} {
		t.Run("key "+key, func(t *testing.T) {
			s, v := ownerFixture(t)
			ctx := t.Context()
			replaceDuringGoal(t, s, newGoalID, key)
			worker := &ProjectionWorker{}
			s.SetProjectionSink(worker)
			stale := func(err error) {
				t.Helper()
				if err == nil {
					t.Error("accepted a superseded owner")
				}
			}
			_, err := s.Check(ctx, v, "T-1", goalNow)
			stale(err)
			_, _, err = s.Preview(ctx, v, goalNow)
			stale(err)
			_, _, err = s.Candidate(ctx, v, "T-1", goalNow)
			stale(err)
			_, err = s.GoalDeliveryAllowed(ctx, &ownerRoom{}, v, goalNow)
			stale(err)
			stale(s.EnsureGoalState(ctx, v))
			_, err = s.Set(ctx, v, "T-1", goalNow)
			stale(err)
			_, err = s.ReconcileAgent(ctx, v, goalNow)
			stale(err)
			_, _, err = s.Current(ctx, v, goalNow)
			stale(err)
			stale(s.Reset(ctx, v))
			stale(s.MarkGoalDelivered(ctx, v, goalNow))
			if len(worker.pending) != 0 {
				t.Error("stale writes queued repair")
			}
			checkReplacementGoal(t, s, key)
		})
	}
}

func TestGoalOwnerProjection(t *testing.T) {
	t.Parallel()
	for _, key := range replacementKeys {
		for _, all := range []bool{false, true} {
			for _, id := range []string{oldGoalID, newGoalID} {
				s, v := ownerFixture(t)
				core := newProjectionCore()
				core.views[v.Name], core.list = v, []modproto.AgentView{v}
				w := ProjectionWorker{Store: s, Agents: core, Project: core.Project, BeforeSync: func(context.Context) error {
					replaceDuringGoal(t, s, id, key)
					return nil
				}}
				var err error
				if all {
					err = w.SyncAll(t.Context())
				} else {
					err = w.Sync(t.Context(), v.Name)
				}
				if err == nil || core.writes != 0 {
					t.Errorf("all=%v id=%s writes=%d err=%v", all, id, core.writes, err)
				}
				checkReplacementGoal(t, s, key)
			}
		}
	}
}

type ownerRoom struct {
	tasks.Mailroom
	sent func()
	read func()
}

func (m *ownerRoom) Letters(context.Context, modproto.MailLettersQuery) ([]modproto.Letter, error) {
	if m.read != nil {
		m.read()
		m.read = nil
	}
	return nil, nil
}
func (m *ownerRoom) SendMail(_ context.Context, req modproto.MailSendRequest) (modproto.MailSendResponse, error) {
	m.sent()
	return modproto.MailSendResponse{Letters: []modproto.Letter{{ID: "sent", From: req.From, To: req.To, Kind: req.Kind}}}, nil
}

func TestGoalOwnerAfterSend(t *testing.T) {
	t.Parallel()
	for _, key := range replacementKeys {
		for _, retry := range []bool{true, false} {
			s, v := ownerFixture(t)
			c := configProjection{views: map[string]modproto.AgentView{v.Name: v}}
			room := &ownerRoom{}
			r := NewReconciler(ReconcilerConfig{Agents: c, GoalStore: s, Mail: room, Clock: func() time.Time { return goalNow }})
			repair := &ProjectionWorker{}
			s.SetProjectionSink(repair)
			audited, sent := false, false
			r.auditRedelivery = func(context.Context, string, modproto.RedeliveryAuditRequest) error { audited = true; return nil }
			id := newGoalID
			if retry {
				id = oldGoalID
			}
			room.sent = func() { sent = true; replaceDuringGoal(t, s, id, key) }
			work, err := r.Prepare(t.Context(), v.Name, "")
			if err != nil {
				t.Fatal(err)
			}
			if retry {
				work.recent = []modproto.IterationView{{ID: "failed", Status: "timeout", EndedAt: modkit.FormatTime(goalNow.Add(-time.Hour))}}
			}
			if err := r.Complete(t.Context(), work); err == nil || !sent || audited || repair.pending[v.Name] != 1 {
				t.Errorf("retry=%v sent=%v audit=%v repairs=%v err=%v", retry, sent, audited, repair.pending, err)
			}
			checkReplacementGoal(t, s, key)
		}
	}
}

func TestGoalOwnerReadOnly(t *testing.T) {
	t.Parallel()
	s, v := ownerFixture(t)
	v.CurrentGoalTaskKey = "PROJECTED"
	p := Preparer{Goals: s}
	req := modproto.IterationPrepareRequest{Agent: v.Name, AgentConfig: v, DryRun: true, At: goalNow}
	if _, err := p.Prepare(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	checkReplacementGoal(t, s, "absent")
	if err := s.EnsureGoalState(t.Context(), v); err != nil {
		t.Fatal(err)
	}
	checkReplacementGoal(t, s, "PROJECTED")
	execGoalSQL(t, s, "UPDATE task_agent_goals SET current_task_key=''")
	if _, err := s.Check(t.Context(), v, "T-1", goalNow); err != nil {
		t.Fatal(err)
	}
	for _, change := range []string{"UPDATE goal_owners SET event_after=5", "UPDATE goal_owners SET event_after=4,applied_revision=6", "DELETE FROM goal_owners"} {
		execGoalSQL(t, s, change)
		if _, err := p.Prepare(t.Context(), req); err == nil {
			t.Fatalf("admitted %s", change)
		}
		v.GoalEnabled = false
		if _, _, err := s.Candidate(t.Context(), v, "", goalNow); err == nil {
			t.Fatal("disabled bypassed owner check")
		}
	}
	checkReplacementGoal(t, s, "")
}

func TestGoalOwnerAfterPreload(t *testing.T) {
	t.Parallel()
	for _, key := range replacementKeys {
		s, v := ownerFixture(t)
		c := configProjection{views: map[string]modproto.AgentView{v.Name: v}}
		r := NewReconciler(ReconcilerConfig{Agents: c, GoalStore: s, Clock: func() time.Time { return goalNow }})
		work, err := r.Prepare(t.Context(), v.Name, "")
		if err != nil {
			t.Fatal(err)
		}
		replaceDuringGoal(t, s, v.Incarnation, key)
		if err := r.Complete(t.Context(), work); err == nil {
			t.Fatal("completed superseded work")
		}
		checkReplacementGoal(t, s, key)
	}
}

func TestGoalOwnerLateResponse(t *testing.T) {
	t.Parallel()
	for _, key := range replacementKeys {
		s, v := ownerFixture(t)
		replace := func() { replaceDuringGoal(t, s, v.Incarnation, key) }
		if allowed, err := s.GoalDeliveryAllowed(t.Context(), &ownerRoom{read: replace}, v, goalNow); allowed || err == nil {
			t.Errorf("late letters allowed=%v err=%v", allowed, err)
		}
		core := newProjectionCore()
		core.views[v.Name] = v
		w := ProjectionWorker{Store: s, Agents: core, Project: func(context.Context, string, string, modproto.AgentFieldProjectionRequest) (modproto.AgentView, error) {
			replace()
			return v, nil
		}}
		if err := w.Sync(t.Context(), v.Name); err == nil {
			t.Error("late projection completed")
		}
		checkReplacementGoal(t, s, key)
	}
}
