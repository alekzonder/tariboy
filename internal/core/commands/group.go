package commands

import (
	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/groups"
	"github.com/alekzonder/tariboy/internal/core/registry"
)

// compile-time: the daemon's provisioner satisfies the control interface.
var _ dispatch.GroupControl = (*groups.Provisioner)(nil)

func requireGroups(c *dispatch.Ctx) (dispatch.GroupControl, error) {
	if c.Groups == nil {
		return nil, api.UserError{Code: "no_group_control", Msg: "group control is not available"}
	}
	return c.Groups, nil
}

func checkGroupName(name string) error {
	if !agent.ValidName(name) {
		return api.UserError{Code: "bad_name", Msg: "invalid group name " + name}
	}
	return nil
}

func groupCreate() dispatch.Command {
	return registry.WithResult[GroupView](dispatch.Command{
		Path:    "group.create",
		Summary: "Create (or update) a group with an optional lead",
		Args: []registry.Arg{
			{Name: "name", Type: registry.String, Required: true, Help: "group name"},
			{Name: "lead", Flag: "lead", Short: "l", Type: registry.String, Help: "lead member name"},
		},
		HTTP: &registry.HTTPRoute{Method: "POST", Path: "/api/groups"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			gc, err := requireGroups(c)
			if err != nil {
				return nil, err
			}
			name := p.String("name")
			if err := checkGroupName(name); err != nil {
				return nil, err
			}
			res, err := gc.Create(name, p.String("lead"))
			if err != nil {
				return nil, api.UserError{Code: "create_failed", Msg: err.Error()}
			}
			return groupViewFrom(res), nil
		},
	})
}

func groupLs() dispatch.Command {
	return registry.WithResult[GroupList](dispatch.Command{
		Path:    "group.ls",
		Summary: "List groups (name/lead/member count)",
		HTTP:    &registry.HTTPRoute{Method: "GET", Path: "/api/groups"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			gc, err := requireGroups(c)
			if err != nil {
				return nil, err
			}
			list, err := gc.List()
			if err != nil {
				return nil, err
			}
			rows := make([]GroupRow, 0, len(list))
			for _, row := range list {
				name, _ := row["name"].(string)
				lead, _ := row["lead"].(string)
				members, _ := row["members"].(int)
				rows = append(rows, GroupRow{Name: name, Lead: lead, Members: members})
			}
			return GroupList{Groups: rows, Count: len(rows)}, nil
		},
	})
}

func groupInspect() dispatch.Command {
	return registry.WithResult[GroupView](dispatch.Command{
		Path:    "group.inspect",
		Summary: "Show a group's lead, members, mail address and shared dir",
		Args:    []registry.Arg{{Name: "name", Type: registry.String, Required: true, Help: "group name"}},
		HTTP:    &registry.HTTPRoute{Method: "GET", Path: "/api/groups/{name}"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			gc, err := requireGroups(c)
			if err != nil {
				return nil, err
			}
			name := p.String("name")
			if err := checkGroupName(name); err != nil {
				return nil, err
			}
			res, err := gc.Inspect(name)
			if err != nil {
				return nil, api.UserError{Code: "not_found", Msg: "group " + name + " not found"}
			}
			return groupViewFrom(res), nil
		},
	})
}

func groupRm() dispatch.Command {
	return registry.WithResult[GroupRemoveResult](dispatch.Command{
		Path:    "group.rm",
		Summary: "Remove a group (detach members; --volumes drops the shared dir)",
		Args: []registry.Arg{
			{Name: "name", Type: registry.String, Required: true, Help: "group name"},
			{Name: "volumes", Flag: "volumes", Short: "v", Type: registry.Bool, Help: "also delete the shared dir"},
		},
		HTTP: &registry.HTTPRoute{Method: "DELETE", Path: "/api/groups/{name}"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			gc, err := requireGroups(c)
			if err != nil {
				return nil, err
			}
			name := p.String("name")
			if err := checkGroupName(name); err != nil {
				return nil, err
			}
			if err := gc.Remove(name, p.Bool("volumes")); err != nil {
				return nil, api.UserError{Code: "rm_failed", Msg: err.Error()}
			}
			return GroupRemoveResult{Removed: name, Volumes: p.Bool("volumes")}, nil
		},
	})
}

