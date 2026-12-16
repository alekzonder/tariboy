package gateway

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/registry"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// DefaultCommandTimeout bounds one proxied command call.
const DefaultCommandTimeout = 30 * time.Second

// moduleHost is the host of every request sent to a Backend; the backend
// picks the module by name, not by host.
const moduleHost = "module"

// Gateway serves the commands, routes and services of active modules.
// Activate and Deactivate may run while it serves requests.
type Gateway struct {
	reg      *dispatch.Registry
	backend  Backend
	operator func() string
	log      *slog.Logger
	taken    func(method, path string) bool

	// CommandTimeout normally bounds a command call and the wait for the response
	// headers of a raw route; a raw route's body then streams without a limit.
	// Set it before the gateway serves requests.
	CommandTimeout time.Duration

	// AgentTimeout bounds the wait for the response headers of an agent route;
	// the body then streams without a limit. Set it before the gateway serves
	// requests.
	AgentTimeout time.Duration

	// ServiceTimeout bounds a service call through the end of its response
	// body. Set it before the gateway serves requests.
	ServiceTimeout time.Duration

	// AgentRouteTaken reports whether the core serves method and path on the
	// agents' tools socket (agentapi.CoreRouteTaken); Activate rejects such an
	// agent route. Nil skips the check. Set it before Activate.
	AgentRouteTaken func(method, path string) bool

	mu     sync.Mutex // serializes Activate and Deactivate
	active map[string]*module
	routes atomic.Pointer[routeTable]
	agent  atomic.Pointer[agentTable]
}

// module is the registered surface of one active module.
type module struct {
	revision string
	manifest modulehost.Manifest
	commands []dispatch.Command
	groups   []registry.Group
}

// routeTable is the operator route table of the active modules.
type routeTable struct {
	mux *http.ServeMux
	// stream holds the patterns of the raw routes declared with stream.
	stream map[string]bool
}

// routeHandler is the handler of every route of the table. Handler on the mux
// returns it for a request that the route itself will answer, and something
// else (a redirect, not found) for a request that it will not.
type routeHandler struct {
	http.Handler
	stream bool
}

// match asks the mux what it will do with r. served is the route's handler
// when the route itself answers r, nil when the mux answers with a redirect or
// an error; pattern is what the mux matched, empty when nothing matched.
func (t *routeTable) match(r *http.Request) (served *routeHandler, pattern string) {
	h, pattern := t.mux.Handler(r)
	rh, _ := h.(*routeHandler)
	return rh, pattern
}

// queryToken reports whether r may carry the daemon token as ?token=: a GET
// request that a stream route itself answers. A redirect never qualifies,
// since its Location repeats the query.
func (t *routeTable) queryToken(r *http.Request) bool {
	rh, _ := t.match(r)
	return rh != nil && rh.stream && r.Method == http.MethodGet
}

// originCheck reports whether r needs the Origin check of stream routes. It
// fails closed: a request that a stream route serves needs it for any method,
// and so does one matched to a stream pattern that the mux answers otherwise.
func (t *routeTable) originCheck(r *http.Request) bool {
	rh, pattern := t.match(r)
	if rh != nil {
		return rh.stream
	}
	return t.stream[pattern]
}

// moduleAgentRoute is an agent route of an active module.
type moduleAgentRoute struct {
	pinned bool
	Module string
	Route  modproto.AgentRoute
}

// New returns a gateway that registers module commands in reg and sends
// requests through backend. operator returns the principal of the operator,
// for example "user:customer". taken reports whether the server itself serves a
// route outside the registry (api.Server.RouteTaken); nil skips that check.
func New(reg *dispatch.Registry, backend Backend, operator func() string, log *slog.Logger, taken func(method, path string) bool) *Gateway {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Gateway{
		reg: reg, backend: backend, operator: operator, log: log, taken: taken,
		CommandTimeout: DefaultCommandTimeout,
		AgentTimeout:   DefaultAgentTimeout,
		ServiceTimeout: DefaultServiceTimeout,
		active:         map[string]*module{},
	}
}

