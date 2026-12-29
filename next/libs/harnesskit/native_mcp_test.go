package harnesskit

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func nativeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
}

func TestNativeInventory(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	for _, bin := range []string{"agent", "claude", "opencode", "codex"} {
		nativeFile(t, home+"/"+bin, "exit 1")
	}
	c := Config{Env: []string{"HOME=" + home, "PATH=" + home}, CWD: cwd}
	nativeFile(t, home+"/.codex/config.toml", "[mcp_servers.chat]\ncommand='private'\n[mcp_servers.off]\nenabled=false\nurl='https://private'")
	nativeFile(t, cwd+"/.codex/config.toml", "[mcp_servers.unknown]\ncommand='private'")
	nativeFile(t, home+"/.cursor/mcp.json", `{"mcpServers":{"edit":{"command":"private"}}}`)
	nativeFile(t, home+"/.config/opencode/opencode.jsonc", `{// comment
 "mcp":{"chat":{"type":"local","command":["private"]},}}`)
	nativeFile(t, cwd+"/opencode.json", `{"mcp":{"chat":{"type":"remote","url":"https://private"}}}`)
	nativeFile(t, home+"/.claude.json", fmt.Sprintf(`{"projects":{%q:{"mcpServers":{"local":{"command":"private"}}}},"mcpServers":{"bad/name":{"command":"private"},"sk-abcdefghijklmnop":{"command":"x"},"user":{"command":"private"}}}`, cwd))
	nativeFile(t, cwd+"/.mcp.json", `{"mcpServers":{"untrusted":{"command":"private"}}}`)
	got := c.NativeMCP()
	b, _ := json.Marshal(got)
	if len(got) != 9 || strings.Contains(string(b), "private") || !slices.Equal(got, c.NativeMCP()) {
		t.Fatal(string(b))
	}
	for _, s := range got {
		expected := "native"
		if s.Name == "off" {
			expected = "disabled"
		}
		if s.Name == "unknown" || s.Name == "untrusted" || s.Harness == "cursor" || s.Harness == "opencode" && s.Scope == "user" {
			expected = "unverified"
		}
		if s.Status != expected {
			t.Errorf("%+v want %s", s, expected)
		}
	}
	c.Harness = "stub"
	if len(c.NativeMCP()) != 0 {
		t.Fatal("stub")
	}
}

func TestNativeClaudeLaunch(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	root := home + "/plugins/cache/market/docs/1.0"
	nativeFile(t, home+"/claude", "exit 1")
	nativeFile(t, home+"/settings.json", `{"enabledPlugins":{"docs@market":true,"other@market":false}}`)
	nativeFile(t, home+"/plugins/installed_plugins.json", fmt.Sprintf(`{"version":2,"plugins":{"docs@market":[{"scope":"user","installPath":%q,"version":"1.0"}]}}`, root))
	nativeFile(t, root+"/skills/docs/SKILL.md", "example")
	nativeFile(t, root+"/hooks/hooks.json", "forbidden")
	nativeFile(t, root+"/.mcp.json", `{"docs":{"command":"private"}}`)
	nativeFile(t, home+"/.claude.json", fmt.Sprintf(`{"projects":{%q:{"enabledMcpjsonServers":["ok"]}},"mcpServers":{"deny":{"command":"denied"},"keep":{"command":"private"}}}`, cwd))
	nativeFile(t, cwd+"/.mcp.json", `{"mcpServers":{"other":{"command":"untrusted"},"ok":{"command":"approved"}}}`)
	c := Config{Harness: "claude", Env: []string{"CLAUDE_CONFIG_DIR=" + home, "PATH=" + home}, CWD: cwd, Proxy: &Proxy{}}
	dirs, _ := c.NativeSkillDirs()
	if !slices.Equal(dirs["claude"], []string{root + "/skills"}) {
		t.Fatal(dirs)
	}
	if len(c.NativeMCP()) != 5 {
		t.Fatal(c.NativeMCP())
	}
	_, err := c.PrepareImage(t.Context(), t.TempDir(), "p", true, SkillBridgeRequest{DisabledNativeMCP: []string{"deny"}})
	if err != nil {
		t.Fatal(err)
	}
	args := append((&Session{}).claudeArgs(c, nil), c.Skills.Args...)
	for _, flag := range []string{"--setting-sources", "--mcp-config", "--settings", "--plugin-dir"} {
		if !slices.Contains(args, flag) {
			t.Fatal(args)
		}
	}
	if strings.Contains(strings.Join(args, " "), "private") {
		t.Fatal("secret in args")
	}
	dir := args[slices.Index(args, "--plugin-dir")+1]
	if _, err := os.Stat(dir + "/hooks"); !os.IsNotExist(err) {
		t.Fatal("exposed hooks")
	}
	if _, err := os.Stat(dir + "/skills/docs/SKILL.md"); err != nil {
		t.Fatal(err)
	}
	path := args[slices.Index(args, "--mcp-config")+1]
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "approved") || !strings.Contains(string(data), "private") || strings.Contains(string(data), "denied") || strings.Contains(string(data), "untrusted") {
		t.Fatal(err, string(data))
	}
}