func groupAssign() dispatch.Command {
	return registry.WithResult[GroupAssignment](dispatch.Command{
		Path:    "group.assign",
		Summary: "Assign an agent to a group (empty group leaves)",
		Args: []registry.Arg{
			{Name: "name", Type: registry.String, Required: true, Help: "group name"},
			{Name: "agent", Type: registry.String, Required: true, Help: "agent name"},
		},
		HTTP: &registry.HTTPRoute{Method: "POST", Path: "/api/groups/{name}/assign"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			gc, err := requireGroups(c)
			if err != nil {
				return nil, err
			}
			name := p.String("name")
			if err := checkGroupName(name); err != nil {
				return nil, err
			}
			if err := gc.Assign(p.String("agent"), name); err != nil {
				return nil, api.UserError{Code: "assign_failed", Msg: err.Error()}
			}
			return GroupAssignment{Agent: p.String("agent"), Group: name}, nil
		},
	})
}

func groupRename() dispatch.Command {
	return registry.WithResult[GroupView](dispatch.Command{
		Path: "group.rename", Summary: "Rename a group without deleting its agents",
		Args: []registry.Arg{{Name: "name", Type: registry.String, Required: true}, {Name: "new_name", Type: registry.String, Required: true}},
		HTTP: &registry.HTTPRoute{Method: "PATCH", Path: "/api/groups/{name}/name"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			gc, err := requireGroups(c)
			if err != nil {
				return nil, err
			}
			oldName, newName := p.String("name"), p.String("new_name")
			if err := checkGroupName(oldName); err != nil {
				return nil, err
			}
			if err := checkGroupName(newName); err != nil {
				return nil, err
			}
			if err := gc.Rename(oldName, newName); err != nil {
				return nil, api.UserError{Code: "rename_failed", Msg: err.Error()}
			}
			return inspectGroupView(gc, newName)
		},
	})
}

func groupLeadSet() dispatch.Command {
	return registry.WithResult[GroupView](dispatch.Command{
		Path: "group.lead.set", Summary: "Set a group's lead to a current member",
		Args: []registry.Arg{{Name: "name", Type: registry.String, Required: true}, {Name: "lead", Type: registry.String, Required: true}},
		HTTP: &registry.HTTPRoute{Method: "PATCH", Path: "/api/groups/{name}/lead"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			gc, err := requireGroups(c)
			if err != nil {
				return nil, err
			}
			name, lead := p.String("name"), p.String("lead")
			if err := checkGroupName(name); err != nil {
				return nil, err
			}
			if !agent.ValidName(lead) {
				return nil, api.UserError{Code: "bad_lead", Msg: "invalid lead name"}
			}
			if err := gc.ChangeLead(name, lead); err != nil {
				return nil, api.UserError{Code: "lead_failed", Msg: err.Error()}
			}
			return inspectGroupView(gc, name)
		},
	})
}

func groupMemberRm() dispatch.Command {
	return registry.WithResult[GroupAssignment](dispatch.Command{
		Path: "group.member.rm", Summary: "Remove an agent from a group without deleting it",
		Args: []registry.Arg{{Name: "name", Type: registry.String, Required: true}, {Name: "agent", Type: registry.String, Required: true}},
		HTTP: &registry.HTTPRoute{Method: "DELETE", Path: "/api/groups/{name}/members/{agent}"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			gc, err := requireGroups(c)
			if err != nil {
				return nil, err
			}
			name, agentName := p.String("name"), p.String("agent")
			if err := checkGroupName(name); err != nil {
				return nil, err
			}
			view, err := gc.Inspect(name)
			if err != nil {
				return nil, api.UserError{Code: "not_found", Msg: err.Error()}
			}
			member := false
			if members, ok := view["members"].([]string); ok {
				for _, candidate := range members {
					if candidate == agentName {
						member = true
						break
					}
				}
			}
			if !member {
				return nil, api.UserError{Code: "not_member", Msg: agentName + " is not a member of " + name}
			}
			if err := gc.Assign(agentName, ""); err != nil {
				return nil, api.UserError{Code: "remove_member_failed", Msg: err.Error()}
			}
			return GroupAssignment{Agent: agentName, Group: ""}, nil
		},
	})
}

// inspectGroupView returns the group's view after a change; an inspect
// failure is returned as it is.
func inspectGroupView(gc dispatch.GroupControl, name string) (GroupView, error) {
	view, err := gc.Inspect(name)
	if err != nil {
		return GroupView{}, err
	}
	return groupViewFrom(view), nil
}
