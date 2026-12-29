package harnesskit

import (
	"cmp"
	"encoding/json"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/tidwall/pretty"
)

// NativeMCP contains only static metadata. No command, URL, credentials or paths.
type NativeMCP struct {
	Harness   string `json:"harness"`
	Name      string `json:"name"`
	Scope     string `json:"scope"`
	Plugin    string `json:"plugin,omitempty"`
	Transport string `json:"transport"`
	Status    string `json:"status"`
}

var nativeName = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_-]{0,127}$`)

func safeNativeName(name string) bool { return nativeName.MatchString(name) && !SensitiveText(name) }

// NativeMCP reads installed adapters' settings without starting any process.
func (c Config) NativeMCP() []NativeMCP {
	var out []NativeMCP
	for _, h := range []string{"claude", "codex", "cursor", "opencode"} {
		if c.Harness != "" && c.Harness != h {
			continue
		}
		adapter := c
		adapter.Harness = h
		if _, err := adapter.Executable(); err != nil {
			continue
		}
		// The catalog addresses one declaration per name, scope and plugin.
		index := map[[3]string]int{}
		for _, s := range adapter.nativeServers() {
			key := [3]string{s.Name, s.Scope, s.Plugin}
			if i, ok := index[key]; ok {
				out[i] = s.NativeMCP
				continue
			}
			index[key] = len(out)
			out = append(out, s.NativeMCP)
		}
	}
	return out
}

type nativeServer struct {
	NativeMCP
	config object
}

type inventory struct {
	harness string
	rows    []nativeServer
	latest  map[string]int
}

func (inv *inventory) add(servers object, scope, plugin string, trusted bool) {
	for _, name := range slices.Sorted(maps.Keys(servers)) {
		if !safeNativeName(name) {
			continue
		}
		data, _ := servers[name].(object)
		transport := nativeTransport(inv.harness, data)
		status := "native"
		switch {
		case data["enabled"] == false || data["disabled"] == true || servers[name] == false:
			status = "disabled"
		case !trusted || transport == "unknown":
			status = "unverified"
		}
		if i, ok := inv.latest[name]; ok && trusted {
			inv.rows[i].Status = "unverified"
		}
		if trusted {
			inv.latest[name] = len(inv.rows)
		}
		inv.rows = append(inv.rows, nativeServer{NativeMCP{inv.harness, name, scope, plugin, transport, status}, data})
	}
}

func nativeTransport(h string, server object) string {
	kind := str(server, "type")
	url := str(server, "url")
	if h == "opencode" {
		if kind == "remote" && url != "" {
			return "http"
		}
		argv, _ := server["command"].([]any)
		if kind == "local" && len(argv) > 0 && !slices.ContainsFunc(argv, func(arg any) bool { _, ok := arg.(string); return !ok }) && argv[0] != "" {
			return "stdio"
		}
		return "unknown"
	}
	if (kind == "" || kind == "stdio") && str(server, "command") != "" {
		return "stdio"
	}
	if url != "" {
		switch kind {
		case "sse":
			return "sse"
		case "http", "streamable-http":
			return "http"
		case "":
			if h != "claude" {
				return "http"
			}
		}
	}
	return "unknown"
}

func jsonConfig(path string) object {
	var doc object
	if !filepath.IsAbs(path) || json.Unmarshal(pluginConfig(path), &doc) != nil {
		return nil
	}
	return doc
}

func (c Config) nativeServers() []nativeServer {
	inv := inventory{harness: c.Harness, latest: map[string]int{}}
	home := c.env("HOME")
	switch c.Harness {
	case "codex":
		profile := cmp.Or(c.env("CODEX_HOME"), filepath.Join(home, ".codex"))
		if filepath.IsAbs(profile) {
			for _, root := range codexPluginRoots(profile) {
				inv.plugin(root, ".codex-plugin")
			}
			config := codexConfig(profile)
			inv.add(child(config, "mcp_servers"), "user", "", true)
			if filepath.IsAbs(c.CWD) {
				trusted := str(child(child(config, "projects"), c.CWD), "trust_level") == "trusted"
				inv.add(child(codexConfig(filepath.Join(c.CWD, ".codex")), "mcp_servers"), "project", "", trusted)
			}
		}
	case "claude":
		c.claudeServers(&inv)
	case "opencode":
		c.openCodeServers(&inv)
	case "cursor":
		inv.add(child(jsonConfig(filepath.Join(home, ".cursor/mcp.json")), "mcpServers"), "user", "", false)
		inv.add(child(jsonConfig(filepath.Join(c.CWD, ".cursor/mcp.json")), "mcpServers"), "project", "", false)
	}
	return inv.rows
}

func codexConfig(dir string) object {
	var cfg object
	if toml.Unmarshal(pluginConfig(filepath.Join(dir, "config.toml")), &cfg) != nil {
		return nil
	}
	return cfg
}

// Only fixed manifest locations. Plugin runtime interpolation and activation
// cannot be established from a cache directory.
func (inv *inventory) plugin(root, manifest string) {
	name := filepath.Base(filepath.Dir(root))
	if !safeNativeName(name) {
		return
	}
	cfg := jsonConfig(filepath.Join(root, ".mcp.json"))
	if wrapped := child(cfg, "mcpServers"); wrapped != nil {
		cfg = wrapped
	}
	inv.add(cfg, "plugin", name, false)
	inv.add(child(jsonConfig(filepath.Join(root, manifest, "plugin.json")), "mcpServers"), "plugin", name, false)
}

func (c Config) openCodeServers(inv *inventory) {
	add := func(raw []byte, scope string) {
		var cfg object
		if json.Unmarshal(pretty.SpecInPlace(raw), &cfg) == nil {
			inv.add(child(cfg, "mcp"), scope, "", true)
		}
	}
	dir := func(root, scope string) {
		if filepath.IsAbs(root) {
			for _, suffix := range []string{"opencode.json", "opencode.jsonc"} {
				add(pluginConfig(filepath.Join(root, suffix)), scope)
			}
		}
	}
	profile := cmp.Or(c.env("XDG_CONFIG_HOME"), filepath.Join(c.env("HOME"), ".config"))
	dir(filepath.Join(profile, "opencode"), "user")
	if path := c.env("OPENCODE_CONFIG"); filepath.IsAbs(path) {
		add(pluginConfig(path), "user")
	}
	if !strings.EqualFold(c.env("OPENCODE_DISABLE_PROJECT_CONFIG"), "true") && c.env("OPENCODE_DISABLE_PROJECT_CONFIG") != "1" {
		dir(c.CWD, "project")
		dir(filepath.Join(c.CWD, ".opencode"), "project")
	}
	dir(c.env("OPENCODE_CONFIG_DIR"), "user")
	add([]byte(c.env("OPENCODE_CONFIG_CONTENT")), "user")
}
