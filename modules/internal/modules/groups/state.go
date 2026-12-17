package groups

import (
	"maps"
	"path/filepath"
	"slices"

	p "github.com/alekzonder/tariboy/internal/groupproto"
	"github.com/alekzonder/tariboy/sdk/modkit"
	api "github.com/alekzonder/tariboy/sdk/protocol"
)

var (
	invalid  = modkit.Error{Status: 400, Code: "invalid_group", Msg: "invalid group or agent"}
	changed  = modkit.Error{Status: 409, Code: api.CodeAgentChanged, Msg: "agent missing or replaced"}
	conflict = modkit.Error{Status: 409, Code: "group_exists", Msg: "group or directory already exists"}
)

type assignment struct {
	Group       string `json:"group"`
	Incarnation string `json:"incarnation"`
}

type state struct {
	Leads   map[string]p.Member   `json:"leads"`
	Members map[string]assignment `json:"members"`
}

func (s *state) validate() error {
	if s.Leads == nil || s.Members == nil {
		return invalid
	}
	for name, lead := range s.Leads {
		if !api.ValidAgentName(name) {
			return invalid
		}
		if lead == (p.Member{}) {
			continue
		}
		if !api.ValidAgentName(lead.Name) || lead.Incarnation != "" && !api.ValidAgentIncarnation(lead.Incarnation) {
			return invalid
		}
		if a := s.Members[lead.Name]; a.Group == name && a.Incarnation != lead.Incarnation {
			return invalid
		}
	}
	for name, a := range s.Members {
		if _, ok := s.Leads[a.Group]; !ok || !api.ValidAgentName(name) || !api.ValidAgentIncarnation(a.Incarnation) {
			return invalid
		}
	}
	return nil
}

func (s *state) reconcile(live map[string]string) *state {
	next := &state{maps.Clone(s.Leads), maps.Clone(s.Members)}
	for agent, a := range s.Members {
		if live[agent] != a.Incarnation {
			delete(next.Members, agent)
		}
	}
	for group, lead := range s.Leads {
		if lead.Incarnation == "" {
			lead.Incarnation = live[lead.Name]
			next.Leads[group] = lead
		} else if live[lead.Name] != lead.Incarnation {
			next.Leads[group] = p.Member{}
		}
	}
	return next
}

func (s *state) snapshot(dir string) p.Snapshot {
	groups := make([]p.Group, 0, len(s.Leads))
	index := map[string]int{}
	for _, name := range slices.Sorted(maps.Keys(s.Leads)) {
		index[name] = len(groups)
		groups = append(groups, p.Group{Name: name, Lead: s.Leads[name].Name, SharedDir: filepath.Join(dir, "volumes", name, "shared"), Members: []p.Member{}})
	}
	for _, name := range slices.Sorted(maps.Keys(s.Members)) {
		a := s.Members[name]
		g := &groups[index[a.Group]]
		g.Members = append(g.Members, p.Member{Name: name, Incarnation: a.Incarnation})
	}
	return p.Snapshot{Groups: groups}
}

func (s *state) create(r p.Create, live map[string]string) error {
	if !api.ValidAgentName(r.Name) || r.Lead != "" && !api.ValidAgentName(r.Lead) {
		return invalid
	}
	if _, exists := s.Leads[r.Name]; !exists || r.Lead != "" {
		s.Leads[r.Name] = p.Member{Name: r.Lead, Incarnation: live[r.Lead]}
	}
	return nil
}

func (s *state) assign(name string, v p.Member) {
	old := s.Members[v.Name].Group
	if old == name {
		return
	}
	if s.Leads[old] == v {
		s.Leads[old] = p.Member{}
	}
	if name == "" {
		delete(s.Members, v.Name)
		return
	}
	if _, exists := s.Leads[name]; !exists {
		s.Leads[name] = p.Member{}
	}
	s.Members[v.Name] = assignment{name, v.Incarnation}
}

func (s *state) membership(service string, r p.Membership, live map[string]string) error {
	if !api.ValidAgentName(r.Name) {
		return invalid
	}
	v := r.Member
	if v.Incarnation == "" || live[v.Name] != v.Incarnation {
		return changed
	}
	if service == p.AssignService {
		s.assign(r.Name, v)
		return nil
	}
	if s.Members[v.Name].Group != r.Name {
		return modkit.Error{Status: 400, Code: "not_member", Msg: v.Name + " is not a member of " + r.Name}
	}
	if service == p.SetLeadService {
		s.Leads[r.Name] = v
	} else {
		s.assign("", v)
	}
	return nil
}

func (s *state) move(from, to string) error {
	if !api.ValidAgentName(from) || from == to {
		return invalid
	}
	lead, ok := s.Leads[from]
	if !ok {
		return modkit.Error{Status: 404, Code: "not_found", Msg: "group " + from + " not found"}
	}
	if to != "" {
		if !api.ValidAgentName(to) {
			return invalid
		}
		if _, exists := s.Leads[to]; exists {
			return conflict
		}
		s.Leads[to] = lead
	}
	delete(s.Leads, from)
	for agent, a := range s.Members {
		if a.Group != from {
			continue
		}
		if to == "" {
			delete(s.Members, agent)
		} else {
			a.Group = to
			s.Members[agent] = a
		}
	}
	return nil
}