// Activate registers the commands and groups of m and starts serving its
// command and raw routes. It rejects, changing nothing, a command path, group,
// route, raw route or agent route that the core or another active module
// already owns. A module that is already active is replaced, but only when the
// new manifest is accepted.
func (g *Gateway) Activate(m modulehost.Manifest) error {
	cmds, groups, err := RegistryCommands(m)
	if err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.checkConflicts(m, cmds, groups); err != nil {
		return err
	}
	old := g.active[m.Name]
	if old != nil {
		g.unregister(old)
		delete(g.active, m.Name)
	}
	m.State.OperatorDeadlines = maps.Clone(m.State.OperatorDeadlines)
	next := &module{manifest: m, commands: cmds, groups: groups}
	if m.State.UIActive != nil {
		next.revision = rand.Text()
	}
	if err := g.register(next); err != nil {
		if old != nil && g.register(old) == nil {
			g.active[m.Name] = old
		}
		g.rebuild()
		return fmt.Errorf("module %s: %w", m.Name, err)
	}
	g.active[m.Name] = next
	g.rebuild()
	return nil
}

// Deactivate unregisters the commands and groups of the named module and
// stops serving its routes. An unknown name is a no-op.
func (g *Gateway) Deactivate(name string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	mod, ok := g.active[name]
	if !ok {
		return
	}
	g.unregister(mod)
	delete(g.active, name)
	g.rebuild()
}

// register adds mod's groups and commands to the registry, all or nothing.
func (g *Gateway) register(mod *module) error {
	var groups, cmds []string
	undo := func() {
		for _, p := range cmds {
			g.reg.Unregister(p)
		}
		for _, p := range groups {
			g.reg.UnregisterGroup(p)
		}
	}
	for _, gr := range mod.groups {
		if err := g.reg.RegisterGroup(gr.Path, gr.Summary); err != nil {
			undo()
			return err
		}
		groups = append(groups, gr.Path)
	}
	for _, c := range mod.commands {
		if err := g.reg.Register(c); err != nil {
			undo()
			return err
		}
		cmds = append(cmds, c.Path)
	}
	return nil
}

func (g *Gateway) unregister(mod *module) {
	for _, c := range mod.commands {
		g.reg.Unregister(c.Path)
	}
	for _, gr := range mod.groups {
		g.reg.UnregisterGroup(gr.Path)
	}
}

// rebuild swaps in a route table of the active modules.
func (g *Gateway) rebuild() {
	stream := map[string]bool{}
	mux, err := buildMux(nil, func(handle func(pattern string, h http.Handler)) {
		for _, name := range g.activeNames() {
			m := g.active[name].manifest
			for _, c := range g.active[name].commands {
				if c.HTTP != nil {
					pattern := c.HTTP.Method + " " + c.HTTP.Path
					policy := commandDeadline(m, pattern, c)
					handle(pattern, &routeHandler{Handler: g.serveCommand(c, policy)})
				}
			}
			for _, rt := range m.API.RawRoutes {
				pattern := rt.Method + " " + rt.Path
				caller := !rt.Stream && m.State.OperatorDeadlines[pattern] == modproto.DeadlineCaller
				handle(pattern, &routeHandler{Handler: g.serveRaw(name, caller), stream: rt.Stream})
				if rt.Stream {
					stream[pattern] = true
				}
			}
		}
	})
	if err != nil { // checkConflicts admits no overlapping routes
		g.log.Error("module route table", "err", err)
		return
	}
	g.routes.Store(&routeTable{mux: mux, stream: stream})
	g.rebuildAgent()
}

