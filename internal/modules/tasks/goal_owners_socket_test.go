package tasksmodule

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/agent"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
)

// Sequential because the two-database fixture owns a temporary grant.
func TestGoalOwnerAfterFocus(t *testing.T) {
	h := newPrivateFixture(t)
	h.seed(`INSERT INTO agents(name,image_ref,enabled) VALUES ('worker','basic:latest',1)`)

	client, err := modkit.NewStrictGoalReader(h.poolClient(nil))
	if err != nil {
		t.Fatal(err)
	}
	svc := h.privateService(client)
	s := h.db.goals
	seedTask(t, s, "T-1", "agent:worker", "P2", "open", modkit.FormatTime(goalNow))
	view, err := client.Agent(t.Context(), "worker")
	if err != nil {
		t.Fatal(err)
	}
	h.privateExec("INSERT INTO goal_owners(agent,incarnation,event_after,applied_revision) VALUES ('worker',?,?,?)", h.identity("worker"), view.EventAfter, view.GoalConfigRevision)
	for i, key := range []string{"absent", "absent", "", "T-new"} {
		id := h.identity("worker")
		replaceDuringGoal(t, s, id, "absent")
		set := modproto.IterationFocusParts{Labels: true}
		calls := 0
		setter := GoalSetter{Tasks: svc, Goals: s, Agents: client, Now: func() time.Time { return goalNow }, Focus: func(ctx context.Context, req modproto.IterationFocusRequest) (modproto.IterationFocusResponse, error) {
			calls++
			if calls == 1 {
				// First change only the epoch. Then replace the real core
				// agent at the same revision and vary the replacement pair.
				if i > 0 {
					h.seed("DELETE FROM agents WHERE name='worker'; INSERT INTO agents(name,image_ref,enabled) VALUES ('worker','basic:latest',1)")
					replacement, err := client.Agent(ctx, "worker")
					if err != nil || replacement.Incarnation == id || replacement.GoalConfigRevision != view.GoalConfigRevision {
						t.Fatalf("replacement=%+v err=%v", replacement, err)
					}
					id = replacement.Incarnation
				}
				replaceDuringGoal(t, s, id, key)
				return modproto.IterationFocusResponse{Leases: 1, Set: set}, nil
			}
			if req.Clear == nil || *req.Clear != set || req.Agent != view.Name || req.Iteration != "running" {
				t.Fatalf("take-back %+v", req)
			}
			return modproto.IterationFocusResponse{}, nil
		}}
		if _, err := setter.Select(t.Context(), "worker", "running", "T-1"); err == nil || calls != 2 {
			t.Errorf("calls=%d err=%v", calls, err)
		}
		checkReplacementGoal(t, s, key)
	}
}

func TestPrivateGoalOwnerRequired(t *testing.T) {
	h := newPrivateFixture(t)
	trace := &referenceTrace{h: h}
	client := h.poolClient(trace.wrap)
	svc := tasks.NewService(h.db.writer, "test", nil)
	svc.SetReader(h.db.reader)
	svc.SetAgentSource(client)
	if err := svc.InitPoolReferences(t.Context(), client, nil); err == nil || len(trace.patches) != 0 {
		t.Fatalf("unchecked initialization: err=%v patches=%v", err, trace.patches)
	}
	if _, err := NewPrivateGoalStore(nil, h.db.reader); err == nil {
		t.Fatal("missing writer accepted")
	}
	if _, err := NewPrivateGoalStore(h.db.writer, nil); err == nil {
		t.Fatal("missing reader accepted")
	}
	goals := h.db.goals
	h.db.goals = nil
	if err := h.db.preparePoolReferences(t.Context(), svc, client, h.verifyPair); err == nil || len(trace.patches) != 0 {
		t.Fatalf("missing private store: err=%v patches=%v", err, trace.patches)
	}
	h.db.goals = goals
	h.privateExec("DELETE FROM goal_owner_epoch")
	if err := h.db.preparePoolReferences(t.Context(), svc, client, h.verifyPair); err == nil || len(trace.patches) != 0 {
		t.Fatalf("missing private epoch: err=%v patches=%v", err, trace.patches)
	}
}

type privateCloseRoom struct {
	tasks.Mailroom
	close   func()
	failure error
}

func (r privateCloseRoom) CloseMail(context.Context, modproto.MailCloseRequest) (int, error) {
	r.close()
	return 0, r.failure
}

