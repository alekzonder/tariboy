package api

import (
	"net/http"
	"net/url"
	"strings"
)

// Gateway serves the operator routes of active modules. ServeGuarded returns
// false, having written nothing, when the request is not one of its routes;
// the server then answers as it would without a gateway. For a route it
// matches, it calls before, with whether the route is a stream route, ahead of
// the module and serves the request only if before returns true (before then
// has written the answer). The decision and the serving use one route table.
// A stream route is treated as the server's own stream routes: an
// unauthenticated request from a foreign browser Origin is refused. StreamRoute
// reports the same flag for a request without serving it; the TCP listener
// uses it to accept the bearer token as ?token=.
type Gateway interface {
	ServeGuarded(w http.ResponseWriter, r *http.Request, before func(stream bool) bool) bool
	StreamRoute(r *http.Request) bool
}

// gatewayRef boxes the Gateway interface for atomic.Pointer.
type gatewayRef struct{ g Gateway }

// SetGateway installs the module gateway; nil removes it. It may be called
// before or after Handler and the Bind methods: the server reads the current
// gateway on every request.
func (s *Server) SetGateway(g Gateway) {
	if g == nil {
		s.gateway.Store(nil)
		return
	}
	s.gateway.Store(&gatewayRef{g: g})
}

// serveGateway serves r through the current gateway. A stream route passes
// the Origin check of the core's WebSocket routes first: the module cannot
// tell whether the request was authenticated.
func (s *Server) serveGateway(w http.ResponseWriter, r *http.Request) bool {
	ref := s.gateway.Load()
	if ref == nil {
		return false
	}
	return ref.g.ServeGuarded(w, r, func(stream bool) bool {
		return !stream || !rejectUntrustedOrigin(w, r)
	})
}

// gatewayStreamRoute reports whether r is a stream route of the current
// gateway; AuthMiddleware accepts the query token on such a route.
func (s *Server) gatewayStreamRoute(r *http.Request) bool {
	ref := s.gateway.Load()
	return ref != nil && ref.g.StreamRoute(r)
}

// RouteTaken reports whether method and path (a pattern with {name}
// wildcards) is a route the server can serve outside the command registry,
// such as a stream or a download. Such a route is reserved even when its
// dependency is not wired on this daemon, whichever setters have run. Command
// routes are not reported: the registry owns that check.
func (s *Server) RouteTaken(method, path string) bool {
	s.rawLookupOnce.Do(func() {
		s.rawLookup = http.NewServeMux()
		for _, rt := range s.rawRoutes() {
			s.rawLookup.Handle(rt.pattern, http.NotFoundHandler())
		}
	})
	r := &http.Request{Method: method, URL: &url.URL{Path: samplePath(path)}, Header: http.Header{}}
	_, pattern := s.rawLookup.Handler(r)
	return pattern != ""
}

// samplePath turns a route pattern into a concrete path that the pattern
// matches: every wildcard segment becomes its own name.
func samplePath(pattern string) string {
	segs := strings.Split(pattern, "/")
	for i, seg := range segs {
		if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") {
			name := strings.TrimSuffix(seg[1:len(seg)-1], "...")
			if name == "$" {
				name = ""
			}
			segs[i] = name
		}
	}
	return strings.Join(segs, "/")
}
