package harnesskit

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func imageMCP() []MCPServer {
	return []MCPServer{
		{Name: "example-1", Command: `/tmp/a "quoted" path/server`, Args: []string{`a'b "c"\`, "$(false)", "雪\n", ""}},
		{Name: "second", Command: "/other"},
	}
}

func TestPrepareImageMCP(t *testing.T) {
	for name, mode := range map[string]string{"codex": "session", "claude": "session", "opencode": "session", "stub": "exec", "cursor": "exec"} {
		if got := DefaultExecutionMode(name); got != mode {
			t.Errorf("%s default %q, want %q", name, got, mode)
		}
	}
	for _, name := range []string{"codex", "claude", "opencode"} {
		for _, mode := range []string{"", "session", "exec", "tmux"} {
			c := Config{Harness: name, Mode: mode}
			dir := t.TempDir()
			text, err := c.PrepareImage(t.Context(), dir, "prompt", false, SkillBridgeRequest{MCP: imageMCP()})
			if err != nil || c.Mode != mode || text != "prompt" || !reflect.DeepEqual(c.MCP, imageMCP()) {
				t.Fatalf("%s/%s: %v", name, mode, err)
			}
			if _, err := c.PrepareImage(t.Context(), dir, "next", false, SkillBridgeRequest{}); err != nil || len(c.MCP) != 0 {
				t.Fatalf("stale MCP on %s/%s: %v", name, mode, err)
			}
		}
	}
}

func TestInvalidMCP(t *testing.T) {
	for _, tc := range []struct {
		name, mode, config string
		mcp                []MCPServer
		want               error
	}{
		{"cursor", "exec", "", imageMCP(), ErrUnsupported},
		{"stub", "tmux", "", imageMCP(), ErrUnsupported},
		{"codex", "other", "", imageMCP(), ErrUnsupported},
		{"codex", "", "", []MCPServer{{Name: "a", Command: "path"}}, ErrInvalid},
		{"codex", "", "", []MCPServer{{Name: "a", Command: "/a/../b"}}, ErrInvalid},
		{"codex", "", "", []MCPServer{{Name: "a.b", Command: "/b"}}, ErrInvalid},
		{"codex", "", "", []MCPServer{{Name: "a", Command: "/b", Args: []string{"private\x00"}}}, ErrInvalid},
		{"claude", "", "", append(imageMCP(), imageMCP()[0]), ErrInvalid},
		{"claude", "", "", []MCPServer{{Name: "a", Command: "/b", Args: []string{strings.Repeat("x", 64<<10)}}}, ErrInvalid},
		{"opencode", "exec", `{"mcp":{"tb_example-1":{}}}`, imageMCP(), ErrInvalid},
		{"opencode", "session", `{"mcp":{"tb_second":false}}`, imageMCP(), ErrInvalid},
		{"opencode", "tmux", `{"mcp":[]}`, imageMCP(), ErrInvalid},
		{"opencode", "exec", "private", imageMCP(), ErrInvalid},
	} {
		c := Config{CWD: t.TempDir(), Harness: tc.name, Mode: tc.mode, Env: []string{"OPENCODE_CONFIG_CONTENT=" + tc.config}}
		_, err := c.PrepareImage(t.Context(), c.CWD, "prompt", true, SkillBridgeRequest{MCP: tc.mcp})
		if !errors.Is(err, tc.want) || strings.Contains(err.Error(), "private") {
			t.Errorf("%s/%s: %v, want %v", tc.name, tc.mode, err, tc.want)
		}
		c.MCP = tc.mcp
		if err := c.Validate(t.Context()); !errors.Is(err, tc.want) {
			t.Errorf("Validate %s/%s: %v, want %v", tc.name, tc.mode, err, tc.want)
		}
	}
}

func checkMCP(t *testing.T, data []byte, acp bool) {
	t.Helper()
	var got any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	first, second := imageMCP()[0], imageMCP()[1]
	a := object{"command": first.Command, "args": []any{first.Args[0], first.Args[1], first.Args[2], first.Args[3]}}
	b := object{"command": second.Command, "args": []any{}}
	var want any = object{"tb_example-1": a, "tb_second": b}
	if acp {
		a["name"], a["env"] = "tb_example-1", []any{}
		b["name"], b["env"] = "tb_second", []any{}
		want = []any{a, b}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("MCP = %s, want %#v", data, want)
	}
}

func TestMCPSession(t *testing.T) {
	for _, method := range []string{"thread/start", "thread/resume", "thread/fork", "session/new", "session/load", "session/resume"} {
		t.Run(method, func(t *testing.T) {
			acp := strings.HasPrefix(method, "session/")
			name, permission := "codex", "auto-review"
			if acp {
				name, permission = "opencode", "default"
			}
			c := fake(t, name)
			c.MCP, c.Model, c.PermissionMode = imageMCP(), "test", permission
			c.Proxy = &Proxy{BaseURL: "http://127.0.0.1:4567/lease/v1"}
			c.Env = append(c.Env, "TEST_SETTINGS=1", "CAPTURE_MCP="+method)
			if method == "thread/fork" {
				c.ForkSessionID = "source"
			} else if method != "thread/start" && method != "session/new" {
				c.SessionID = "native"
			}
			s, err := Open(t.Context(), c)
			if err != nil {
				t.Fatal(err)
			}
			s.Close()
			data, err := os.ReadFile(filepath.Join(c.CWD, "mcp"))
			if err != nil {
				t.Fatal(err)
			}
			checkMCP(t, data, acp)
			if method == "session/load" {
				if _, err = ReadHistory(t.Context(), c); err != nil {
					t.Fatal(err)
				}
				if data, err = os.ReadFile(filepath.Join(c.CWD, "mcp")); err != nil || string(data) != "[]" {
					t.Fatalf("history MCP = %s, %v", data, err)
				}
			}
		})
	}
}

func TestClaudeMCP(t *testing.T) {
	for _, mode := range []string{"session", "exec", "tmux"} {
		for _, id := range []string{"", "ba72e7ae-fd51-4958-a269-95bd2665fb53"} {
			c := Config{Harness: "claude", Mode: mode, SessionID: id, Bare: true, MCP: imageMCP(), Proxy: &Proxy{}}
			var args []string
			if mode == "session" {
				s := Session{id: id}
				args = s.claudeArgs(c, commands["claude"])
				flag := "--session-id"
				if id != "" {
					flag = "--resume"
				}
				if !strings.Contains(strings.Join(args, " "), "--permission-prompt-tool stdio") || !slices.Contains(args, "stream-json") || !slices.Contains(args, flag) {
					t.Fatal(args)
				}
			} else {
				var err error
				args, _, err = c.launch("claude")
				if err != nil {
					t.Fatal(err)
				}
			}
			i := slices.Index(args, "--mcp-config")
			if i < 0 || i+1 == len(args) || slices.Contains(args[i+1:], "--mcp-config") || slices.Contains(args, "--strict-mcp-config") || !slices.Contains(args, "--setting-sources") {
				t.Fatal(args)
			}
			var cfg map[string]json.RawMessage
			if err := json.Unmarshal([]byte(args[i+1]), &cfg); err != nil {
				t.Fatal(err)
			}
			checkMCP(t, cfg["mcpServers"], false)
		}
	}
}

func TestMCPProcess(t *testing.T) {
	for _, name := range []string{"codex", "opencode"} {
		for _, mode := range []string{"exec", "tmux"} {
			t.Run(name+"-"+mode, func(t *testing.T) {
				if _, err := exec.LookPath("tmux"); mode == "tmux" && err != nil {
					t.Skip(err)
				}
				c := processFixture(t, name, mode, `printf '%s\n' "$@" >args; printf '%s' "$OPENCODE_CONFIG_CONTENT" >config`)
				c.MCP, c.Model = imageMCP(), "custom/test"
				if name == "opencode" {
					c.MCP[0].Command += "{env:TB_PATH}"
					c.MCP[0].Args = append(c.MCP[0].Args, "{env:TB_EXAMPLE_TEXT}")
				}
				c.Env = append(c.Env, "OPENCODE_CONFIG_CONTENT=stale", `OPENCODE_CONFIG_CONTENT={"theme":"custom","mcp":{"mine":{"enabled":false,"command":["{env:USER_CONFIG}"]}}}`)
				h := startProcess(t, c)
				for range h.Events() {
				}
				args, err := os.ReadFile(filepath.Join(c.CWD, "args"))
				if err != nil {
					t.Fatal(err)
				}
				if name == "codex" {
					for _, flag := range []string{`command="/tmp/a \"quoted\" path/server"`, `args=["a'b \"c\"\\","$(false)","雪\n",""]`} {
						if !strings.Contains(string(args), "-c\nmcp_servers.tb_example-1."+flag+"\n") {
							t.Fatal(string(args))
						}
					}
					return
				}
				data, err := os.ReadFile(filepath.Join(c.CWD, "config"))
				var config struct {
					Theme, Model string
					MCP          map[string]struct {
						Type    string
						Command []string
					}
				}
				if err != nil || json.Unmarshal(data, &config) != nil || !strings.Contains(string(args), "--standalone") || config.Theme != "custom" || mode == "tmux" && config.Model != c.Model {
					t.Fatal(string(args), string(data), err)
				}
				for _, literal := range []string{`\u007benv:TB_PATH}`, `\u007benv:TB_EXAMPLE_TEXT}`, "{env:USER_CONFIG}"} {
					if !strings.Contains(string(data), literal) {
						t.Errorf("missing %q in raw config %s", literal, data)
					}
				}
				server := config.MCP["tb_example-1"]
				if _, ok := config.MCP["mine"]; !ok || len(config.MCP) != 3 || server.Type != "local" || !slices.Equal(server.Command, append([]string{c.MCP[0].Command}, c.MCP[0].Args...)) {
					t.Fatal(string(data))
				}
			})
		}
	}
}

func TestMCPProcessProxy(t *testing.T) {
	for _, name := range []string{"opencode", "codex"} {
		for _, mode := range []string{"exec", "tmux"} {
			c := Config{Harness: name, Mode: mode, Bare: true, CWD: t.TempDir(), Model: "test", MCP: imageMCP(),
				Env:   []string{"OPENCODE_CONFIG_CONTENT=private"},
				Proxy: &Proxy{BaseURL: "http://127.0.0.1:4567/test/v1"}}
			args, env, err := c.launch(name)
			if err != nil {
				t.Fatal(err)
			}
			if name == "codex" {
				if !slices.Contains(args, `model_provider="tariboy"`) || !slices.Contains(args, `mcp_servers.tb_second.command="/other"`) {
					t.Fatal(args)
				}
				continue
			}
			raw := strings.Join(env, "\n")
			if strings.Count(raw, "OPENCODE_CONFIG_CONTENT=") != 1 || strings.Contains(raw, "private") || !strings.Contains(raw, c.Proxy.BaseURL) || !strings.Contains(raw, "tariboy/test") || !strings.Contains(raw, "tb_second") {
				t.Fatal("proxy or MCP settings lost")
			}
		}
	}
}

func TestMCPProcessConfigIsolation(t *testing.T) {
	const key = "OPENCODE_CONFIG_CONTENT="
	c := Config{Harness: "opencode", Mode: "exec", Bare: true, MCP: imageMCP(), Env: []string{key + "old", key + "{}"}}
	_, env, err := c.launch("opencode")
	if err != nil || len(env) != 1 || !strings.Contains(env[0], "tb_second") {
		t.Fatal(env, err)
	}
	c.MCP = nil
	args, env, err := c.launch("opencode")
	if err != nil || !slices.Equal(env, []string{key + "old", key + "{}"}) || slices.Contains(args, "--standalone") {
		t.Fatal(args, env, err)
	}
}
