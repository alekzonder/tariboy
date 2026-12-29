package aiproxy

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
)

// Route is a trusted, operator-approved destination. Credentials come from the client.
type Route struct {
	Provider, BaseURL string
	Public            bool `json:"public,omitempty"`
}

const (
	cursorURL    = "https://api2.cursor.sh"
	chatGPTURL   = "https://chatgpt.com/backend-api/codex"
	openAIURL    = "https://api.openai.com/v1"
	anthropicURL = "https://api.anthropic.com/v1"
)

var routeID = regexp.MustCompile(`^[a-zA-Z0-9_-][a-zA-Z0-9_.-]*$`)

// PrepareRoutes binds the run to one native client or a set of named OpenCode providers.
func (p *Proxy) PrepareRoutes(ctx context.Context, o Owner, run string, routes map[string]Route) (string, error) {
	if len(routes) == 0 {
		return "", errors.New("missing proxy routes")
	}
	bound := make(map[string]Route, len(routes))
	for id, route := range routes {
		if id == "" && len(routes) != 1 || !route.normalize(id) {
			return "", errors.New("invalid proxy route")
		}
		bound[id] = route
	}
	data, err := json.Marshal(bound)
	if err != nil {
		return "", err
	}
	base, err := p.lease(ctx, o, run, string(data), bound[""].Public)
	if err != nil {
		return "", err
	}
	return base + "/v1", nil
}

func (r *Route) normalize(id string) bool {
	r.BaseURL = strings.TrimRight(r.BaseURL, "/")
	if id != "" {
		if r.Public || !routeID.MatchString(id) || r.Provider != "anthropic" && r.Provider != "openai" {
			return false
		}
	} else {
		switch r.Provider {
		case "codex":
			if r.BaseURL == "" {
				r.BaseURL = openAIURL
			}
		case "anthropic":
			if r.BaseURL == "" {
				r.BaseURL = anthropicURL
			}
			r.BaseURL = strings.TrimSuffix(r.BaseURL, "/v1") + "/v1"
		case "cursor":
			if r.BaseURL == "" {
				r.BaseURL = cursorURL
			}
			return r.BaseURL == cursorURL
		default:
			return false
		}
	}
	if _, err := provider(r.BaseURL, ""); err != nil {
		return false
	}
	u, err := url.Parse(r.BaseURL)
	return err == nil && u.Hostname() != "" && u.EscapedPath() == u.Path && !strings.ContainsAny(r.BaseURL, "#%\\") && (u.Path == "" || path.Clean(u.Path) == u.Path)
}

var (
	cursorService = regexp.MustCompile(`^/(agent|aiserver)\.v1\.[A-Za-z_][A-Za-z0-9_]*/[A-Za-z_][A-Za-z0-9_]*$`)
	cursorAuth    = regexp.MustCompile(`^/auth(/[A-Za-z0-9_-]+)*$`)
)

// A client can select a bound route and operation, never a destination URL.
func (p *Proxy) resolve(r *http.Request, bindings, suffix string, c *Call) (Route, bool) {
	var route Route
	if bindings == "" {
		// Legacy leases use proxy credentials and only support HTTP POST.
		if r.Method != http.MethodPost {
			return Route{}, false
		}
		switch suffix {
		case "/v1/messages", "/v1/messages/count_tokens":
			route = Route{Provider: "anthropic", BaseURL: p.cfg.AnthropicURL}
		default:
			route = Route{Provider: "openai", BaseURL: p.cfg.OpenAIURL}
		}
	} else {
		var routes map[string]Route
		if json.Unmarshal([]byte(bindings), &routes) != nil {
			return Route{}, false
		}
		var id string
		if tail, named := strings.CutPrefix(suffix, "/r/"); named {
			var ok bool
			id, suffix, ok = strings.Cut(tail, "/")
			if !ok || id == "" {
				return Route{}, false
			}
			suffix = "/" + suffix
		}
		route = routes[id]
		if !route.normalize(id) {
			return Route{}, false
		}
	}
	if !route.accepts(r, suffix) {
		return Route{}, false
	}
	c.Route, c.Provider = suffix, route.Provider
	if route.Provider == "codex" {
		c.Provider = "openai"
	}
	if route.Provider == "cursor" {
		c.Bodies = false
		if cursorAuth.MatchString(suffix) {
			c.Route = "/auth"
		}
	}
	return route, true
}

func (route *Route) accepts(r *http.Request, suffix string) bool {
	if ids := r.Header.Values("ChatGPT-Account-Id"); len(ids) > 0 {
		if len(ids) != 1 || ids[0] == "" || strings.Contains(ids[0], ",") || route.Provider != "codex" || route.BaseURL != openAIURL {
			return false
		}
		route.BaseURL = chatGPTURL
	}
	post := r.Method == http.MethodPost
	switch route.Provider {
	case "codex", "openai":
		switch suffix {
		case "/v1/models":
			return route.Provider == "codex" && r.Method == http.MethodGet
		case "/v1/responses":
			return post || r.Method == http.MethodGet && strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
		case "/v1/responses/compact":
			return post
		case "/v1/chat/completions":
			return post && route.Provider == "openai"
		}
	case "anthropic":
		return post && (suffix == "/v1/messages" || suffix == "/v1/messages/count_tokens")
	case "cursor":
		return post && cursorService.MatchString(suffix) || (post || r.Method == http.MethodGet) && cursorAuth.MatchString(suffix)
	}
	return false
}
