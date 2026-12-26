package harnesskit

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// OpenCode has reported both a merged config and an ordered array of
// source documents. Retain only the settings needed to bind model traffic.
type openCodeSettings struct {
	main, small string
	agents      map[string]string
	providers   map[string]openCodeProvider
}
type openCodeProvider struct{ npm, base string }

func (c Config) openCodeProbe(ctx context.Context, args ...string) ([]byte, error) {
	bin, err := c.Executable()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	cmd := probeCommand(ctx, bin, append(args, "--standalone")...)
	cmd.Dir = c.CWD
	env := c.Env
	if env == nil {
		env = os.Environ()
	}
	cmd.Env = append(c.nativeEnv(env), c.Skills.Env...)
	out := &boundedOutput{remaining: 2 << 20}
	cmd.Stdout = out
	if cmd.Run() != nil || out.remaining == 0 {
		return nil, ErrRejected
	}
	return out.buf.Bytes(), nil
}

func (c Config) readOpenCode(ctx context.Context) (openCodeSettings, error) {
	cfg := openCodeSettings{agents: map[string]string{}, providers: map[string]openCodeProvider{}}
	raw, err := c.openCodeProbe(ctx, "debug", "config")
	if err != nil {
		return cfg, err
	}
	var value any
	if !decodeLine(raw, &value) {
		return cfg, ErrInvalid
	}
	switch data := value.(type) {
	case object:
		err = cfg.add(data)
	case []any:
		for _, item := range data {
			doc, _ := item.(object)
			if doc["type"] == "directory" {
				continue
			}
			if doc["type"] != "document" || child(doc, "info") == nil {
				return cfg, ErrUnsupported
			}
			if err = cfg.add(child(doc, "info")); err != nil {
				return cfg, err
			}
		}
	default:
		return cfg, ErrRejected
	}
	return cfg, err
}

func openCodeModel(info object) string {
	if m := child(info, "model"); m != nil {
		return str(m, "providerID") + "/" + str(m, "model")
	}
	return str(info, "model")
}

func (cfg *openCodeSettings) add(info object) error {
	for _, key := range []string{"plugin", "plugins"} {
		if extensions, ok := info[key].([]any); info[key] != nil && (!ok || len(extensions) != 0) {
			return ErrUnsupported
		}
	}
	cfg.main = cmp.Or(openCodeModel(info), cfg.main)
	cfg.small = cmp.Or(str(info, "small_model"), cfg.small)
	for _, key := range []string{"agent", "agents", "mode"} {
		for id, raw := range child(info, key) {
			agent, _ := raw.(object)
			if m := openCodeModel(agent); m != "" {
				if id == "title" {
					cfg.small = m
				}
				cfg.agents[id] = m
			}
		}
	}
	for _, key := range []string{"provider", "providers"} {
		for id, raw := range child(info, key) {
			p, _ := raw.(object)
			if err := cfg.addProvider(id, p); err != nil {
				return err
			}
		}
	}
	return nil
}

func (cfg *openCodeSettings) addProvider(id string, p object) error {
	if p == nil || p["api"] != nil {
		return ErrUnsupported
	}
	for _, raw := range child(p, "models") {
		model, _ := raw.(object)
		if model["provider"] != nil || model["api"] != nil || child(model, "options")["baseURL"] != nil || child(model, "settings")["baseURL"] != nil {
			return ErrUnsupported
		}
	}
	current := cfg.providers[id]
	pkg := cmp.Or(str(p, "npm"), strings.TrimPrefix(str(p, "package"), "aisdk:"))
	current.npm = cmp.Or(pkg, current.npm)
	current.base = cmp.Or(str(child(p, "options"), "baseURL"), str(child(p, "settings"), "baseURL"), current.base)
	cfg.providers[id] = current
	return nil
}