func (g *Gateway) activeNames() []string {
	names := make([]string, 0, len(g.active))
	for name := range g.active {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// agentRoutes lists the agent routes of the active modules, by module name.
func (g *Gateway) agentRoutes() []moduleAgentRoute {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []moduleAgentRoute
	for _, name := range g.activeNames() {
		for _, rt := range g.active[name].manifest.API.AgentRoutes {
			out = append(out, moduleAgentRoute{Module: name, Route: rt})
		}
	}
	return out
}

// ServeGateway serves r when it is a command or raw route of an active module
// and reports whether it did; it writes nothing otherwise.
func (g *Gateway) ServeGateway(w http.ResponseWriter, r *http.Request) bool {
	return g.ServeGuarded(w, r, func(bool) bool { return true })
}

// ServeGuarded serves r like ServeGateway, but calls before once the route is
// matched and before the module is called, with whether the matched route is a
// stream route (see StreamRoute). When before returns false the request is
// over: ServeGuarded reports true and before has written the answer. The
// decision and the serving use one route table, so a module activated
// meanwhile cannot turn a request that before saw as plain into a stream.
// It implements api.Gateway.
func (g *Gateway) ServeGuarded(w http.ResponseWriter, r *http.Request, before func(stream bool) bool) bool {
	t := g.routes.Load()
	if t == nil {
		return false
	}
	if _, pattern := t.match(r); pattern == "" {
		return false
	}
	if !before(t.originCheck(r)) {
		return true
	}
	t.mux.ServeHTTP(w, r) // matches again to set the path values
	return true
}

// StreamRoute reports whether r is a raw route of an active module declared
// with stream. It implements api.Gateway.
func (g *Gateway) StreamRoute(r *http.Request) bool {
	t := g.routes.Load()
	if t == nil {
		return false
	}
	return t.queryToken(r)
}

// ServeHTTP is ServeGateway that answers 404 not_found for a route of no
// active module.
func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !g.ServeGateway(w, r) {
		api.WriteErr(w, http.StatusNotFound, "not_found", "unknown route "+r.Method+" "+r.URL.Path)
	}
}

func (g *Gateway) principal() string {
	if g.operator == nil {
		return ""
	}
	return g.operator()
}

func commandDeadline(m modulehost.Manifest, pattern string, cmd dispatch.Command) modproto.OperatorDeadline {
	policy := m.State.OperatorDeadlines[pattern]
	if policy != modproto.DeadlineWait {
		return policy
	}
	// Bind preserves undeclared fields, so a true value alone is insufficient.
	if m.HasPermission(modproto.PermOperationsWrite) && slices.ContainsFunc(cmd.Args, func(arg registry.Arg) bool {
		return arg.Name == "wait" && arg.Type == registry.Bool && arg.Schema == nil
	}) {
		return policy
	}
	return ""
}

// serveCommand validates the arguments as the daemon does for its own
// commands, calls POST /commands/<path> on the module and copies its status,
// Content-Type and body unchanged.
func (g *Gateway) serveCommand(cmd dispatch.Command, policy modproto.OperatorDeadline) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// The query token may be the daemon's bearer token; it never becomes
		// a parameter.
		raw, ok := api.RequestParams(cmd, w, withoutQueryToken(r))
		if !ok {
			return
		}
		g.DispatchCommand(w, r.Context(), cmd, raw, policy)
	}
}

// DispatchCommand binds and forwards a registered module command for either
// the operator HTTP handler or a host-authorized callback.
func (g *Gateway) DispatchCommand(w http.ResponseWriter, ctx context.Context, cmd dispatch.Command, raw map[string]any, policy modproto.OperatorDeadline) {
	g.dispatchCommand(w, ctx, cmd, raw, policy, commandTarget{})
}

type commandTarget struct {
	current  func() bool
	mutation bool
	maxReply int64
}

