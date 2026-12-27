package harnesskit

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// Route describes a provider without credentials. A blank key denotes a single client.
type Route struct{ Provider, BaseURL string }

const (
	openAIBase    = "https://api.openai.com/v1"
	anthropicBase = "https://api.anthropic.com"
)

var (
	routeID        = regexp.MustCompile(`^[a-zA-Z0-9_-][a-zA-Z0-9_.-]*$`)
	errDestination = errors.New("confirm the provider URL in the operator profile, environment or daemon settings and remove conflicts")
)

func (c Config) nativeProxy() bool { return c.Proxy != nil && c.Proxy.Routes != nil }

func (c Config) codexWebSockets() bool {
	if !c.nativeProxy() {
		return false
	}
	base := c.Proxy.Routes[""].BaseURL
	return base == "" || base == openAIBase
}

// PublicProxyEndpoint reports which clients require a process-bound public
// address instead of a private bearer lease because they use argv.
func (c Config) PublicProxyEndpoint() bool {
	return c.Harness == "cursor" || c.Harness == "codex" && !DescribeMode(c.Mode).Session
}

func (c Config) validateRoutes() error {
	if c.Harness != "opencode" {
		if len(c.Proxy.Routes) != 1 || c.Proxy.Routes[""].Provider != map[string]string{"codex": "codex", "claude": "anthropic", "cursor": "cursor"}[c.Harness] {
			return ErrUnsupported
		}
		return nil
	}
	if len(c.Proxy.Routes) == 0 {
		return ErrInvalid
	}
	for id, r := range c.Proxy.Routes {
		if !routeID.MatchString(id) || r.Provider != "openai" && r.Provider != "anthropic" {
			return ErrUnsupported
		}
	}
	return nil
}

func (c Config) nativeEnv(env []string) []string {
	clean := make([]string, 0, len(env)+2)
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		switch key {
		case "TARIBOY_PROXY_URL", "OPENAI_BASE_URL", "ANTHROPIC_BASE_URL":
			continue
		}
		clean = append(clean, kv)
	}
	switch c.Harness {
	case "claude":
		return append(clean, "ANTHROPIC_BASE_URL="+strings.TrimSuffix(c.Proxy.BaseURL, "/v1"), "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1")
	case "opencode":
		return append(clean, "OPENCODE_DISABLE_AUTOUPDATE=1", "OPENCODE_DISABLE_MODELS_FETCH=1")
	}
	return clean
}

func (c Config) env(key string) string {
	if c.Env == nil {
		return os.Getenv(key)
	}
	for _, kv := range slices.Backward(c.Env) {
		if val, ok := strings.CutPrefix(kv, key+"="); ok {
			return val
		}
	}
	return ""
}

func (c Config) override(name string) string {
	if c.Proxy != nil {
		return c.Proxy.Routes[name].BaseURL
	}
	return ""
}

// ProxyRoutes resolves destinations before a lease is issued. Optional input
// routes named openai and anthropic carry operator-configured defaults.
func (c Config) ProxyRoutes(ctx context.Context) (map[string]Route, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := c.Catalog(); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(c.CWD) {
		return nil, ErrInvalid
	}
	var r Route
	var err error
	switch c.Harness {
	case "stub":
		return nil, nil
	case "opencode":
		return c.openCodeRoutes(ctx)
	case "cursor":
		r.Provider = "cursor"
	case "codex":
		r.Provider = "codex"
		r.BaseURL, err = c.clientBase("openai", openAIBase, "OPENAI_BASE_URL", ".codex", "CODEX_HOME", []string{"config.toml"})
	case "claude":
		if err := c.checkClaudeTransport(nil); err != nil {
			return nil, err
		}
		r.Provider = "anthropic"
		r.BaseURL, err = c.clientBase("anthropic", anthropicBase, "ANTHROPIC_BASE_URL", ".claude", "CLAUDE_CONFIG_DIR", []string{"settings.json", "settings.local.json"})
	}
	if err != nil {
		return nil, err
	}
	return map[string]Route{"": r}, nil
}

// Compare the full path as well as the authority. Never include a rejected URL in an error.
func canonicalBase(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(raw, "?#%\\") || u.EscapedPath() != u.Path {
		return "", errDestination
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback()) {
		return "", errDestination
	}
	u.Host = strings.ToLower(u.Host)
	if u.Scheme == "https" && u.Port() == "443" || u.Scheme == "http" && u.Port() == "80" {
		u.Host = strings.TrimSuffix(u.Host, ":"+u.Port())
	}
	u.Path = strings.TrimRight(u.Path, "/")
	if u.Path != "" && path.Clean(u.Path) != u.Path {
		return "", errDestination
	}
	return u.String(), nil
}

