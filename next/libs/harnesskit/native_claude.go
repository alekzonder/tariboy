package harnesskit

import (
	"cmp"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

func (c Config) claudeProfile() string {
	return cmp.Or(c.env("CLAUDE_CONFIG_DIR"), filepath.Join(c.env("HOME"), ".claude"))
}

type claudeInstall struct {
	Scope, ProjectPath, InstallPath, Version string
}

// Only the registered version inside Claude's own cache may supply skills.
func (c Config) claudePluginRoots(userOnly bool) []string {
	dir := c.claudeProfile()
	if !filepath.IsAbs(dir) {
		return nil
	}
	var registry struct {
		Version int
		Plugins map[string][]claudeInstall
	}
	if json.Unmarshal(pluginConfig(filepath.Join(dir, "plugins/installed_plugins.json")), &registry) != nil || registry.Version != 2 {
		return nil
	}
	enabled := child(jsonConfig(filepath.Join(dir, "settings.json")), "enabledPlugins")
	project := child(jsonConfig(filepath.Join(c.CWD, ".claude/settings.json")), "enabledPlugins")
	local := child(jsonConfig(filepath.Join(c.CWD, ".claude/settings.local.json")), "enabledPlugins")
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil
	}
	var roots []string
	for _, key := range slices.Sorted(maps.Keys(registry.Plugins)) {
		name, market, _ := strings.Cut(key, "@")
		if !safeNativeName(name) || !safeNativeName(market) {
			continue
		}
		for _, install := range registry.Plugins[key] {
			if userOnly && install.Scope != "user" {
				continue
			}
			if !install.enabled(c.CWD, key, enabled, project, local) {
				continue
			}
			version := cmp.Or(install.Version, filepath.Base(install.InstallPath))
			if !filepath.IsLocal(version) || filepath.Base(version) != version || version == "." {
				continue
			}
			root := filepath.Join(dir, "plugins/cache", market, name, version)
			expected := filepath.Join(realDir, "plugins/cache", market, name, version)
			if path, err := filepath.EvalSymlinks(root); err == nil && path == expected && root == install.InstallPath {
				roots = append(roots, root)
				break
			}
		}
	}
	return roots
}

func (i claudeInstall) enabled(cwd, key string, user, project, local object) bool {
	if user[key] == false || local[key] == false || project[key] == false {
		return false
	}
	if i.Scope == "user" {
		return user[key] == true
	}
	if !filepath.IsAbs(cwd) || i.ProjectPath != cwd {
		return false
	}
	switch i.Scope {
	case "project":
		return project[key] == true || user[key] == true
	case "local":
		return local[key] == true || user[key] == true
	}
	return false
}

func claudeListed(cfg object, key, name string) bool {
	items, _ := cfg[key].([]any)
	for _, item := range items {
		entry, _ := item.(object)
		if item == name || entry["serverName"] == name {
			return true
		}
	}
	return false
}

// Restricted launches cannot reproduce command or URL policy matching.
// Keep declarations visible but never forward them under an uncertain policy.
func claudePolicy(path string) (object, bool) {
	if !filepath.IsAbs(path) {
		return nil, true
	}
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return nil, true
	}
	settings := jsonConfig(path)
	if settings == nil {
		return nil, false
	}
	for _, key := range []string{"deniedMcpServers", "disabledMcpServers", "disabledMcpjsonServers"} {
		raw, exists := settings[key]
		if !exists {
			continue
		}
		rules, ok := raw.([]any)
		if !ok {
			return settings, false
		}
		for _, rule := range rules {
			if _, ok := rule.(string); ok {
				continue
			}
			entry, _ := rule.(object)
			if len(entry) != 1 || str(entry, "serverName") == "" {
				return settings, false
			}
		}
	}
	return settings, true
}

