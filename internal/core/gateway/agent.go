package gateway

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/agentapi"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/imagecontract"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// DefaultAgentTimeout bounds the wait for the response headers of one proxied
// agent route call.
const DefaultAgentTimeout = 30 * time.Second

// agentTable is the route table of the agent routes of the active modules.
type agentTable struct {
	mux     *http.ServeMux
	targets map[string]moduleAgentRoute // by mux pattern
	// capabilities are the capabilities the active modules declare.
	capabilities      map[string]bool
	pinnedAssessments bool
}

// rebuildAgent swaps in a table of the agent routes of the active modules.
// The caller holds g.mu.
func (g *Gateway) rebuildAgent() {
	t := &agentTable{targets: map[string]moduleAgentRoute{}, capabilities: map[string]bool{}}
	var patterns []string
	for _, name := range g.activeNames() {
		m := g.active[name].manifest
		if m.PinnedAssessments() {
			t.pinnedAssessments = true
		}
		for _, c := range m.Capabilities {
			t.capabilities[c] = true
		}
		for _, rt := range m.API.AgentRoutes {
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
// the path prefix of a module capability (imagecontract.ModuleCapabilityRoutes),
// and reports whether it did; it writes nothing otherwise. Under such a prefix
// a request no declared route matches is the tools socket's 404 not_found
// while a module that declares the capability is active, and 503
// module_unavailable while none is. has is the capability check of the tools
// server. It fits agentapi.Deps.ModuleRoute.
func (g *Gateway) ServeAgent(agent, iteration string) func(w http.ResponseWriter, r *http.Request, has func(capability string) bool) bool {
	return func(w http.ResponseWriter, r *http.Request, has func(capability string) bool) bool {
		t := g.agent.Load()
		if t != nil && t.mux != nil {
			if _, pattern := t.mux.Handler(r); pattern != "" {
				if target, ok := t.targets[pattern]; ok {
					read := t.pinnedAssessments && target.Module == "assessments" && assessmentRead(r)
					if !read && !has(target.Route.Capability) {
						agentapi.WritePluginDisabled(w, target.Route.Capability)
						return true
					}
					g.serveAgentRoute(w, r, target, agent, iteration)
					return true
				}
			}
		}
		for capability, prefix := range imagecontract.ModuleCapabilityRoutes {
			if strings.HasPrefix(r.URL.Path, prefix) {
				g.serveCapabilityPrefix(w, r, t, capability, has)
				return true
			}
		}
		return false
	}
}

// Every agent may read assessments, even without the write capability.
// Check the method explicitly because ServeMux matches HEAD to GET.
func assessmentRead(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	id, show := strings.CutPrefix(r.URL.Path, "/tools/assessment/show/")
	return r.URL.Path == "/tools/assessment/ls" || (show && id != "" && !strings.Contains(id, "/"))
}

// serveCapabilityPrefix answers a request under the path prefix of a module
// capability that no active route matched.
func (g *Gateway) serveCapabilityPrefix(w http.ResponseWriter, r *http.Request, t *agentTable, capability string, has func(string) bool) {
	switch {
	case !assessmentRead(r) && !has(capability):
		agentapi.WritePluginDisabled(w, capability)
	case t != nil && t.capabilities[capability]:
		agentapi.WriteUnknownRoute(w, r)
	default:
		api.WriteError(w, g.log, capability, api.UserError{
			Code: modproto.CodeModuleUnavailable, Status: http.StatusServiceUnavailable,
			Msg: fmt.Sprintf("capability %s is provided by module %s, which is not installed or not running",
				capability, imagecontract.ModuleOfCapability(capability)),
		})
	}
}

func (g *Gateway) serveAgentRoute(w http.ResponseWriter, r *http.Request, t moduleAgentRoute, agent, iteration string) {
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
	if b, ok := g.backend.(*socketBackend); ok && b.agentSocket != nil {
		sock, life, release, admitted := b.agentSocket(name)
		if !admitted {
			api.WriteError(w, g.log, name, unavailable(name))
			return
		}
		if release != nil {
			// Reserve the socket through the final response byte. A context
			// alone cannot unblock a stalled upload from the tools socket.
			defer release()
			if bundled.WaitForAgent(name, r.Method, t.Route) {
				// A build sets a socket write deadline. Never pool that connection.
				transport := b.transport(sock).Clone()
				transport.DisableKeepAlives = true
				proxy.Transport = transport
				g.serveLongTool(w, r, life, proxy)
				return
			}
			proxy.Transport = b.transport(sock)
			deadline := time.Now().Add(g.AgentTimeout)
			ctrl := http.NewResponseController(w)
			_ = ctrl.SetReadDeadline(deadline)
			_ = ctrl.SetWriteDeadline(deadline)
			ctx, cancel := context.WithDeadline(r.Context(), deadline)
			defer cancel()
			r = r.WithContext(ctx)
		}
	}
	proxy.ServeHTTP(w, r)
}