func agree(values ...string) (string, error) {
	var selected string
	for _, v := range values {
		if v == "" {
			continue
		}
		base, err := canonicalBase(v)
		if err != nil || selected != "" && base != selected {
			return "", errDestination
		}
		selected = base
	}
	return selected, nil
}

func (c Config) clientBase(provider, standard, key, subdir, dirKey string, files []string) (string, error) {
	home := cmp.Or(c.env(dirKey), filepath.Join(c.env("HOME"), subdir))
	operator := []string{c.override(provider), c.env(key)}
	if filepath.IsAbs(home) {
		base, err := c.readClientConfig(filepath.Join(home, files[0]))
		if err != nil {
			return "", err
		}
		operator = append(operator, base)
	}
	trusted, err := agree(operator...)
	if err != nil {
		return "", err
	}
	if provider == "anthropic" && trusted != "" && trusted != standard && c.env("CLAUDE_CODE_OAUTH_TOKEN") != "" {
		return "", ErrUnsupported
	}
	for dir := filepath.Clean(c.CWD); ; dir = filepath.Dir(dir) {
		for _, file := range files {
			name := filepath.Join(dir, subdir, file)
			if name == filepath.Join(home, files[0]) {
				continue
			}
			project, err := c.readClientConfig(name)
			if err != nil {
				return "", err
			}
			if _, err = agree(cmp.Or(trusted, standard), project); err != nil {
				return "", err
			}
		}
		if dir == filepath.Dir(dir) || dir == c.env("HOME") {
			break
		}
	}
	return trusted, nil
}

func (c Config) readClientConfig(file string) (string, error) {
	data, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil || len(data) > maxFrame {
		return "", ErrInvalid
	}
	if c.Harness == "claude" {
		env, err := c.claudeSettings(data)
		return env["ANTHROPIC_BASE_URL"], err
	}
	var settings struct {
		Provider  string `toml:"model_provider"`
		Base      string `toml:"openai_base_url"`
		Providers map[string]struct {
			Base string `toml:"base_url"`
			API  string `toml:"wire_api"`
		} `toml:"model_providers"`
	}
	if toml.Unmarshal(data, &settings) != nil {
		return "", ErrInvalid
	}
	if _, ok := settings.Providers["tariboy"]; ok {
		return "", ErrUnsupported
	}
	selected := settings.Providers[cmp.Or(settings.Provider, "openai")]
	if selected.API != "" && selected.API != "responses" {
		return "", ErrUnsupported
	}
	return agree(selected.Base, settings.Base)
}

func (c Config) checkClaudeTransport(settings map[string]string) error {
	for _, key := range []string{"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY"} {
		value := cmp.Or(c.env(key), settings[key])
		if value != "" && value != "0" && !strings.EqualFold(value, "false") {
			return ErrUnsupported
		}
	}
	return nil
}

func (c Config) claudeSettings(data []byte) (map[string]string, error) {
	var settings struct{ Env map[string]string }
	if json.Unmarshal(data, &settings) != nil {
		return nil, ErrInvalid
	}
	return settings.Env, c.checkClaudeTransport(settings.Env)
}

func (c *Config) prepareProxy(ctx context.Context) error {
	if !c.nativeProxy() || c.Harness != "claude" {
		return c.prepareOpenCode(ctx)
	}
	// Claude disables settings sources to pin the route. Restore only login
	// variables from the operator's profile, never from project settings.
	dir := cmp.Or(c.env("CLAUDE_CONFIG_DIR"), filepath.Join(c.env("HOME"), ".claude"))
	if !filepath.IsAbs(dir) {
		return ErrInvalid
	}
	data, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if os.IsNotExist(err) {
		return c.checkClaudeTransport(nil)
	}
	if err != nil || len(data) > maxFrame {
		return ErrInvalid
	}
	settings, err := c.claudeSettings(data)
	if err != nil {
		return err
	}
	base := cmp.Or(c.Proxy.Routes[""].BaseURL, anthropicBase)
	if _, err := agree(base, settings["ANTHROPIC_BASE_URL"]); err != nil {
		return err
	}
	if c.Env == nil {
		c.Env = os.Environ()
	}
	for _, key := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"} {
		if settings[key] != "" && c.env(key) == "" {
			c.Env = append(c.Env, key+"="+settings[key])
		}
	}
	if base != anthropicBase && c.env("CLAUDE_CODE_OAUTH_TOKEN") != "" {
		return ErrUnsupported
	}
	return nil
}
