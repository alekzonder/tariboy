package loop

import (
	"context"
	"fmt"
	"net/http"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/agentapi"
	"github.com/alekzonder/tariboy/internal/core/agentdir"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/schedule"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/groupproto"
	"github.com/alekzonder/tariboy/internal/schedulerproto"
)

// The tools facade reaches the manager only through these narrow interfaces.

// iterationResolver names the iteration a tools call belongs to.
type iterationResolver interface {
	currentIterationID(agent string) string
}

// agentStatusSource reports and announces an agent's derived state.
type agentStatusSource interface {
	LiveState(agent string) (string, error)
	emitState(agent string)
}

// goalRecorder knows the task of an iteration: the focus key the preparation
// gave it, or the Goal the agent selected during it (POST iterations/focus).
type goalRecorder interface {
	// iterationTask is the task iteration works ("" for none); ok is false
	// when the iteration is not known.
	iterationTask(agent, iterationID string) (key string, ok bool)
}

// loopController is the agent-facing Start/Stop.
type loopController interface {
	toolsLoopControl(id groupproto.Member, action string) (agent.Agent, error)
}

// groupTools serves the group tools of a caller agent.
type groupTools interface {
	groupToolsInfo(caller groupproto.Member) (map[string]any, error)
	groupToolsStatus(caller groupproto.Member, member string) (map[string]any, error)
	groupToolsObserve(caller groupproto.Member, member string, tail int) (map[string]any, error)
	groupToolsLoop(caller groupproto.Member, member, action string) (map[string]any, error)
}

// toolsFacade builds one agent's tools API. It deliberately depends on the
// agent name, never on a loop engine: the same server is bound for an agent
// whose engine has not started (and may never start) while its iteration is
// still running, and the current iteration is resolved per request.
type toolsFacade struct {
	agent      string
	cfg        *ManagerConfig
	iterations iterationResolver
	status     agentStatusSource
	goals      goalRecorder
	loop       loopController
	groups     groupTools
}

func (f toolsFacade) deps(ag agent.Agent, l agentdir.Layout) agentapi.Deps {
	d := agentapi.Deps{
		Log:   f.cfg.Log,
		Agent: ag.Name, Cwd: cwdOf(ag, l), ContextPath: l.ContextPath(), Capabilities: ag.Capabilities,
	}
	caller := groupproto.Member{Name: ag.Name, Incarnation: ag.ModuleView().Incarnation}
	f.lifecycleDeps(&d, caller)
	f.mailDeps(&d)
	f.scheduleDeps(&d, schedulerproto.Owner{Agent: ag.Name, Incarnation: ag.ModuleView().Incarnation})
	f.groupDeps(&d, caller)
	if f.cfg.ModuleRoutes != nil {
		d.ModuleRoute = func(w http.ResponseWriter, r *http.Request, has func(string) bool) bool {
			serve := f.cfg.ModuleRoutes(f.agent, f.iterations.currentIterationID(f.agent))
			return serve != nil && serve(w, r, has)
		}
	}
	return d
}

// lifecycleDeps wires identity, iteration, status and loop control.
func (f toolsFacade) lifecycleDeps(d *agentapi.Deps, caller groupproto.Member) {
	d.CurrentCapabilities = func() []string {
		current, err := f.cfg.Store.Get(f.agent)
		if err != nil {
			return nil
		}
		return current.Capabilities
	}
	d.CurrentIteration = func() string { return f.iterations.currentIterationID(f.agent) }
	// SetDone reconfirms the caller's iteration is still the current one
	// before flipping done_flag. The harness reads the id via CurrentIteration
	// (or TARIBOY_ITERATION) and POSTs loop/done during that same iteration;
	// if the iteration has already rolled over, the stale id is rejected rather
	// than marking a finished iteration done. The residual window between the
	// reconfirm and the DB write is negligible: the engine only advances
	// current after the runner returns, long after the harness process exits.
	d.SetDone = func(id string, productive bool) error {
		if f.iterations.currentIterationID(f.agent) != id {
			return api.UserError{Status: http.StatusConflict, Code: "no_iteration",
				Msg: fmt.Sprintf("iteration %q is no longer running", id)}
		}
		return f.cfg.Store.SetIterationDone(id, productive)
	}
	d.Status = f.statusSnapshot
	d.SetStatus = f.setStatus
	d.LoopControl = func(action string) (map[string]any, error) {
		updated, err := f.loop.toolsLoopControl(caller, action)
		if err != nil {
			return nil, err
		}
		return map[string]any{"agent": f.agent, "action": action,
			"enabled": updated.Enabled}, nil
	}
}