func TestNativeExclusions(t *testing.T) {
	home := t.TempDir()
	nativeFile(t, home+"/.codex/config.toml", "[mcp_servers.docs]\ncommand='cmd'")
	nativeFile(t, home+"/.config/opencode/opencode.json", `{"mcp":{"docs":{"type":"local","command":["cmd"]}}}`)
	for _, h := range []string{"codex", "opencode"} {
		c := Config{Harness: h, Mode: "exec", Bare: true, Env: []string{"HOME=" + home}}
		_, err := c.PrepareImage(t.Context(), t.TempDir(), "p", true, SkillBridgeRequest{DisabledNativeMCP: []string{"docs"}})
		if err != nil {
			t.Fatal(err)
		}
		args, env, err := c.launch(h)
		if err != nil {
			t.Fatal(err)
		}
		if h == "codex" && !slices.Contains(args, "mcp_servers.docs.enabled=false") {
			t.Fatal(args)
		}
		raw := strings.Join(env, " ")
		if h == "opencode" && (!strings.Contains(raw, `"enabled":false`) || strings.Contains(raw, "cmd")) {
			t.Fatal(raw)
		}
	}
}

func TestOpenCodeSkillsKeepProfile(t *testing.T) {
	dir := t.TempDir()
	c := probeFixture(t, "opencode", strconv.Quote(filepath.Join(dir, "bridge/opencode/skills")))
	c.Env = append(c.Env, "OPENCODE_CONFIG_DIR=/custom", `OPENCODE_CONFIG_CONTENT={"skills":{"paths":["/custom/path"]},"theme":"test"}`)
	_, err := c.PrepareImage(t.Context(), dir, "p", true, skillBridgeRequest("opencode"))
	if err != nil {
		t.Fatal(err)
	}
	_, env, err := c.launch("opencode")
	if err != nil {
		t.Fatal(err)
	}
	effective := Config{Env: env}
	content := effective.env("OPENCODE_CONFIG_CONTENT")
	if effective.env("OPENCODE_CONFIG_DIR") != "/custom" || !strings.Contains(content, "/custom/path") || !strings.Contains(content, dir) || !strings.Contains(content, "test") {
		t.Fatal(env)
	}
}

func TestClaudePluginScopeAndSymlinks(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	root := home + "/plugins/cache/market/docs/2"
	nativeFile(t, home+"/claude", "exit 1")
	nativeFile(t, cwd+"/.claude/settings.json", `{"enabledPlugins":{"docs@market":true,"other@market":true}}`)
	nativeFile(t, home+"/plugins/installed_plugins.json", fmt.Sprintf(`{"version":2,"plugins":{"docs@market":[{"scope":"project","projectPath":%q,"installPath":%q}],"other@market":[{"scope":"user","installPath":%q}]}}`, cwd, root, home+"/plugins/cache/market/other/1"))
	nativeFile(t, root+"/skills/docs/SKILL.md", "example")
	nativeFile(t, home+"/plugins/cache/market/other/1/skills/other/SKILL.md", "private")
	c := Config{Harness: "claude", Env: []string{"CLAUDE_CONFIG_DIR=" + home, "PATH=" + home}, CWD: cwd, Proxy: &Proxy{}}
	dirs, _ := c.NativeSkillDirs()
	if len(dirs["claude"]) != 0 {
		t.Fatal(dirs)
	}
	c.CWD = t.TempDir()
	dirs, _ = c.NativeSkillDirs()
	if len(dirs["claude"]) != 0 {
		t.Fatal(dirs)
	}
	c.CWD = cwd
	if _, err := c.PrepareImage(t.Context(), t.TempDir(), "p", true, SkillBridgeRequest{}); err != nil || slices.Contains(c.Skills.Args, "--plugin-dir") {
		t.Fatal(c.Skills.Args, err)
	}
	nativeFile(t, home+"/settings.json", `{"enabledPlugins":{"docs@market":true}}`)
	nativeFile(t, home+"/plugins/installed_plugins.json", fmt.Sprintf(`{"version":2,"plugins":{"docs@market":[{"scope":"user","installPath":%q}]}}`, root))
	if err := os.Symlink(home, root+"/skills/docs/escape"); err != nil {
		t.Fatal(err)
	}
	dirs, _ = c.NativeSkillDirs()
	if len(dirs["claude"]) != 0 {
		t.Fatal(dirs)
	}
	_, err := c.PrepareImage(t.Context(), t.TempDir(), "p", true, SkillBridgeRequest{})
	if err != nil || slices.Contains(c.Skills.Args, "--plugin-dir") {
		t.Fatal(c.Skills.Args, err)
	}
}