func (p openCodeProvider) protocol(id string) (string, error) {
	switch p.npm {
	case "@ai-sdk/openai", "@ai-sdk/openai-compatible":
		return "openai", nil
	case "@ai-sdk/anthropic":
		return "anthropic", nil
	case "":
		if id == "openai" || id == "anthropic" {
			return id, nil
		}
	}
	return "", ErrUnsupported
}

func (c Config) openCodeSelection(ctx context.Context) (openCodeSettings, error) {
	cfg, err := c.readOpenCode(ctx)
	if err != nil {
		return cfg, err
	}
	if c.Model != "" {
		cfg.main = c.Model
		if !strings.Contains(c.Model, "/") {
			raw, err := c.openCodeProbe(ctx, "models")
			if err != nil {
				return cfg, err
			}
			cfg.main = ""
			for _, model := range strings.Fields(string(raw)) {
				if _, name, ok := strings.Cut(model, "/"); ok && name == c.Model {
					if cfg.main != "" {
						return cfg, ErrInvalid
					}
					cfg.main = model
				}
			}
		}
	}
	cfg.small = cmp.Or(cfg.small, cfg.main)
	return cfg, nil
}

func (cfg openCodeSettings) selected() (map[string]openCodeProvider, error) {
	providers := map[string]openCodeProvider{}
	for _, model := range append(slices.Collect(maps.Values(cfg.agents)), cfg.main, cfg.small) {
		id, name, _ := strings.Cut(model, "/")
		if !routeID.MatchString(id) || name == "" || strings.ContainsAny(name, "{}\r\n") {
			return nil, ErrInvalid
		}
		providers[id] = cfg.providers[id]
	}
	return providers, nil
}

func (c Config) openCodeRoutes(ctx context.Context) (map[string]Route, error) {
	cfg, err := c.openCodeSelection(ctx)
	if err != nil {
		return nil, err
	}
	selected, err := cfg.selected()
	if err != nil {
		return nil, err
	}
	if err = c.openCodeAuth(selected); err != nil {
		return nil, err
	}
	// A project cannot authorize its own upstream. Probe a private empty
	// directory as well, even if the CLI ignores DISABLE_PROJECT_CONFIG.
	dir, err := os.MkdirTemp("", "harnesskit-config-")
	if err != nil {
		return nil, ErrRejected
	}
	defer os.RemoveAll(dir)
	operator := c
	operator.CWD = dir
	if operator.Env == nil {
		operator.Env = os.Environ()
	}
	operator.Env = append(slices.Clone(operator.Env), "OPENCODE_DISABLE_PROJECT_CONFIG=1")
	trusted, err := operator.readOpenCode(ctx)
	if err != nil {
		return nil, err
	}
	routes := map[string]Route{}
	for id, p := range selected {
		route, err := c.openCodeRoute(id, p, trusted.providers[id])
		if err != nil {
			return nil, err
		}
		routes[id] = route
	}
	return routes, nil
}

func (c Config) openCodeRoute(id string, p, operator openCodeProvider) (Route, error) {
	family, err := p.protocol(id)
	if err != nil {
		return Route{}, err
	}
	if operator.npm != "" && operator.npm != p.npm {
		return Route{}, ErrUnsupported
	}
	base := operator.base
	standard := ""
	if id == "openai" || id == "anthropic" {
		if family != id {
			return Route{}, ErrUnsupported
		}
		env := c.env("OPENAI_BASE_URL")
		standard = openAIBase
		if id == "anthropic" {
			env = c.env("ANTHROPIC_BASE_URL")
			standard = anthropicBase + "/v1"
		}
		base, err = agree(base, c.override(id), env)
		if err != nil {
			return Route{}, err
		}
	}
	base = cmp.Or(base, standard)
	if base == "" {
		return Route{}, errDestination
	}
	base, err = agree(base, p.base)
	return Route{Provider: family, BaseURL: base}, err
}

