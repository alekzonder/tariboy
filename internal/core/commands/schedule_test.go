package commands

import (
	"context"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/core/schedule"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/recurrence"
	p "github.com/alekzonder/tariboy/internal/schedulerproto"
	"github.com/alekzonder/tariboy/sdk/protocol"
)

func fakeCalendar(t *testing.T, c *dispatch.Ctx, rules map[string]string, letters ...p.Schedule) {
	t.Helper()
	summary := func(o p.Owner) p.Summary {
		a, err := agentStore(c).Get(o.Agent)
		if err != nil || o != scheduleOwner(a) {
			t.Fatalf("owner %v: %v", o, err)
		}
		v := p.Summary{Agent: o.Agent, Incarnation: o.Incarnation, Schedule: rules[o.Agent]}
		if next, ok := recurrence.NextRRule(v.Schedule, time.Now(), time.Local); ok {
			v.ScheduleNextAt = store.FormatTime(next)
		}
		return v
	}
	c.Schedules.Call = func(_ context.Context, module, service string, in, out any) error {
		if module != "scheduler" {
			t.Fatal(module)
		}
		switch service {
		case p.SetRuleService:
			change := in.(p.Change)
			text := change.Text
			if text != "" {
				norm, err := recurrence.NormalizeRRule(text, time.Now(), time.Local)
				if err != nil {
					return &protocol.ServiceError{Code: "bad_schedule", Status: 400, Msg: err.Error()}
				}
				text = norm
			}
			rules[change.Owner.Agent] = text
			*out.(*p.Summary) = summary(change.Owner)
		case p.RuleService:
			*out.(*p.Summary) = summary(in.(p.Owner))
		case p.SummariesService:
			v := out.(*p.BatchResult)
			for _, o := range in.(p.Batch).Owners {
				v.Summaries = append(v.Summaries, summary(o))
			}
		case p.ListService:
			o := in.(p.Owner)
			summary(o)
			for _, l := range letters {
				if l.Agent == o.Agent {
					v := out.(*p.ListResult)
					v.Schedules = append(v.Schedules, l)
				}
			}
		case p.PendingService:
			summary(in.(p.Owner))
			out.(*p.PendingResult).Items = []p.Pending{{ID: "one", Kind: "oneshot"}}
		case p.ResolveService:
			v := in.(p.Decision)
			summary(v.Owner)
			if v.ID != "one" || v.Action != "cancel" {
				t.Fatal(v)
			}
			*out.(*p.Resolution) = p.Resolution{ID: v.ID, Action: v.Action, State: "canceled"}
		default:
			t.Fatal(service)
		}
		return nil
	}
}

func TestCalendarProjectionAndDeadlineOwnership(t *testing.T) {
	c := aliceFixture(t)
	a, err := agentStore(c).Get("alice")
	if err != nil {
		t.Fatal(err)
	}
	o := scheduleOwner(a)
	fakeCalendar(t, c, nil, p.Schedule{ID: "calendar", Agent: "alice", CreatedAt: "2026"})
	if _, err := c.Store.DB.Exec(`INSERT INTO schedules(id,agent,kind,spec,recipient,message_template,next_fire_at,enabled,created_at,correlation_id)
 VALUES ('deadline','alice','oneshot','x','agent:alice','{}','2025',1,'2025','letter')`); err != nil {
		t.Fatal(err)
	}
	st := schedule.NewStore(c.Store, nil)
	stale := o
	stale.Incarnation = "old"
	if err := st.Cancel(t.Context(), p.Services{}, stale, "deadline"); !protocol.IsModuleUnavailable(err) {
		t.Fatalf("stale deadline cancellation %v", err)
	}
	got, err := h(t, "schedule.ls")(c, registry.Params{"name": "alice"})
	if err != nil {
		t.Fatal(err)
	}
	rows := got.(AgentScheduleList).Schedules
	if len(rows) != 2 || rows[0].ID != "deadline" || rows[1].ID != "calendar" {
		t.Fatal(rows)
	}
	if err := st.Cancel(t.Context(), p.Services{}, o, "deadline"); err != nil {
		t.Fatal(err)
	}
	if rows, err := st.List("alice"); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}

func TestScheduleListMissingAgent(t *testing.T) {
	c := aliceFixture(t)
	list := h(t, "schedule.ls")
	query := registry.Params{"name": "missing"}
	result, err := list(c, query)
	if err != nil {
		t.Fatal(err)
	}
	if v := result.(AgentScheduleList); v.Count != 0 || v.Schedules == nil || len(v.Schedules) != 0 {
		t.Fatal(v)
	}
	if _, err := c.Store.DB.Exec("ALTER TABLE agents RENAME TO inaccessible"); err != nil {
		t.Fatal(err)
	}
	if _, err := list(c, query); err == nil {
		t.Fatal("lookup failure returned empty schedules")
	}
}