func TestPrivateGoalNoticeOwner(t *testing.T) {
	h := newPrivateFixture(t)
	h.seed("INSERT INTO agents(name,image_ref,enabled) VALUES ('worker','basic:latest',1)")
	client := h.poolClient(nil)
	svc := h.privateService(client)
	v, err := client.Agent(t.Context(), "worker")
	if err != nil {
		t.Fatal(err)
	}
	h.privateExec(`INSERT INTO task_events(sequence,event_id,queue_prefix,kind,actor,created_at)
		VALUES(1,'first','T','task.assigned','system:workflow','2020-01-01T00:00:00Z');
		INSERT INTO task_notification_outbox(notification_id,event_sequence,channel,message_type,next_attempt_at,data)
		VALUES ('n',1,'agent:worker','task.assigned','now','{"task_key":"T-1"}')`)
	end := tasks.IterationEnd{Agent: v.Name, Recipient: &v, SourceSeq: v.EventAfter + 1, GoalTaskKey: "T-1", IterationID: "one", FinishedAt: goalNow}
	svc.SetMailroom(privateCloseRoom{close: func() {}})
	event := modproto.Event{Type: modproto.EventIterationFinished, Seq: end.SourceSeq, Agent: v.Name, Data: map[string]any{"iteration": "one", "finished_at": modkit.FormatTime(goalNow), "focus_key": "T-1"}}
	dispatches := 0
	p := IterationEvents{goals: h.db.goals, Cursor: svc, End: svc.RecordIterationEnd, Completed: func(string, string) { dispatches++ }}
	p.PrepareEnd = func(ctx context.Context, e modproto.Event) (*modproto.AgentView, func() error, error) {
		view, err := client.Agent(ctx, e.Agent)
		return &view, func() error { p.Completed(e.Agent, "one"); return nil }, err
	}
	if err := p.applyEvent(t.Context(), event); !errors.Is(err, sql.ErrNoRows) || p.saved != 0 || p.applied != 0 || dispatches != 1 {
		t.Fatalf("missing owner: err=%v saved=%d applied=%d dispatches=%d", err, p.saved, p.applied, dispatches)
	}
	checkSchemaRows(t, h.db.reader, "SELECT published_at FROM task_notification_outbox", "")
	h.privateExec("INSERT INTO goal_owners(agent,incarnation,event_after,applied_revision) VALUES ('worker',?,?,?)", v.Incarnation, v.EventAfter, v.GoalConfigRevision)
	// A global epoch change alone could belong to an unrelated agent.
	svc.SetMailroom(privateCloseRoom{close: func() { h.privateExec("UPDATE goal_owner_epoch SET generation=generation+1") }})
	if err := p.applyEvent(t.Context(), event); err == nil || p.saved != 0 || p.applied != 0 || dispatches != 2 {
		t.Fatalf("unproven replacement: err=%v saved=%d applied=%d dispatches=%d", err, p.saved, p.applied, dispatches)
	}
	checkSchemaRows(t, h.db.reader, "SELECT published_at FROM task_notification_outbox", "")
	// The registry includes a later toggle which has not been applied locally.
	h.seed(`INSERT INTO module_events(type,agent,ts,data) VALUES ('iteration.finished','worker','2026-01-01T00:00:00Z','{}')`)
	registry := agent.NewStore(h.core)
	worker, err := registry.Get(v.Name)
	if err != nil {
		t.Fatal(err)
	}
	worker.GoalEnabled = !worker.GoalEnabled
	if err := registry.Update(worker); err != nil {
		t.Fatal(err)
	}
	checkSchemaRows(t, h.core.Reader(), "SELECT type FROM module_events ORDER BY seq", "iteration.finished", "agent.config_changed")
	svc.SetMailroom(privateCloseRoom{close: func() {}, failure: errors.New("remote failure")})
	if err := p.applyEvent(t.Context(), event); err != nil || p.saved != end.SourceSeq || dispatches != 3 {
		t.Fatalf("deferred close: err=%v saved=%d dispatches=%d", err, p.saved, dispatches)
	}
	checkSchemaRows(t, h.db.reader, "SELECT published_at!='' FROM task_notification_outbox", "1")
	checkSchemaRows(t, h.db.reader, "SELECT json_extract(request,'$.if_recipient.source_seq') FROM task_mail_close_outbox", "1")
	h.privateExec("UPDATE task_notification_outbox SET published_at=''")
	svc.SetMailroom(privateCloseRoom{close: func() {
		h.seed("DELETE FROM agents WHERE name='worker'; INSERT INTO agents(name,image_ref,enabled) VALUES ('worker','basic:latest',1)")
		if h.identity("worker") == v.Incarnation {
			t.Fatal("worker was not replaced")
		}
		replaceDuringGoal(t, h.db.goals, h.identity("worker"), "absent")
	}})
	if err := svc.RecordIterationEnd(t.Context(), end); err != nil {
		t.Fatal(err)
	}
	checkSchemaRows(t, h.db.reader, "SELECT published_at FROM task_notification_outbox", "")
}
