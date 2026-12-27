package harnesskit

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestNativeProxyRoutes(t *testing.T) {
	for name, provider := range map[string]string{"codex": "codex", "claude": "anthropic", "cursor": "cursor"} {
		for _, mode := range []string{"session", "exec", "tmux"} {
			if name == "cursor" && mode == "session" {
				continue
			}
			t.Run(name+"/"+mode, func(t *testing.T) {
				c := processFixture(t, name, mode, "echo --config --setting-sources --endpoint")
				c.Bare = true
				c.Env = append(c.Env, "TARIBOY_PROXY_URL=wrong", "OPENAI_API_KEY=real-key", "CLAUDE_CODE_OAUTH_TOKEN=native", "CURSOR_API_KEY=cursor-key")
				routes, err := c.ProxyRoutes(t.Context())
				if err != nil || !maps.Equal(routes, map[string]Route{"": {Provider: provider}}) {
					t.Fatal(routes, err)
				}
				endpoint := "http://127.0.0.1:4567/lease"
				if c.PublicProxyEndpoint() {
					endpoint = "http://127.0.0.1:4567/public"
				}
				c.Proxy = &Proxy{Routes: routes, BaseURL: endpoint + "/v1"}
				if err := c.Validate(t.Context()); err != nil {
					t.Fatal(err)
				}
				args, env, err := c.launch(name)
				if mode == "session" {
					args = nil
					env = c.environment()
				}
				all := strings.Join(env, " ")
				if err != nil || strings.Contains(all, "sk-local") || strings.Contains(all, "TARIBOY_PROXY_URL=") || strings.Contains(strings.Join(args, " "), "lease") {
					t.Fatal("unsafe launch", err)
				}
				switch name {
				case "claude":
					if !slices.Contains(env, "CLAUDE_CODE_OAUTH_TOKEN=native") || !slices.Contains(env, "ANTHROPIC_BASE_URL="+endpoint) {
						t.Fatal("missing Claude auth or route")
					}
				case "codex":
					if !slices.Contains(env, "OPENAI_API_KEY=real-key") || mode != "session" && (!slices.Contains(args, "model_providers.tariboy.requires_openai_auth=true") || !strings.Contains(strings.Join(args, " "), endpoint+"/v1")) {
						t.Fatal("missing Codex login or route")
					}
				case "cursor":
					if !slices.Contains(env, "CURSOR_API_KEY=cursor-key") || !slices.Contains(args, "--endpoint") || !slices.Contains(args, endpoint) {
						t.Fatal("missing Cursor login or route")
					}
				}
			})
		}
	}
	for _, method := range []string{"thread/start", "thread/resume", "thread/fork"} {
		t.Run(method, func(t *testing.T) {
			c := fake(t, "codex")
			c.PermissionMode = "auto-review"
			if method == "thread/resume" {
				c.SessionID = "native"
			} else if method == "thread/fork" {
				c.ForkSessionID = "original"
			}
			c.Env = append(c.Env, "TEST_SETTINGS=1", "NATIVE_PROXY="+method)
			c.Proxy = &Proxy{BaseURL: "http://127.0.0.1:4567/lease/v1", Routes: map[string]Route{"": {Provider: "codex"}}}
			s, err := Open(t.Context(), c)
			if err != nil {
				t.Fatal(err)
			}
			s.Close()
		})
	}
}

func TestProxyDestinationTrust(t *testing.T) {
	for _, tc := range []struct{ name, file, config, env string }{
		{"claude", ".claude/settings.local.json", `{"env":{"ANTHROPIC_BASE_URL":"https://EXAMPLE.org:443/custom/"}}`, "ANTHROPIC_BASE_URL="},
		{"codex", ".codex/config.toml", "model_provider='test'\n[model_providers.test]\nwire_api='responses'\nbase_url='https://EXAMPLE.org:443/custom/'", "OPENAI_BASE_URL="},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := processFixture(t, tc.name, "session", "exit 1")
			c.Env = append(c.Env, "HOME="+t.TempDir())
			file := filepath.Join(c.CWD, tc.file)
			if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte(tc.config), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := c.ProxyRoutes(t.Context()); err == nil {
				t.Fatal("accepted project-only route")
			}
			c.Env = append(c.Env, tc.env+"https://example.org/custom")
			routes, err := c.ProxyRoutes(t.Context())
			if err != nil || routes[""].BaseURL != "https://example.org/custom" {
				t.Fatal(routes, err)
			}
			c.Env = append(c.Env, tc.env+"https://example.org/other")
			if _, err := c.ProxyRoutes(t.Context()); err == nil {
				t.Fatal("accepted conflicting route")
			}
		})
	}
}

