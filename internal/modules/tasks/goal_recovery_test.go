package tasksmodule

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

func TestGoalRecoveryEmptyLog(t *testing.T) {
	h := newPrivateFixture(t)
	h.seed("INSERT INTO agents(name,image_ref,enabled,goal_enabled,goal_config_revision) VALUES ('worker','basic:latest',0,1,7)")
	r, _ := h.transitionRuntime()
	drain(t, r.iterationEvents)
	checkSchemaRows(t, h.db.reader, "SELECT incarnation||':'||event_after||':'||applied_revision FROM goal_owners", h.identity("worker")+":0:7")
	checkSchemaRows(t, h.db.reader, "SELECT seq FROM task_event_cursor WHERE name='iteration'", "0")
}

const retainedEnable = `INSERT INTO module_events(type,agent,ts,data) VALUES ('agent.config_changed','worker','2026-09-03T11:59:00Z','{"field":"goal_enabled","enabled":true,"goal_config_revision":9}');`
const retainedDisable = `INSERT INTO module_events(type,agent,ts,data) VALUES ('agent.config_changed','worker','2026-09-03T11:58:00Z','{"field":"goal_enabled","enabled":false,"goal_config_revision":8}');`

func TestGoalRecoveryRetention(t *testing.T) {
	for _, tc := range []struct {
		name, log, key, seq string
		applied             int
	}{
		{"missed disable", retainedDisable + retainedEnable + "DELETE FROM module_events WHERE seq=1", "T-1", "2", 7},
		{"fully pruned", retainedDisable + retainedEnable + "DELETE FROM module_events", "T-1", "2", 7},
		{"unrelated expiry", `INSERT INTO module_events(type,agent,ts,data) VALUES ('agent.changed','worker','2026-09-03T11:58:00Z','{}'); DELETE FROM module_events`, "T-old", "1", 9},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newPrivateFixture(t)
			h.goalAt(tc.applied)
			h.seed(tc.log)
			seedTask(t, h.db.goals, "T-1", "agent:worker", "P2", "open", modkit.FormatTime(goalNow))
			for range 2 {
				r, _ := h.transitionRuntime()
				r.goal.clock = func() time.Time { return goalNow.Add(-time.Minute) }
				drain(t, r.iterationEvents)
				h.checkTransition(9, tc.key, transitionTime)
				checkSchemaRows(t, h.db.reader, "SELECT seq FROM task_event_cursor WHERE name='iteration'", tc.seq)
				h.reopen()
			}
		})
	}
}

func TestGoalRecoveryRejectsContradictions(t *testing.T) {
	for _, sql := range []string{retainedDisable, retainedDisable + retainedDisable + retainedEnable, retainedEnable + retainedDisable} {
		h := newPrivateFixture(t)
		h.goalAt(7)
		h.seed(sql)
		r, _ := h.transitionRuntime()
		if err := r.iterationEvents.Drain(t.Context()); err == nil {
			t.Error("accepted inconsistent history")
		}
		h.checkTransition(7, "T-old", transitionTime)
		checkSchemaRows(t, h.db.reader, "SELECT seq FROM task_event_cursor WHERE name='iteration'")
	}
}