func (c Config) claudeServers(inv *inventory) {
	dir := c.claudeProfile()
	file := filepath.Join(dir, ".claude.json")
	if c.env("CLAUDE_CONFIG_DIR") == "" {
		file = filepath.Join(c.env("HOME"), ".claude.json")
	}
	cfg := jsonConfig(file)
	settings, valid := claudePolicy(filepath.Join(dir, "settings.json"))
	project := child(child(cfg, "projects"), c.CWD)
	inv.add(child(cfg, "mcpServers"), "user", "", true)
	if filepath.IsAbs(c.CWD) {
		servers := child(jsonConfig(filepath.Join(c.CWD, ".mcp.json")), "mcpServers")
		for _, name := range slices.Sorted(maps.Keys(servers)) {
			approved := claudeListed(project, "enabledMcpjsonServers", name) || claudeListed(settings, "enabledMcpjsonServers", name)
			inv.add(object{name: servers[name]}, "project", "", approved)
		}
		inv.add(child(project, "mcpServers"), "local", "", true)
	}
	projectSettings, projectOK := claudePolicy(filepath.Join(c.CWD, ".claude/settings.json"))
	localSettings, localOK := claudePolicy(filepath.Join(c.CWD, ".claude/settings.local.json"))
	for i := range inv.rows {
		s := &inv.rows[i]
		if !valid || !projectOK || !localOK {
			s.Status = "unverified"
		}
		for _, source := range []object{cfg, project, settings, projectSettings, localSettings} {
			if _, ok := source["allowedMcpServers"]; ok && !claudeListed(source, "allowedMcpServers", s.Name) {
				s.Status = "disabled"
			}
			if claudeListed(source, "disabledMcpServers", s.Name) || claudeListed(source, "deniedMcpServers", s.Name) || s.Scope == "project" && claudeListed(source, "disabledMcpjsonServers", s.Name) {
				s.Status = "disabled"
			}
		}
	}
	for _, root := range c.claudePluginRoots(false) {
		inv.plugin(root, ".claude-plugin")
	}
}

func (c Config) claudeSkillRoots() []string {
	var roots []string
	for _, root := range c.claudePluginRoots(true) {
		skills := filepath.Join(root, "skills")
		if err := filepath.WalkDir(skills, func(path string, d os.DirEntry, err error) error {
			if err != nil || !d.IsDir() && (!d.Type().IsRegular() || path == skills) {
				return ErrInvalid
			}
			return nil
		}); err != nil {
			continue
		}

		roots = append(roots, root)
	}
	return roots
}

// Proxy mode disables settings sources. Forward approved servers privately,
// and load only the skills subtree of each plugin, never its settings or hooks.
func (c *Config) prepareClaude(dir string) error {
	for i, root := range c.claudeSkillRoots() {
		skills := filepath.Join(root, "skills")
		name := filepath.Base(filepath.Dir(root))
		path := filepath.Join(dir, "native-plugins", name+"-"+strconv.Itoa(i))
		if err := os.MkdirAll(filepath.Join(path, ".claude-plugin"), 0700); err != nil {
			return err
		}
		if err := os.Symlink(skills, filepath.Join(path, "skills")); err != nil {
			return err
		}
		manifest, _ := json.Marshal(object{"name": name})
		if err := os.WriteFile(filepath.Join(path, ".claude-plugin/plugin.json"), manifest, 0600); err != nil {
			return err
		}
		c.Skills.Args = append(c.Skills.Args, "--plugin-dir", path)
	}
	servers := c.mcpServers()
	for _, s := range c.nativeServers() {
		if s.Status == "native" && !slices.Contains(c.DisabledNativeMCP, s.Name) && servers[s.Name] == nil {
			servers[s.Name] = s.config
		}
	}
	if len(servers) == len(c.MCP) {
		return nil
	}
	data, err := json.Marshal(object{"mcpServers": servers})
	if err != nil {
		return ErrInvalid
	}
	path := filepath.Join(dir, "native-mcp.json")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(data)
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	c.Skills.ClaudeMCPFile = path
	return nil
}

// CleanupNativeFiles removes the per-run Claude configuration, including private server options.
func CleanupNativeFiles(dir string) {
	if filepath.IsAbs(dir) {
		_ = os.Remove(filepath.Join(dir, "native-mcp.json"))
		_ = os.RemoveAll(filepath.Join(dir, "native-plugins"))
	}
}
