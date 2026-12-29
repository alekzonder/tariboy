package transport

import (
	"net/http"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/coder/websocket"
)

func (a Access) origin(q *http.Request) bool {
	values := q.Header.Values("Origin")
	if len(values) == 0 {
		return true
	}
	if len(values) != 1 || !config.ValidOrigin(values[0], a.Kind == Public) {
		return false
	}
	if slices.Contains(a.AllowedOrigins, values[0]) {
		return true
	}
	if a.Kind == Public {
		return values[0] == "https://"+q.Host
	}
	return strings.EqualFold(values[0], "http://"+q.Host)
}

func (a Access) wsOptions() *websocket.AcceptOptions {
	opts := &websocket.AcceptOptions{Subprotocols: []string{browserProtocol}}
	// The WebSocket library treats IPv6 brackets as glob syntax.
	for _, origin := range a.AllowedOrigins {
		opts.OriginPatterns = append(opts.OriginPatterns, strings.ReplaceAll(origin, "[", `\[`))
	}
	return opts
}

func contractPath(path string) bool {
	switch path {
	case "/openapi.json", "/openrpc.json", "/api/core/openrpc.json":
		return true
	}
	name, ok := strings.CutPrefix(path, "/api/modules/")
	if !ok {
		return false
	}
	name, ok = strings.CutSuffix(name, "/openrpc.json")
	return ok && moduleproto.ValidName(name)
}

func (a Access) preflight(q *http.Request) bool {
	methods := q.Header.Values("Access-Control-Request-Method")
	if len(methods) != 1 || q.URL.RawQuery != "" {
		return false
	}
	for _, headers := range q.Header.Values("Access-Control-Request-Headers") {
		for header := range strings.SplitSeq(headers, ",") {
			switch strings.ToLower(strings.TrimSpace(header)) {
			case "content-type", "authorization", "accept":
			case "traceparent":
				if q.URL.Path != "/rpc" {
					return false
				}
			case "x-tariboy-instance":
				if q.URL.Path != "/telemetry" || methods[0] != "POST" {
					return false
				}
			default:
				return false
			}
		}
	}
	if contractPath(q.URL.Path) {
		return methods[0] == "GET"
	}
	if q.URL.Path == "/telemetry" {
		return !a.Recovery && a.Kind != Admin && (methods[0] == "GET" || methods[0] == "POST")
	}
	if methods[0] != "POST" {
		return false
	}
	switch q.URL.Path {
	case "/thread-attachments", "/thread-attachments/info":
		return !a.Recovery && a.Kind != Admin
	case "/rpc":
		return true
	case "/ws-ticket":
		return a.Kind == Legacy || a.Kind == Public
	case "/auth", "/login":
		return a.Kind == Public
	}
	return false
}

func (a Access) cors(w http.ResponseWriter, q *http.Request) bool {
	origin := q.Header.Get("Origin")
	if origin != "" {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Add("Vary", "Origin")
		if slices.Contains(a.AllowedOrigins, origin) {
			w.Header().Set("Access-Control-Allow-Credentials", "true")
		}
	}
	if q.Method != http.MethodOptions || origin == "" {
		return false
	}
	if !a.preflight(q) {
		w.WriteHeader(http.StatusForbidden)
		return true
	}
	w.Header().Set("Access-Control-Allow-Methods", q.Header.Get("Access-Control-Request-Method"))
	headers := "Authorization, Content-Type, Accept"
	switch q.URL.Path {
	case "/rpc":
		headers += ", Traceparent"
	case "/telemetry":
		headers += ", X-Tariboy-Instance"
	}
	w.Header().Set("Access-Control-Allow-Headers", headers)
	w.WriteHeader(http.StatusNoContent)
	return true
}
