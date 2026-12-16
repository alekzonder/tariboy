package gateway

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/registry"
)

const coreOwner = "the core"

// surface is what the core and the other active modules own, by owner.
type surface struct {
	paths    map[string]string // command path
	groups   map[string]string // group path
	routes   map[string]string // routeKey of a command or raw route
	agent    map[string]string // routeKey of an agent route
	patterns []string          // command and raw route patterns, for the overlap check
}

func (s *surface) addRoute(method, path, owner string) {
	s.routes[routeKey(method, path)] = owner
	s.patterns = append(s.patterns, method+" "+path)
}

// routeKey identifies a route regardless of its wildcard names.
func routeKey(method, path string) string {
	segs := strings.Split(path, "/")
	for i, seg := range segs {
		if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") {
			segs[i] = "{}"
			if strings.HasSuffix(seg, "...}") {
				segs[i] = "{...}"
			}
		}
	}
	return method + " " + strings.Join(segs, "/")
}

func moduleOwner(name string) string { return "module " + name }

// surfaceExcept collects the surface of the core and of every active module
// but the named one, whose current version a new manifest may replace.
func (g *Gateway) surfaceExcept(name string) *surface {
	cmdOf, groupOf := map[string]string{}, map[string]string{}
	for n, mod := range g.active {
		for _, c := range mod.commands {
			cmdOf[c.Path] = n
		}
		for _, gr := range mod.groups {
			groupOf[gr.Path] = n
		}
	}
	s := &surface{paths: map[string]string{}, groups: map[string]string{}, routes: map[string]string{}, agent: map[string]string{}}
	for _, c := range g.reg.Commands() {
		owner, skip := ownerOf(cmdOf[c.Path], name)
		if skip {
			continue
		}
		s.paths[c.Path] = owner
		if c.HTTP != nil {
			s.addRoute(c.HTTP.Method, c.HTTP.Path, owner)
		}
	}
	for _, gr := range g.reg.Groups() {
		if owner, skip := ownerOf(groupOf[gr.Path], name); !skip {
			s.groups[gr.Path] = owner
		}
	}
	for n, mod := range g.active {
		if n == name {
			continue
		}
		for _, rt := range mod.manifest.API.RawRoutes {
			s.addRoute(rt.Method, rt.Path, moduleOwner(n))
		}
		for _, rt := range mod.manifest.API.AgentRoutes {
			s.agent[routeKey(rt.Method, rt.Path)] = moduleOwner(n)
		}
	}
	return s
}

// ownerOf names the owner of an item registered by module (empty for the
// core) and reports whether the item belongs to the module being replaced.
func ownerOf(module, replacing string) (string, bool) {
	if module == "" {
		return coreOwner, false
	}
	return moduleOwner(module), module == replacing
}

// checkConflicts rejects a manifest whose surface collides with the core or
// another active module.
func (g *Gateway) checkConflicts(m modulehost.Manifest, cmds []dispatch.Command, groups []registry.Group) error {
	s := g.surfaceExcept(m.Name)
	newGroups := map[string]bool{}
	for _, gr := range groups {
		if err := s.checkGroup(gr.Path); err != nil {
			return fmt.Errorf("module %s: %w", m.Name, err)
		}
		newGroups[gr.Path] = true
	}
	var patterns []string
	for _, c := range cmds {
		if err := g.checkCommand(s, c, newGroups); err != nil {
			return fmt.Errorf("module %s: %w", m.Name, err)
		}
		if c.HTTP != nil {
			patterns = append(patterns, c.HTTP.Method+" "+c.HTTP.Path)
		}
	}
	for _, rt := range m.API.RawRoutes {
		if err := g.checkRoute(s, "raw route", rt.Method, rt.Path); err != nil {
			return fmt.Errorf("module %s: %w", m.Name, err)
		}
		patterns = append(patterns, rt.Method+" "+rt.Path)
	}
	for _, rt := range m.API.AgentRoutes {
		key := routeKey(rt.Method, rt.Path)
		if owner, ok := s.agent[key]; ok {
			return fmt.Errorf("module %s: agent route %s %s is already owned by %s", m.Name, rt.Method, rt.Path, owner)
		}
		if g.AgentRouteTaken != nil && g.AgentRouteTaken(rt.Method, rt.Path) {
			return fmt.Errorf("module %s: agent route %s %s is already owned by %s", m.Name, rt.Method, rt.Path, coreOwner)
		}
		s.agent[key] = moduleOwner(m.Name)
	}
	if _, err := buildMux(append(s.patterns, patterns...), nil); err != nil {
		return fmt.Errorf("module %s: %w", m.Name, err)
	}
	return nil
}