func TestGoalRecoveryRollbackAndReplacement(t *testing.T) {
	h := newPrivateFixture(t)
	h.goalAt(9)
	h.privateExec("UPDATE goal_owners SET completion_id='old',completion_seq=1")
	h.seed("DELETE FROM agents;INSERT INTO agents(name,image_ref,enabled,goal_enabled,goal_config_revision) VALUES ('worker','basic:latest',0,1,9)")
	h.privateExec("CREATE TRIGGER reject_resume BEFORE INSERT ON task_event_cursor BEGIN SELECT RAISE(FAIL,'resume failed'); END")
	r, _ := h.transitionRuntime()
	p := r.iterationEvents
	if err := p.Drain(t.Context()); err == nil || p.generation.Load() != 0 || p.appliedSeq.Load() != 0 {
		t.Fatalf("resume failure: %v", err)
	}
	h.checkTransition(9, "T-old", transitionTime)
	checkSchemaRows(t, h.db.reader, "SELECT generation FROM goal_owner_epoch", "0")
	h.privateExec("DROP TRIGGER reject_resume")
	drain(t, p)
	checkSchemaRows(t, h.db.reader, "SELECT incarnation||':'||completion_seq||':'||completion_id FROM goal_owners", h.identity("worker")+":0:")
	checkSchemaRows(t, h.db.reader, "SELECT generation FROM goal_owner_epoch", "1")
	checkReplacementGoal(t, h.db.goals, "absent")
	h.privateExec("INSERT INTO task_agent_goals VALUES ('worker','T-kept','')")
	h.seed(`INSERT INTO module_events(type,agent,ts,data) VALUES ('agent.removed','worker','2026-09-03T11:58:00Z','{"name":"worker","mode":"remove"}')`)
	drain(t, p)
	checkSchemaRows(t, h.db.reader, "SELECT generation FROM goal_owner_epoch", "1")
	checkReplacementGoal(t, h.db.goals, "T-kept")
	h.seed("DELETE FROM agents")
	h.reopen()
	r, _ = h.transitionRuntime()
	drain(t, r.iterationEvents)
	checkSchemaRows(t, h.db.reader, "SELECT generation FROM goal_owner_epoch", "2")
	checkSchemaRows(t, h.db.reader, "SELECT agent FROM goal_owners")
	checkReplacementGoal(t, h.db.goals, "absent")
}

func TestGoalRecoveryAheadAfterEnds(t *testing.T) {
	h := newPrivateFixture(t)
	h.populate()
	h.privateExec(`UPDATE tasks SET assignee='agent:worker' WHERE id=1;
 UPDATE task_transition_requests SET created_at='2026-01-04T00:00:00Z';
 UPDATE task_status_visits SET entered_at='2026-01-01T00:00:00.000000000Z'`)
	h.seed(`INSERT INTO module_events(seq,type,agent,ts,data) VALUES
 (24,'iteration.finished','worker','2026-01-02T00:00:00Z','{"iteration":"A","prepared_at":"2026-01-02T00:00:00Z","finished_at":"2026-01-02T00:01:00Z","focus_key":"FIX-abcd"}'),
 (25,'iteration.finished','worker','2026-01-02T00:02:00Z','{"iteration":"B","prepared_at":"2026-01-02T00:02:00Z","finished_at":"2026-01-02T00:03:00Z","focus_key":"FIX-abcd"}')`)
	r, _ := h.transitionRuntime()
	r.service.SetMailroom(privateCloseRoom{close: func() {}})
	drain(t, r.iterationEvents)
	const idle = "SELECT idle_iterations||':'||idle_last_iteration FROM task_status_visits"
	checkSchemaRows(t, h.db.reader, idle, "2:B")
	h.privateExec("UPDATE task_event_cursor SET seq=26 WHERE name='iteration'")
	for range 2 {
		h.reopen()
		r, _ = h.transitionRuntime()
		if err := r.iterationEvents.Drain(t.Context()); !errors.Is(err, errIncompatibleGoalPair) {
			t.Fatalf("ahead: %v", err)
		}
		checkSchemaRows(t, h.db.reader, "SELECT seq FROM task_event_cursor WHERE name='iteration'", "26")
		checkSchemaRows(t, h.db.reader, idle, "2:B")
	}
}

type recoveryEvents struct {
	modkit.Core
	poll func(context.Context, int64, []string, time.Duration) ([]modproto.Event, error)
}

func (c recoveryEvents) Events(ctx context.Context, seq int64, types []string, wait time.Duration) ([]modproto.Event, error) {
	return c.poll(ctx, seq, types, wait)
}

