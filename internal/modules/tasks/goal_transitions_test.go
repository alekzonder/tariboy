package tasksmodule

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

const transitionTime = "2026-09-03T11:59:00.000000009Z"

func toggle(seq int64, revision int, enabled bool) modproto.Event {
	return modproto.Event{Type: modproto.EventAgentConfigChanged, Seq: seq, Agent: "worker", Data: map[string]any{"field": "goal_enabled", "enabled": enabled, "goal_config_revision": json.Number(strconv.Itoa(revision))}}
}

func (h *privateFixture) transitionRuntime() (*Runtime, *modkit.Client) {
	h.t.Helper()
	strict, err := modkit.NewStrictGoalReader(h.poolClient(nil))
	if err != nil {
		h.t.Fatal(err)
	}
	service := h.privateService(strict)
	goal := NewReconciler(ReconcilerConfig{Agents: strict, GoalStore: h.db.goals, Mail: &ownerRoom{sent: func() { h.t.Error("unexpected delivery") }}, Clock: func() time.Time { return goalNow }})
	r := &Runtime{goal: goal, service: service, dispatch: newWorkflowIngressSignal()}
	r.iterationEvents = r.newIterationEvents(goal.Signal)
	r.iterationEvents.Core = strict
	return r, strict
}

type toggleRoom struct {
	ownerRoom
	sends int
}

func (m *toggleRoom) SendMail(ctx context.Context, req modproto.MailSendRequest) (modproto.MailSendResponse, error) {
	m.sends++
	if m.sends == 1 {
		return modproto.MailSendResponse{}, errors.New("send unavailable")
	}
	return m.ownerRoom.SendMail(ctx, req)
}

func (h *privateFixture) goalAt(revision int) {
	h.seed("INSERT INTO agents(name,image_ref,enabled,goal_enabled,goal_config_revision,goal_delivery_cooldown_s) VALUES ('worker','basic:latest',1,1,9,1)")
	h.privateExec("INSERT INTO goal_owners(agent,incarnation,event_after,applied_revision) VALUES ('worker',?,0,?)", h.identity("worker"), revision)
	h.privateExec("INSERT INTO task_agent_goals VALUES ('worker','T-old',?)", transitionTime)
}

func (h *privateFixture) checkTransition(revision int, key, at string) {
	h.t.Helper()
	checkSchemaRows(h.t, h.db.reader, "SELECT applied_revision||':'||current_task_key||':'||last_delivery_at FROM goal_owners JOIN task_agent_goals USING(agent)", strconv.Itoa(revision)+":"+key+":"+at)
}

func TestGoalConfigOrderedTransitions(t *testing.T) {
	h := newPrivateFixture(t)
	h.goalAt(7)
	r, _ := h.transitionRuntime()
	room := &toggleRoom{ownerRoom: ownerRoom{sent: func() {}}}
	r.goal.mail = room
	repairs := &ProjectionWorker{}
	h.db.goals.SetProjectionSink(repairs)
	p := r.iterationEvents
	ctx := t.Context()
	seedTask(t, h.db.goals, "T-1", "agent:worker", "P2", "open", modkit.FormatTime(goalNow))
	if err := p.applyEvent(ctx, toggle(1, 8, false)); err != nil {
		t.Fatal(err)
	}
	h.checkTransition(8, "", transitionTime)
	if len(repairs.pending) != 0 || room.sends != 0 {
		t.Fatal("published intermediate selection")
	}
	h.privateExec("UPDATE task_agent_goals SET current_task_key='prior'; CREATE TRIGGER reject_selection BEFORE UPDATE ON task_agent_goals WHEN new.current_task_key='T-1' BEGIN SELECT RAISE(FAIL,'selection failed'); END")
	e := toggle(2, 9, true)
	if err := p.applyEvent(ctx, e); err == nil || !strings.Contains(err.Error(), "selection failed") {
		t.Fatalf("selection: %v", err)
	}
	h.checkTransition(8, "prior", transitionTime)
	h.privateExec("DROP TRIGGER reject_selection")
	if err := p.applyEvent(ctx, e); err == nil || !strings.Contains(err.Error(), "send unavailable") {
		t.Fatalf("send: %v", err)
	}
	h.checkTransition(9, "T-1", transitionTime)
	if p.saved != 1 || p.applied != 1 || room.sends != 1 {
		t.Fatalf("saved=%d applied=%d sends=%d", p.saved, p.applied, room.sends)
	}
	h.privateExec("CREATE TRIGGER reject_reset BEFORE UPDATE OF current_task_key ON task_agent_goals BEGIN SELECT RAISE(FAIL,'second reset'); END")
	if err := p.applyEvent(ctx, e); err != nil {
		t.Fatal(err)
	}
	h.checkTransition(9, "T-1", modkit.FormatTime(goalNow))
	if p.saved != 2 || room.sends != 2 {
		t.Fatalf("saved=%d sends=%d", p.saved, room.sends)
	}
}

func TestGoalConfigReplayPreservesManualChoice(t *testing.T) {
	h := newPrivateFixture(t)
	h.goalAt(8)
	h.seed(retainedEnable)
	r, strict := h.transitionRuntime()
	h.privateExec("CREATE TRIGGER reject_cursor BEFORE INSERT ON task_event_cursor WHEN new.name='iteration' AND new.seq=1 BEGIN SELECT RAISE(FAIL,'save failed'); END")
	e := toggle(1, 9, true)
	if err := r.iterationEvents.applyEvent(t.Context(), e); err == nil || !strings.Contains(err.Error(), "save failed") {
		t.Fatalf("save: %v", err)
	}
	h.checkTransition(9, "", transitionTime)
	h.privateExec("DROP TRIGGER reject_cursor")
	for _, key := range []string{"T-1", "T-2"} {
		seedTask(t, h.db.goals, key, "agent:worker", "P2", "open", modkit.FormatTime(goalNow))
	}
	view, err := strict.Agent(t.Context(), "worker")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.goals.Set(t.Context(), view, "T-2", goalNow); err != nil {
		t.Fatal(err)
	}
	h.reopen()
	replay, _ := h.transitionRuntime()
	replay.goal.clock = func() time.Time { at, _ := time.Parse(time.RFC3339Nano, transitionTime); return at.Add(-time.Second) }
	if err := replay.iterationEvents.Drain(t.Context()); err != nil {
		t.Fatal(err)
	}
	h.checkTransition(9, "T-2", transitionTime)
}

func TestGoalConfigRejectsInvalidAndSkipsDeleted(t *testing.T) {
	h := newPrivateFixture(t)
	h.goalAt(7)
	r, _ := h.transitionRuntime()
	p := r.iterationEvents
	malformed := toggle(1, 8, false)
	delete(malformed.Data, "field")
	for _, e := range []modproto.Event{malformed, toggle(1, 8, true), toggle(1, 10, false), toggle(1, 9, true)} {
		if err := p.applyEvent(t.Context(), e); err == nil || p.saved != 0 {
			t.Errorf("accepted %+v", e)
		}
		h.checkTransition(7, "T-old", transitionTime)
	}
	h.seed("DELETE FROM agents")
	if err := p.applyEvent(t.Context(), toggle(1, 8, false)); err != nil || p.saved != 1 {
		t.Fatalf("deleted: %v", err)
	}
	h.checkTransition(7, "T-old", transitionTime)
}