func TestSessionNativeExclusions(t *testing.T) {
	for _, h := range []string{"codex", "opencode"} {
		t.Run(h, func(t *testing.T) {
			c := fake(t, h)
			nativeFile(t, c.CWD+"/.codex/config.toml", "[mcp_servers.docs]\ncommand='cmd'")
			nativeFile(t, c.CWD+"/"+h, `#!/bin/sh
printf "%s\n" "$@" "$OPENCODE_CONFIG_CONTENT" > captured
exec "$TEST_EXE" -test.run=^TestChild$ -- "$@"
`)
			c.Env = append(c.Env, `OPENCODE_CONFIG_CONTENT={"mcp":{"docs":{"type":"remote","url":"https://example.test"}}}`)
			_, err := c.PrepareImage(t.Context(), t.TempDir(), "p", true, SkillBridgeRequest{DisabledNativeMCP: []string{"docs"}})
			if err != nil {
				t.Fatal(err)
			}
			s, err := Open(t.Context(), c)
			if err != nil {
				t.Fatal(err)
			}
			s.Close()
			data, err := os.ReadFile(c.CWD + "/captured")
			want := "app-server\n-c\nmcp_servers.docs.enabled=false"
			if h == "opencode" {
				want = `"docs":{"type":"remote","url":"https://disabled.invalid","enabled":false}`
			}
			if err != nil || !strings.Contains(string(data), want) {
				t.Fatal(err, string(data))
			}
		})
	}
}

func TestCodexPluginInventory(t *testing.T) {
	home := t.TempDir()
	nativeFile(t, home+"/codex", "exit 1")
	nativeFile(t, home+"/config.toml", `[plugins."docs@market"]
enabled=true`)
	nativeFile(t, home+"/plugins/cache/market/docs/1.0.0/.mcp.json", `{"mcpServers":{"docs":{"command":"private"}}}`)
	c := Config{Harness: "codex", Env: []string{"PATH=" + home, "CODEX_HOME=" + home}}
	if got := c.NativeMCP(); !slices.Equal(got, []NativeMCP{{"codex", "docs", "plugin", "docs", "stdio", "unverified"}}) {
		t.Fatal(got)
	}
}

func TestNativeExclusionValidation(t *testing.T) {
	for _, name := range []string{"a.b", "sk-abcdefghijklmnop", "tb_second", "a=b"} {
		c := Config{Harness: "codex"}
		if c.ValidateResources(SkillBridgeRequest{DisabledNativeMCP: []string{name}, MCP: imageMCP()}) != ErrInvalid {
			t.Fatal(name)
		}
	}
}

