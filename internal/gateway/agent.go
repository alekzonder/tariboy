package gateway

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/internal/agentapi"
	"github.com/alekzonder/tariboy/internal/api"
	"github.com/alekzonder/tariboy/internal/imagecontract"
	"github.com/alekzonder/tariboy/internal/modproto"
)

// DefaultAgentTimeout bounds the wait for the response headers of one proxied
// agent route call.
const DefaultAgentTimeout = 30 * time.Second

// agentTable is the route table of the agent routes of the active modules.
type agentTable struct {
	mux     *http.ServeMux
	targets map[string]moduleAgentRoute // by mux pattern
}

// rebuildAgent swaps in a table of the agent routes of the active modules.
// The caller holds g.mu.
func (g *Gateway) rebuildAgent() {
	t := &agentTable{targets: map[string]moduleAgentRoute{}}
	var patterns []string
	for _, name := range g.activeNames() {
		for _, rt := range g.active[name].manifest.API.AgentRoutes {
			p := rt.Method + " " + rt.Path
			patterns = append(patterns, p)
			t.targets[p] = moduleAgentRoute{Module: name, Route: rt}
		}
	}
	mux, err := buildMux(patterns, nil)
	if err != nil { // checkConflicts admits no overlapping routes
		g.log.Error("module agent route table", "err", err)
		return
	}
	t.mux = mux
	g.agent.Store(t)
}

// ServeAgent returns the handler of module routes for the tools socket of one
// agent, with the id of its current iteration ("" for none). The handler
// serves r when it is an agent route of an active module, or when it is under
// the path prefix of a module capability (imagecontract.ModuleCapabilityRoutes)
// whose module is not running, and reports whether it did; it writes nothing
// otherwise. has is the capability check of the tools server. It fits
// agentapi.Deps.ModuleRoute.
func (g *Gateway) ServeAgent(agent, iteration string) func(w http.ResponseWriter, r *http.Request, has func(capability string) bool) bool {
	return func(w http.ResponseWriter, r *http.Request, has func(capability string) bool) bool {
		if t := g.agent.Load(); t != nil && t.mux != nil {
			if _, pattern := t.mux.Handler(r); pattern != "" {
				if target, ok := t.targets[pattern]; ok {
					g.serveAgentRoute(w, r, target, agent, iteration, has)
					return true
				}
			}
		}
		for capability, prefix := range imagecontract.ModuleCapabilityRoutes {
			if strings.HasPrefix(r.URL.Path, prefix) {
				if !has(capability) {
					agentapi.WritePluginDisabled(w, capability)
					return true
				}
				api.WriteError(w, g.log, capability, api.UserError{
					Code: modproto.CodeModuleUnavailable, Status: http.StatusServiceUnavailable,
					Msg: fmt.Sprintf("capability %s is provided by module %s, which is not installed or not running", capability, capability),
				})
				return true
			}
		}
		return false
	}
}

func (g *Gateway) serveAgentRoute(w http.ResponseWriter, r *http.Request, t moduleAgentRoute, agent, iteration string, has func(string) bool) {
	if !has(t.Route.Capability) {
		agentapi.WritePluginDisabled(w, t.Route.Capability)
		return
	}
	name := t.Module
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme, pr.Out.URL.Host, pr.Out.Host = "http", moduleHost, moduleHost
			setAgentIdentity(pr.Out.Header, agent, iteration)
		},
		Transport:     backendTransport{backend: g.backend, module: name, timeout: g.AgentTimeout},
		FlushInterval: -1,
		ErrorLog:      slog.NewLogLogger(g.log.Handler(), slog.LevelWarn),
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			g.log.Warn("module agent route failed", "module", name, "route", r.Method+" "+r.URL.Path, "err", err)
			api.WriteError(w, g.log, name, unavailable(name))
		},
	}
	proxy.ServeHTTP(w, r)
}