// DispatchBundledCommand takes the command and its binding from the same
// verified registration that must still own the socket after dialing.
func (g *Gateway) DispatchBundledCommand(w http.ResponseWriter, ctx context.Context, path string, raw map[string]any, policy bundled.CommandPolicy) {
	g.mu.Lock()
	m := g.active[policy.Owner]
	g.mu.Unlock()
	current := func() bool { return ctx.Err() == nil && g.currentService(m) }
	if m != nil && m.manifest.State.TrustedService && m.manifest.State.ServiceLife != nil && current() {
		for _, cmd := range m.commands {
			if cmd.Path == path && cmd.Module == policy.Owner {
				g.dispatchCommand(w, ctx, cmd, raw, "", commandTarget{current: current, mutation: policy.Mutation})
				return
			}
		}
	}
	api.WriteError(w, g.log, path, unavailable(policy.Owner))
}

func (g *Gateway) dispatchCommand(w http.ResponseWriter, ctx context.Context, cmd dispatch.Command, raw map[string]any, policy modproto.OperatorDeadline, target commandTarget) {
	name := cmd.Module
	params, err := registry.Bind(cmd, raw)
	if err != nil {
		api.WriteError(w, g.log, cmd.Path, err)
		return
	}
	body, err := json.Marshal(map[string]any{"params": params})
	if err != nil {
		api.WriteError(w, g.log, cmd.Path, err)
		return
	}
	callerDeadline := policy == modproto.DeadlineCaller || policy == modproto.DeadlineWait && params.Bool("wait")
	if !callerDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, g.CommandTimeout)
		defer cancel()
	}
	status, header, out, err := g.callCommand(ctx, name, cmd.Path, body, target)
	if err != nil {
		g.log.Warn("module command failed", "module", name, "command", cmd.Path, "err", err)
		api.WriteError(w, g.log, cmd.Path, unavailable(name))
		return
	}
	if ct := header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(status)
	_, _ = w.Write(out)
}

// callCommand sends one command call and reads the whole answer under ctx.
func (g *Gateway) callCommand(ctx context.Context, name, path string, body []byte, dest commandTarget) (int, http.Header, []byte, error) {
	target := "http://" + moduleHost + "/commands/" + url.PathEscape(path)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	setOperatorIdentity(req.Header, g.principal())
	var resp *http.Response
	if dest.current == nil {
		resp, err = g.backend.Do(name, req)
	} else {
		backend, ok := g.backend.(publicBackend)
		if !ok {
			return 0, nil, nil, unavailable(name)
		}
		req.GetBody = nil
		resp, err = backend.doPublic(name, req, dest.current)
	}
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	var reader io.Reader = resp.Body
	if dest.maxReply > 0 {
		reader = io.LimitReader(reader, dest.maxReply+1)
	}
	out, err := io.ReadAll(reader)
	if dest.maxReply > 0 && int64(len(out)) > dest.maxReply {
		return 0, nil, nil, unavailable(name)
	}
	if err != nil {
		return 0, nil, nil, err
	}
	committed := dest.mutation && resp.StatusCode >= 200 && resp.StatusCode < 300
	if dest.current != nil && !committed && (ctx.Err() != nil || !dest.current()) {
		return 0, nil, nil, unavailable(name)
	}
	return resp.StatusCode, resp.Header, out, nil
}

// serveRaw reverse-proxies a raw route with the same method, path and query
// (less the token parameter) and flushes the response as it streams.
func (g *Gateway) serveRaw(name string, callerDeadline bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxy := &httputil.ReverseProxy{
			Rewrite: func(pr *httputil.ProxyRequest) {
				pr.Out.URL.Scheme, pr.Out.URL.Host, pr.Out.Host = "http", moduleHost, moduleHost
				dropQueryToken(pr.Out.URL)
				setOperatorIdentity(pr.Out.Header, g.principal())
			},
			Transport:     backendTransport{backend: g.backend, module: name, timeout: g.CommandTimeout, callerDeadline: callerDeadline},
			FlushInterval: -1,
			ErrorLog:      slog.NewLogLogger(g.log.Handler(), slog.LevelWarn),
			ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
				g.log.Warn("module route failed", "module", name, "route", r.Method+" "+r.URL.Path, "err", err)
				api.WriteError(w, g.log, name, unavailable(name))
			},
		}
		proxy.ServeHTTP(w, r)
	})
}