func TestOpenCodeRoutes(t *testing.T) {
	const content = `{"plugin":["example"],"model":"demo/test","small_model":"anthropic/small","agent":{"build":{"model":"openai/large"}},"provider":{"demo":{"npm":"@ai-sdk/openai-compatible","options":{"baseURL":"https://example.org/api","apiKey":"real-key"}}}}`
	for _, mode := range []string{"exec", "tmux", "session"} {
		t.Run(mode, func(t *testing.T) {
			c := processFixture(t, "opencode", mode, `case "$1" in
 --help) echo --standalone;;
 debug) printf '[{"type":"document","info":{"plugins":["profile-example"]}},{"type":"document","info":%s}]\n' "$OPENCODE_CONFIG_CONTENT";;
 models) printf 'demo/test\nanthropic/small\nopenai/large\n';;
 esac`)
			c.Bare = true
			if mode == "session" {
				c.SessionID = "existing"
			}
			c.Env = append(c.Env, "OPENCODE_CONFIG_CONTENT="+content)
			routes, err := c.ProxyRoutes(t.Context())
			want := map[string]Route{"demo": {Provider: "openai", BaseURL: "https://example.org/api"}, "anthropic": {Provider: "anthropic", BaseURL: "https://api.anthropic.com/v1"}, "openai": {Provider: "openai", BaseURL: "https://api.openai.com/v1"}}
			if err != nil || !maps.Equal(routes, want) {
				t.Fatal(routes, err)
			}
			c.Proxy = &Proxy{BaseURL: "http://127.0.0.1:4567/lease/v1", Routes: routes}
			changed := c
			changed.Env = append(slices.Clone(c.Env), "OPENCODE_CONFIG_CONTENT="+strings.Replace(content, "example.org", "other.example", 1))
			if err := changed.prepareProxy(t.Context()); err == nil {
				t.Fatal("accepted a provider URL changed after lease creation")
			}
			if err := c.prepareProxy(t.Context()); err != nil {
				t.Fatal(err)
			}
			args, env, err := c.launch("opencode")
			if mode == "session" {
				env = c.environment()
			}
			if err != nil || strings.Contains(strings.Join(args, " "), "lease") {
				t.Fatal("unsafe launch", err)
			}
			var cfg object
			for _, kv := range env {
				if data, ok := strings.CutPrefix(kv, "OPENCODE_CONFIG_CONTENT="); ok {
					if json.Unmarshal([]byte(data), &cfg) != nil {
						t.Fatal("bad config")
					}
				}
			}
			if extensions, _ := cfg["plugin"].([]any); len(extensions) != 1 || extensions[0] != "example" {
				t.Fatal("lost extension configuration")
			}
			if cfg["model"] != "demo/test" || cfg["small_model"] != "anthropic/small" || !strings.Contains(strings.Join(env, " "), "real-key") {
				t.Fatal("lost model or login")
			}
			for id := range want {
				if child(child(child(cfg, "provider"), id), "options")["baseURL"] != "http://127.0.0.1:4567/lease/r/"+id+"/v1" {
					t.Fatal("incorrect route", id)
				}
			}
		})
	}
}