func (f toolsFacade) statusSnapshot() (map[string]any, error) {
	state, err := f.status.LiveState(f.agent)
	if err != nil {
		return nil, err
	}
	a, err := f.cfg.Store.Get(f.agent)
	if err != nil {
		return nil, err
	}
	return map[string]any{"state": state, "enabled": a.Enabled,
		"current_iteration": f.iterations.currentIterationID(f.agent),
		"message":           a.StatusMessage, "updated": a.StatusUpdated}, nil
}

func (f toolsFacade) setStatus(message string) (map[string]any, error) {
	updated := store.FormatTime(f.cfg.Clock())
	if err := f.cfg.Store.SetStatus(f.agent, message, updated); err != nil {
		return nil, err
	}
	f.status.emitState(f.agent)
	// Mirror the write into the audit log so `iteration logs`/audit shows
	// the full status timeline (v1 recorded type="status" per set).
	if f.cfg.AuditFor != nil {
		if rec := f.cfg.AuditFor(f.agent); rec != nil {
			rec.Record("status", "agent", f.iterations.currentIterationID(f.agent), map[string]any{"message": message})
		}
	}
	return map[string]any{"message": message, "updated": updated}, nil
}

// mailDeps wires the agent's mailbox: every action runs as this agent.
func (f toolsFacade) mailDeps(d *agentapi.Deps) {
	d.MailAction = func(action string, body map[string]any) (any, error) {
		if f.cfg.Mail == nil {
			return nil, api.UserError{Status: http.StatusServiceUnavailable, Code: "unavailable",
				Msg: "mail is unavailable"}
		}
		if action == "instant" {
			return f.takeInstant()
		}
		return f.cfg.Mail.AgentAction(f.agent, f.iterations.currentIterationID(f.agent), action, body)
	}
}

// scheduleDeps wires the agent's own message schedules.
func (f toolsFacade) scheduleDeps(d *agentapi.Deps, owner schedulerproto.Owner) {
	d.AddSchedule = func(kind, spec, to, channel, tpl string) (map[string]any, error) {
		// Without to, the schedule wakes the agent itself; the channel older
		// skills send maps to a recipient by the 0072 migration rule.
		recipient := to
		if recipient == "" {
			recipient = schedulerproto.RecipientForChannel(owner.Agent, channel)
		}
		if f.cfg.Mail != nil {
			if err := f.cfg.Mail.ValidateRecipient(schedule.SenderSchedule, recipient); err != nil {
				return nil, err
			}
		}
		sch, err := f.cfg.Schedules.Add(context.Background(), schedulerproto.Schedule{
			Agent: owner.Agent, Incarnation: owner.Incarnation, Kind: kind, Spec: spec, Recipient: recipient, MessageTemplate: tpl})
		if err != nil {
			return nil, err
		}
		return map[string]any{"id": sch.ID, "kind": sch.Kind, "to": sch.Recipient,
			"next_fire_at": sch.NextFireAt}, nil
	}
	d.ListSchedules = func() ([]map[string]any, error) {
		list, err := f.cfg.Deadlines.Combined(context.Background(), f.cfg.Schedules, owner)
		if err != nil {
			return nil, err
		}
		rows := make([]map[string]any, 0, len(list))
		for _, s := range list {
			rows = append(rows, map[string]any{"id": s.ID, "kind": s.Kind, "spec": s.Spec,
				"to": s.Recipient, "next_fire_at": s.NextFireAt, "enabled": s.Enabled})
		}
		return rows, nil
	}
	d.CancelSchedule = func(id string) error {
		return f.cfg.Deadlines.Cancel(context.Background(), f.cfg.Schedules, owner, id)
	}
}

func (f toolsFacade) groupDeps(d *agentapi.Deps, caller groupproto.Member) {
	g := f.groups
	d.GroupInfo = func() (map[string]any, error) { return g.groupToolsInfo(caller) }
	d.GroupStatus = func(member string) (map[string]any, error) { return g.groupToolsStatus(caller, member) }
	d.GroupObserve = func(member string, tail int) (map[string]any, error) {
		return g.groupToolsObserve(caller, member, tail)
	}
	d.GroupLoop = func(member, action string) (map[string]any, error) {
		return g.groupToolsLoop(caller, member, action)
	}
}
