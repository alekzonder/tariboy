package commands

import (
	"context"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/core/schedule"
	"github.com/alekzonder/tariboy/internal/schedulerproto"
)

func scheduleLs() dispatch.Command {
	return registry.WithResult[AgentScheduleList](dispatch.Command{
		Path:    "schedule.ls",
		Summary: "List an agent's schedules (read-only)",
		Args:    []registry.Arg{{Name: "name", Type: registry.String, Required: true, Help: "agent name"}},
		HTTP:    &registry.HTTPRoute{Method: "GET", Path: "/api/agents/{name}/schedules"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			a, err := agentStore(c).Get(p.String("name"))
			if err == agent.ErrNotFound {
				return AgentScheduleList{Schedules: []AgentSchedule{}}, nil
			}
			if err != nil {
				return nil, err
			}
			list, err := schedule.NewStore(c.Store, nil).Combined(p.Ctx, c.Schedules, scheduleOwner(a))
			if err != nil {
				return nil, err
			}
			rows := make([]AgentSchedule, 0, len(list))
			for _, s := range list {
				rows = append(rows, agentScheduleFrom(s))
			}
			return AgentScheduleList{Schedules: rows, Count: len(rows)}, nil
		},
	})
}

func scheduleOwner(a agent.Agent) schedulerproto.Owner {
	return schedulerproto.Owner{Agent: a.Name, Incarnation: a.ModuleView().Incarnation}
}

func scheduleSummary(c *dispatch.Ctx, a agent.Agent) (schedulerproto.Summary, bool) {
	v, err := c.Schedules.Rule(context.Background(), scheduleOwner(a))
	if err != nil {
		return schedulerproto.Summary{}, true
	}
	return v, false
}

func scheduleSummaries(ctx context.Context, c *dispatch.Ctx, list []agent.Agent) map[schedulerproto.Owner]schedulerproto.Summary {
	if len(list) == 0 {
		return nil
	}
	owners := make([]schedulerproto.Owner, len(list))
	for i, a := range list {
		owners[i] = scheduleOwner(a)
	}
	rows, err := c.Schedules.Summaries(ctx, owners)
	if err != nil {
		return nil
	}
	out := make(map[schedulerproto.Owner]schedulerproto.Summary, len(rows))
	for _, v := range rows {
		out[schedulerproto.Owner{Agent: v.Agent, Incarnation: v.Incarnation}] = v
	}
	return out
}

func schedulePending() dispatch.Command {
	return registry.WithResult[schedulerproto.PendingResult](dispatch.Command{
		Path: "schedule.pending", Summary: "List missed one-time schedules awaiting a decision",
		Args: []registry.Arg{{Name: "name", Type: registry.String, Required: true, Help: "agent name"}},
		HTTP: &registry.HTTPRoute{Method: "GET", Path: "/api/agents/{name}/schedules/pending"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			a, err := getAgent(c, p.String("name"))
			if err != nil {
				return nil, err
			}
			items, err := c.Schedules.Pending(p.Ctx, scheduleOwner(a))
			if err != nil {
				return nil, err
			}
			if items == nil {
				items = []schedulerproto.Pending{}
			}
			return schedulerproto.PendingResult{Items: items}, nil
		},
	})
}

func scheduleResolve() dispatch.Command {
	return registry.WithResult[schedulerproto.Resolution](dispatch.Command{
		Path: "schedule.resolve", Summary: "Run or cancel a missed one-time schedule",
		Args: []registry.Arg{
			{Name: "name", Type: registry.String, Required: true, Help: "agent name"},
			{Name: "id", Type: registry.String, Required: true, Help: "pending schedule ID"},
			{Name: "action", Flag: "action", Type: registry.String, Required: true, Help: "run or cancel"},
		},
		HTTP: &registry.HTTPRoute{Method: "POST", Path: "/api/agents/{name}/schedules/{id}/resolve"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			a, err := getAgent(c, p.String("name"))
			if err != nil {
				return nil, err
			}
			return c.Schedules.Resolve(p.Ctx, scheduleOwner(a), p.String("id"), p.String("action"))
		},
	})
}