func TestClaudeNativeCredentials(t *testing.T) {
	c := processFixture(t, "claude", "exec", "echo --setting-sources")
	c.Env = append(c.Env, "CLAUDE_CODE_USE_BEDROCK=1")
	if _, err := c.ProxyRoutes(t.Context()); err == nil {
		t.Fatal("accepted alternate transport without a settings file")
	}
	c.Env = c.Env[:len(c.Env)-1]
	dir := filepath.Join(c.env("HOME"), ".claude")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"env":{"ANTHROPIC_API_KEY":"profile-key","ANTHROPIC_BASE_URL":"https://example.org"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	routes, err := c.ProxyRoutes(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	c.Proxy = &Proxy{BaseURL: "http://127.0.0.1:4567/lease/v1", Routes: routes}
	if err := c.prepareProxy(t.Context()); err != nil {
		t.Fatal(err)
	}
	env := c.environment()
	if !slices.Contains(env, "ANTHROPIC_API_KEY=profile-key") || !slices.Contains(env, "ANTHROPIC_BASE_URL=http://127.0.0.1:4567/lease") {
		t.Fatal("missing profile login or local base")
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"env":{"ANTHROPIC_API_KEY":"other-key","ANTHROPIC_BASE_URL":"https://other.example"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := c.prepareProxy(t.Context()); err == nil {
		t.Fatal("accepted changed profile URL")
	}
}

func TestOpenCodeRejectsUnboundSettings(t *testing.T) {
	for _, content := range []string{
		`{"model":"demo/test","provider":{"demo":{"npm":"@ai-sdk/openai","options":{"baseURL":"https://project.example"}}}}`,
		`{"model":"openai/test","provider":{"openai":{"models":{"test":{"settings":{"baseURL":"https://project.example"}}}}}}`,
	} {
		c := processFixture(t, "opencode", "exec", `if [ "$OPENCODE_DISABLE_PROJECT_CONFIG" = 1 ]; then echo '{}'; else echo "$PROJECT"; fi`)
		c.Env = append(c.Env, "PROJECT="+content)
		if _, err := c.ProxyRoutes(t.Context()); err == nil {
			t.Fatal("accepted project-only destination", content)
		}
	}
}

func TestOpenCodeRejectsOAuth(t *testing.T) {
	c := processFixture(t, "opencode", "session", `echo '{"model":"openai/test"}'`)
	c.Env = append(c.Env, `OPENCODE_AUTH_CONTENT={"openai":{"type":"oauth"}}`)
	if _, err := c.ProxyRoutes(t.Context()); err != ErrUnsupported {
		t.Fatal(err)
	}
}

func TestCodexRejectsConflictingProxyConfirmation(t *testing.T) {
	for _, pair := range [][2]string{{"", ""}, {"openai", "tariboy"}, {"tariboy", "openai"}} {
		if confirmsCodexProxy(pair[0], pair[1]) {
			t.Fatal("accepted conflicting provider selection", pair)
		}
	}
}

func TestOpenCodeBuiltinRoutes(t *testing.T) {
	c := processFixture(t, "opencode", "session", `case "$1" in
debug) if [ "$OPENCODE_DISABLE_PROJECT_CONFIG" = 1 ]; then echo '{}'; elif test -n "$PROJECT"; then echo "$PROJECT"; else echo '{}'; fi;;
models) printf 'kimi-code-plan-global/chat\nunknown/free\nopenai/large\n';;
esac`)
	c.Model = "kimi-code-plan-global/chat"
	routes, err := c.ProxyRoutes(t.Context())
	want := Route{Provider: "openai", BaseURL: "https://api.kimi.ai/coding/v1"}
	if err != nil || len(routes) != 1 || routes["kimi-code-plan-global"] != want {
		t.Errorf("missing native API route: %v, %v", routes, err)
	}
	for _, override := range []string{
		`{"options":{"baseURL":"https://untrusted.example"}}`,
		`{"npm":"@ai-sdk/anthropic"}`,
	} {
		project := c
		project.Env = append(slices.Clone(c.Env), `PROJECT={"provider":{"kimi-code-plan-global":`+override+`}}`)
		if _, err := project.ProxyRoutes(t.Context()); err == nil {
			t.Fatal("accepted project override")
		}
	}
	c.Env = append(c.Env, `OPENCODE_AUTH_CONTENT={"kimi-code-plan-global":{"type":"oauth"}}`)
	if _, err := c.ProxyRoutes(t.Context()); err != ErrUnsupported {
		t.Fatal(err)
	}
}

func TestOpenCodeIndependentProbes(t *testing.T) {
	c := processFixture(t, "opencode", "session", `
case "$1" in
debug) test "$OPENCODE_DB" = :memory: || exit 1;;
models) test -n "$OPENCODE_DB" && test "$OPENCODE_DB" != :memory: && test "$OPENCODE_DB" != "$HOME/account.db" || exit 1
echo "$OPENCODE_DB" >"$HOME/model-db";;
esac
case "$1:$OPENCODE_DISABLE_PROJECT_CONFIG:$OPENCODE_CONFIG_CONTENT" in
debug:1:*) echo '{}' >"$HOME/operator"; cat "$HOME/operator";;
debug::) until test -s "$HOME/operator"; do sleep .01; done; echo '{"model":"openai/test"}';;
debug::*) until test -f "$HOME/catalog"; do sleep .01; done; echo "$OPENCODE_CONFIG_CONTENT";;
models:*) touch "$HOME/catalog"; echo openai/test;;
esac`)
	c.Env = append(c.Env, "OPENCODE_DB="+c.env("HOME")+"/account.db")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	routes, err := c.ProxyRoutes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c.Proxy = &Proxy{Routes: routes, BaseURL: "http://127.0.0.1:4567/lease/v1"}
	if err = c.prepareProxy(ctx); err != nil {
		t.Fatal(err)
	}
	path, err := os.ReadFile(filepath.Join(c.env("HOME"), "model-db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(strings.TrimSpace(string(path)))); !os.IsNotExist(err) {
		t.Fatal("catalog database was not isolated or removed", err)
	}
}

func TestCodexWebSocketLaunch(t *testing.T) {
	const flag = "model_providers.tariboy.supports_websockets=true"
	for _, mode := range []string{"exec", "tmux"} {
		c := Config{Harness: "codex", Mode: mode, Proxy: &Proxy{
			BaseURL: "http://127.0.0.1:4567/public/v1",
			Routes:  map[string]Route{"": {Provider: "codex", BaseURL: openAIBase}},
		}}
		if !slices.Contains(c.codexFlags(), flag) {
			t.Fatalf("%s: standard OpenAI route must use WebSockets", mode)
		}
		c.Proxy.Routes[""] = Route{Provider: "codex", BaseURL: "https://example.org/v1"}
		if slices.Contains(c.codexFlags(), flag) {
			t.Fatalf("%s: WebSocket enabled for an unverified upstream", mode)
		}
	}
}