func (c Config) openCodeAuth(providers map[string]openCodeProvider) error {
	root := cmp.Or(c.env("XDG_DATA_HOME"), filepath.Join(c.env("HOME"), ".local", "share"))
	var data []byte
	if filepath.IsAbs(root) {
		var err error
		data, err = os.ReadFile(filepath.Join(root, "opencode", "auth.json"))
		if err != nil && !os.IsNotExist(err) {
			return ErrInvalid
		}
	}
	for _, raw := range [][]byte{data, []byte(c.env("OPENCODE_AUTH_CONTENT"))} {
		if len(raw) == 0 {
			continue
		}
		var auth map[string]struct{ Type string }
		if json.Unmarshal(raw, &auth) != nil {
			return ErrInvalid
		}
		for id := range providers {
			if a, ok := auth[id]; ok && a.Type != "api" {
				return ErrUnsupported
			}
		}
	}
	return nil
}

func openCodeChild(parent object, key string) object {
	v := child(parent, key)
	if v == nil {
		v = object{}
		parent[key] = v
	}
	return v
}

// Resolve again immediately before launch. The lease fixes the allowed
// providers even if native settings changed since preparation.
func (c *Config) prepareOpenCode(ctx context.Context) error {
	if !c.nativeProxy() || c.Harness != "opencode" {
		return nil
	}
	cfg, err := c.openCodeSelection(ctx)
	if err != nil {
		return err
	}
	selected, err := cfg.selected()
	if err != nil {
		return err
	}
	if err = c.openCodeAuth(selected); err != nil {
		return err
	}
	if len(selected) != len(c.Proxy.Routes) {
		return ErrRejected
	}
	overlay := object{}
	if raw := c.env("OPENCODE_CONFIG_CONTENT"); raw != "" && (!decodeLine([]byte(raw), &overlay) || overlay == nil) {
		return ErrInvalid
	}
	c.Model = cfg.main
	overlay["model"], overlay["small_model"] = cfg.main, cfg.small
	overlay["enabled_providers"] = slices.Sorted(maps.Keys(selected))
	for id, p := range selected {
		route := c.Proxy.Routes[id]
		family, err := p.protocol(id)
		if err != nil || family != route.Provider {
			return ErrRejected
		}
		if _, err := agree(route.BaseURL, p.base); err != nil {
			return ErrRejected
		}
		provider := openCodeChild(openCodeChild(overlay, "provider"), id)
		openCodeChild(provider, "options")["baseURL"] = c.localProvider(id)
	}
	raw, err := json.Marshal(overlay)
	if err != nil || len(raw) >= 127<<10 {
		return ErrInvalid
	}
	env := c.environment()
	env = slices.DeleteFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "OPENCODE_CONFIG_CONTENT=") })
	c.Env = append(env, "OPENCODE_CONFIG_CONTENT="+string(raw))
	return c.verifyOpenCode(ctx, cfg, selected)
}

func (c Config) localProvider(id string) string {
	return strings.TrimSuffix(c.Proxy.BaseURL, "/v1") + "/r/" + id + "/v1"
}

func (c Config) verifyOpenCode(ctx context.Context, cfg openCodeSettings, selected map[string]openCodeProvider) error {
	actual, err := c.readOpenCode(ctx)
	if err != nil || actual.main != cfg.main || actual.small != cfg.small {
		return ErrRejected
	}
	for id, expected := range selected {
		p := actual.providers[id]
		if p.base != c.localProvider(id) || p.npm != expected.npm {
			return ErrRejected
		}
	}
	catalog, err := c.openCodeProbe(ctx, "models")
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, m := range strings.Fields(string(catalog)) {
		id, _, _ := strings.Cut(m, "/")
		if _, ok := selected[id]; !ok {
			return ErrRejected
		}
		seen[m] = true
	}
	for _, m := range append(slices.Collect(maps.Values(actual.agents)), actual.main, actual.small) {
		if !seen[m] {
			return ErrRejected
		}
	}
	return nil
}