func (s *surface) checkGroup(path string) error {
	if owner, ok := s.groups[path]; ok {
		return fmt.Errorf("group %s is already registered by %s", path, owner)
	}
	if owner, ok := s.paths[path]; ok {
		return fmt.Errorf("group %s has the path of a command of %s", path, owner)
	}
	return nil
}

func (g *Gateway) checkCommand(s *surface, c dispatch.Command, newGroups map[string]bool) error {
	if owner, ok := s.paths[c.Path]; ok {
		return fmt.Errorf("command %s is already registered by %s", c.Path, owner)
	}
	if owner, ok := s.groups[c.Path]; ok {
		return fmt.Errorf("command %s has the path of a group of %s", c.Path, owner)
	}
	if newGroups[c.Path] {
		return fmt.Errorf("command %s has the path of one of its groups", c.Path)
	}
	parts := strings.Split(c.Path, ".")
	for i := 1; i < len(parts); i++ {
		parent := strings.Join(parts[:i], ".")
		if _, ok := s.groups[parent]; !ok && !newGroups[parent] {
			return fmt.Errorf("command %s: parent group %s is not registered", c.Path, parent)
		}
	}
	if c.HTTP == nil {
		return nil
	}
	if err := checkQueryArgs(c); err != nil {
		return err
	}
	return g.checkRoute(s, "command "+c.Path+" route", c.HTTP.Method, c.HTTP.Path)
}

// checkQueryArgs rejects a GET or DELETE command with an argument named token:
// its arguments come from the query, and the gateway drops the token query
// parameter because it may carry the daemon's bearer token.
func checkQueryArgs(c dispatch.Command) error {
	if c.HTTP.Method != http.MethodGet && c.HTTP.Method != http.MethodDelete {
		return nil
	}
	for _, a := range c.Args {
		if a.Name == queryTokenParam {
			return fmt.Errorf("command %s: a %s command cannot take an argument named %s", c.Path, c.HTTP.Method, queryTokenParam)
		}
	}
	return nil
}

// checkRoute rejects a route the registry, another module or the server's own
// routes already serve, and records it so the manifest cannot repeat it.
func (g *Gateway) checkRoute(s *surface, what, method, path string) error {
	key := routeKey(method, path)
	if owner, ok := s.routes[key]; ok {
		return fmt.Errorf("%s %s %s is already owned by %s", what, method, path, owner)
	}
	if g.taken != nil && g.taken(method, path) {
		return fmt.Errorf("%s %s %s is already owned by %s", what, method, path, coreOwner)
	}
	s.routes[key] = "the same manifest"
	return nil
}

// buildMux makes a route table. patterns get a placeholder handler; fill adds
// real ones. Overlapping patterns, which http.ServeMux rejects with a panic,
// are returned as an error.
func buildMux(patterns []string, fill func(handle func(pattern string, h http.Handler))) (mux *http.ServeMux, err error) {
	mux = http.NewServeMux()
	defer func() {
		if p := recover(); p != nil {
			first, _, _ := strings.Cut(fmt.Sprint(p), "\n")
			mux, err = nil, fmt.Errorf("route overlaps a route of the core or another module: %s", first)
		}
	}()
	for _, p := range patterns {
		mux.Handle(p, http.NotFoundHandler())
	}
	if fill != nil {
		fill(mux.Handle)
	}
	return mux, nil
}