func TestCodexRemovedExclusion(t *testing.T) {
	c := Config{Harness: "codex", DisabledNativeMCP: []string{"removed"}, Env: []string{"HOME=" + t.TempDir()}}
	if got := c.codexExclusions(nil); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestOpenCodeSameScope(t *testing.T) {
	home := t.TempDir()
	nativeFile(t, home+"/opencode", "exit 1")
	nativeFile(t, home+"/.config/opencode/opencode.json", `{"mcp":{"docs":{"type":"local","command":["cmd"]}}}`)
	c := Config{Env: []string{"HOME=" + home, "PATH=" + home, `OPENCODE_CONFIG_CONTENT={"mcp":{"docs":{"type":"remote","url":"https://example.test"}}}`}}
	if got := c.NativeMCP(); len(got) != 1 || got[0].Transport != "http" || got[0].Status != "native" {
		t.Fatal(got)
	}
}

func TestCleanupNativeFiles(t *testing.T) {
	dir := t.TempDir()
	profile := t.TempDir()
	file := filepath.Join(dir, "native-mcp.json")
	plugins := filepath.Join(dir, "native-plugins")
	if err := os.WriteFile(file, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(plugins, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(profile, filepath.Join(plugins, "skills")); err != nil {
		t.Fatal(err)
	}
	CleanupNativeFiles(dir)
	for _, path := range []string{file, plugins} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal(path, err)
		}
	}
	if _, err := os.Stat(profile); err != nil {
		t.Fatal(err)
	}
}

func TestClaudeUncertainPolicy(t *testing.T) {
	home := t.TempDir()
	nativeFile(t, home+"/claude", "exit 1")
	nativeFile(t, home+"/.claude.json", `{"mcpServers":{"docs":{"command":"server"}}}`)
	c := Config{Env: []string{"CLAUDE_CONFIG_DIR=" + home, "PATH=" + home}, Harness: "claude", Proxy: &Proxy{}}
	for _, policy := range []string{"{", `{"deniedMcpServers":[{"serverCommand":["server"]}]}`, `{"deniedMcpServers":[{"serverUrl":"*"}]}`} {
		nativeFile(t, home+"/settings.json", policy)
		if rows := c.NativeMCP(); len(rows) != 1 || rows[0].Status == "native" {
			t.Fatal(rows)
		}
		if _, err := c.PrepareImage(t.Context(), t.TempDir(), "p", true, SkillBridgeRequest{}); err != nil || c.Skills.ClaudeMCPFile != "" {
			t.Fatal(err)
		}
	}
}
func TestInvalidNativeTransport(t *testing.T) {
	for h, server := range map[string]object{"claude": {"command": []any{"docs"}}, "opencode": {"type": "local", "command": "docs"}, "codex": {"type": "stdio", "url": "https://example.test"}} {
		inv := inventory{harness: h, latest: map[string]int{}}
		inv.add(object{"docs": server}, "user", "", true)
		if inv.rows[0].Status == "native" {
			t.Fatal(h)
		}
	}
}

func TestNativeNameCollision(t *testing.T) {
	home := t.TempDir()
	c := Config{Env: []string{"HOME=" + home}, Harness: "codex"}
	nativeFile(t, home+"/.codex/config.toml", "[mcp_servers.tb_second]\ncommand='cmd'")
	if c.ValidateResources(SkillBridgeRequest{MCP: imageMCP()}) == nil {
		t.Fatal("shadowed native server")
	}
}
func TestClaudeLocalAllowlist(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	nativeFile(t, home+"/.claude.json", `{"mcpServers":{"docs":{"command":"server"}}}`)
	nativeFile(t, cwd+"/.claude/settings.local.json", `{"allowedMcpServers":[]}`)
	c := Config{Env: []string{"HOME=" + home}, Harness: "claude", CWD: cwd}
	if rows := c.nativeServers(); len(rows) != 1 || rows[0].Status == "native" {
		t.Fatal(rows)
	}
}

func TestOpenCodeModelProbeDisablesNativeMCP(t *testing.T) {
	c := processFixture(t, "opencode", "session", `printf '%s' "$OPENCODE_CONFIG_CONTENT"`)
	nativeFile(t, c.CWD+"/opencode.json", `{"mcp":{"docs":{"type":"local","command":["private"]}}}`)
	raw, err := c.openCodeProbe(t.Context(), "models")
	if err != nil || !strings.Contains(string(raw), `"enabled":false`) || strings.Contains(string(raw), "private") {
		t.Fatal(err, string(raw))
	}
}

func TestOpenCodeRemoteConfigContent(t *testing.T) {
	home := t.TempDir()
	nativeFile(t, home+"/opencode", "exit 1")
	cache := home + "/.cache/opencode/skills/a9d7bf1648d15de94d9d9a397e66d38619833d06"
	nativeFile(t, cache+"/demo/SKILL.md", "example")
	c := Config{Harness: "opencode", Env: []string{"HOME=" + home, "PATH=" + home, `OPENCODE_CONFIG_CONTENT={"skills":["https://example.org/team/"]}`}}
	dirs, _ := c.NativeSkillDirs()
	if !slices.Equal(dirs["opencode"], []string{cache}) {
		t.Fatal(dirs)
	}
}