func TestGoalRecoveryLifecycleRequiresCompleteRegistry(t *testing.T) {
	h := newPrivateFixture(t)
	h.goalAt(9)
	r, _ := h.transitionRuntime()
	p := r.iterationEvents
	drain(t, p)
	h.seed(`DELETE FROM agents;
 INSERT INTO module_events(type,agent,ts,data) VALUES ('agent.removed','worker','2026-09-03T11:58:00Z','{"name":"worker","mode":"remove"}')`)
	h.project = func([]modproto.AgentView) ([]modproto.AgentView, error) {
		return []modproto.AgentView{{Name: "worker"}}, nil
	}
	if err := p.Drain(t.Context()); err == nil || p.saved != 0 {
		t.Errorf("incomplete registry: saved=%d err=%v", p.saved, err)
	}
	h.checkTransition(9, "T-old", transitionTime)
	h.project = nil
	drain(t, p)
	checkReplacementGoal(t, h.db.goals, "absent")
	checkSchemaRows(t, h.db.reader, "SELECT seq FROM task_event_cursor WHERE name='iteration'", "1")
}

func TestGoalRecoveryRechecksSnapshots(t *testing.T) {
	h := newPrivateFixture(t)
	h.goalAt(9)
	r, _ := h.transitionRuntime()
	reads := 0
	h.project = func(views []modproto.AgentView) ([]modproto.AgentView, error) {
		reads++
		if h.db.writer.Stats().InUse != 0 || h.db.reader.Stats().InUse != 0 {
			t.Error("private SQL handle held during registry read")
		}
		switch reads {
		case 1:
			return []modproto.AgentView{}, nil
		case 4:
			if _, err := h.db.writer.Exec("UPDATE goal_owner_epoch SET generation=generation+1"); err != nil {
				return nil, err
			}
		}
		return views, nil
	}
	drain(t, r.iterationEvents)
	if reads != 6 {
		t.Fatalf("registry reads=%d", reads)
	}
	h.checkTransition(9, "T-old", transitionTime)
	h.seed("DELETE FROM agents;INSERT INTO agents(name,image_ref,enabled) VALUES('worker','basic:latest',0)")
	if err := r.iterationEvents.recoverGoals(t.Context()); err != nil {
		t.Fatal(err)
	}
	checkReplacementGoal(t, h.db.goals, "absent")
	checkSchemaRows(t, h.db.reader, "SELECT incarnation FROM goal_owners", h.identity("worker"))
}

func TestGoalRecoveryHeldOnOrphanOrAheadRevision(t *testing.T) {
	for _, op := range []string{"DELETE FROM goal_owners", "UPDATE goal_owners SET applied_revision=10"} {
		h := newPrivateFixture(t)
		h.goalAt(9)
		h.privateExec(op)
		r, _ := h.transitionRuntime()
		if err := r.iterationEvents.Drain(t.Context()); err == nil {
			t.Fatalf("admitted %s", op)
		}
		checkSchemaRows(t, h.db.reader, "SELECT current_task_key FROM task_agent_goals", "T-old")
		checkSchemaRows(t, h.db.reader, "SELECT seq FROM task_event_cursor WHERE name='iteration'")
	}
}

func TestGoalRecoveryNewLifetimeBaseline(t *testing.T) {
	h := newPrivateFixture(t)
	h.seed(retainedEnable + `INSERT INTO agents(name,image_ref,enabled,goal_enabled,goal_config_revision) VALUES ('worker','basic:latest',1,1,9);` + retainedDisable + retainedEnable)
	h.privateExec(`CREATE TRIGGER pause_after_baseline BEFORE UPDATE OF applied_revision ON goal_owners WHEN new.applied_revision=8 BEGIN SELECT RAISE(FAIL,'paused'); END`)
	r, _ := h.transitionRuntime()
	if err := r.iterationEvents.Drain(t.Context()); err == nil {
		t.Fatal("skipped disable")
	}
	checkSchemaRows(t, h.db.reader, "SELECT event_after||':'||applied_revision FROM goal_owners", "1:7")
	checkReplacementGoal(t, h.db.goals, "absent")
	checkSchemaRows(t, h.db.reader, "SELECT seq FROM task_event_cursor WHERE name='iteration'", "1")
	h.privateExec("DROP TRIGGER pause_after_baseline")
	h.reopen()
	r, _ = h.transitionRuntime()
	drain(t, r.iterationEvents)
	h.checkTransition(9, "", "")
	checkSchemaRows(t, h.db.reader, "SELECT seq FROM task_event_cursor WHERE name='iteration'", "3")
}
