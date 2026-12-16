package commands

import (
	"errors"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/groupproto"
)

func groupMember(c *dispatch.Ctx, name string) (groupproto.Member, error) {
	a, err := agentStore(c).ModuleAgent(name)
	if errors.Is(err, agent.ErrNotFound) {
		return groupproto.Member{}, api.UserError{Status: 404, Code: "not_found", Msg: "agent " + name + " not found"}
	}
	if err != nil {
		return groupproto.Member{}, err
	}
	return groupproto.Member{Name: name, Incarnation: a.ModuleView().Incarnation}, nil
}

func groupView(s groupproto.Snapshot, name string, err error) (GroupView, error) {
	if err != nil {
		return GroupView{}, err
	}
	for _, g := range s.Groups {
		if g.Name == name {
			members := make([]string, 0, len(g.Members))
			for _, m := range g.Members {
				members = append(members, m.Name)
			}
			return GroupView{Name: name, Lead: g.Lead, Members: members, Broadcast: "group:" + name, SharedDir: g.SharedDir}, nil
		}
	}
	return GroupView{}, api.UserError{Status: 404, Code: "not_found", Msg: "group " + name + " not found"}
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
			name := p.String("name")
			if err := checkGroupName(name); err != nil {
				return nil, err
			}
			s, err := c.GroupServices.Create(p.Ctx, name, p.String("lead"))
			return groupView(s, name, err)
		},
	})
}

func groupLs() dispatch.Command {
	return registry.WithResult[GroupList](dispatch.Command{
		Path:    "group.ls",
		Summary: "List groups (name/lead/member count)",
		HTTP:    &registry.HTTPRoute{Method: "GET", Path: "/api/groups"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			s, err := c.GroupServices.Snapshot(p.Ctx)
			if err != nil {
				return nil, err
			}
			rows := make([]GroupRow, 0, len(s.Groups))
			for _, g := range s.Groups {
				rows = append(rows, GroupRow{Name: g.Name, Lead: g.Lead, Members: len(g.Members)})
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
			name := p.String("name")
			if err := checkGroupName(name); err != nil {
				return nil, err
			}
			s, err := c.GroupServices.Snapshot(p.Ctx)
			return groupView(s, name, err)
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
			name := p.String("name")
			if err := checkGroupName(name); err != nil {
				return nil, err
			}
			if _, err := c.GroupServices.Remove(p.Ctx, name, p.Bool("volumes")); err != nil {
				return nil, err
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
			name := p.String("name")
			if err := checkGroupName(name); err != nil {
				return nil, err
			}
			member, err := groupMember(c, p.String("agent"))
			if err != nil {
				return nil, err
			}
			if _, err := c.GroupServices.Assign(p.Ctx, name, member); err != nil {
				return nil, err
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
			oldName, newName := p.String("name"), p.String("new_name")
			if err := checkGroupName(oldName); err != nil {
				return nil, err
			}
			if err := checkGroupName(newName); err != nil {
				return nil, err
			}
			s, err := c.GroupServices.Rename(p.Ctx, oldName, newName)
			return groupView(s, newName, err)
		},
	})
}

func groupLeadSet() dispatch.Command {
	return registry.WithResult[GroupView](dispatch.Command{
		Path: "group.lead.set", Summary: "Set a group's lead to a current member",
		Args: []registry.Arg{{Name: "name", Type: registry.String, Required: true}, {Name: "lead", Type: registry.String, Required: true}},
		HTTP: &registry.HTTPRoute{Method: "PATCH", Path: "/api/groups/{name}/lead"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			name, lead := p.String("name"), p.String("lead")
			if err := checkGroupName(name); err != nil {
				return nil, err
			}
			if !agent.ValidName(lead) {
				return nil, api.UserError{Code: "bad_lead", Msg: "invalid lead name"}
			}
			member, err := groupMember(c, lead)
			if err != nil {
				return nil, err
			}
			s, err := c.GroupServices.SetLead(p.Ctx, name, member)
			return groupView(s, name, err)
		},
	})
}

func groupMemberRm() dispatch.Command {
	return registry.WithResult[GroupAssignment](dispatch.Command{
		Path: "group.member.rm", Summary: "Remove an agent from a group without deleting it",
		Args: []registry.Arg{{Name: "name", Type: registry.String, Required: true}, {Name: "agent", Type: registry.String, Required: true}},
		HTTP: &registry.HTTPRoute{Method: "DELETE", Path: "/api/groups/{name}/members/{agent}"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			name, agentName := p.String("name"), p.String("agent")
			if err := checkGroupName(name); err != nil {
				return nil, err
			}
			member, err := groupMember(c, agentName)
			if err != nil {
				return nil, err
			}
			if _, err := c.GroupServices.Leave(p.Ctx, name, member); err != nil {
				return nil, err
			}
			return GroupAssignment{Agent: agentName, Group: ""}, nil
		},
	})
}
