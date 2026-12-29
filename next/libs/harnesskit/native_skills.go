package harnesskit

import (
	"os"
	"path/filepath"
	"slices"
)

// NativeSkillDirs returns only the skill directories of installed harnesses.
// Executable checks PATH without launching a discovery process.
func (c Config) NativeSkillDirs() (home map[string][]string, project []string) {
	home = map[string][]string{}
	base := c.env("HOME")
	profile := func(key, fallback string) string {
		if dir := c.env(key); dir != "" {
			return dir
		}
		return filepath.Join(base, fallback)
	}
	for _, name := range []string{"claude", "codex", "opencode", "cursor"} {
		if c.Harness != "" && c.Harness != name {
			continue
		}
		c1 := c
		c1.Harness = name
		if _, err := c1.Executable(); err != nil {
			continue
		}
		var roots, local, dirs []string
		switch name {
		case "codex":
			roots = []string{profile("CODEX_HOME", ".codex"), filepath.Join(base, ".agents")}
			home[name] = []string{} // Project skills also work without a profile directory.
			dirs = append(dirs, filepath.Join(roots[0], "skills", ".system"))
			roots = append(roots, codexPluginRoots(roots[0])...)
			local = []string{".agents"}
		case "claude":
			roots = []string{profile("CLAUDE_CONFIG_DIR", ".claude")}
			roots = append(roots, c.claudeSkillRoots()...)
			local = []string{".claude"}
		case "opencode":
			roots = []string{filepath.Join(profile("XDG_CONFIG_HOME", ".config"), "opencode"), filepath.Join(base, ".agents"), filepath.Join(base, ".claude")}
			if dir := c.env("OPENCODE_CONFIG_DIR"); dir != "" {
				roots = append(roots, dir)
			}
			plugins, remote := c.openCodeSkillRoots(profile("XDG_CACHE_HOME", ".cache"), roots[0])
			roots = append(roots, plugins...)
			dirs = remote
			local = []string{".opencode", ".agents", ".claude"}
		case "cursor":
			roots = []string{filepath.Join(base, ".cursor")}
			local = []string{".cursor"}
		}
		for _, root := range roots {
			dirs = append(dirs, filepath.Join(root, "skills"))
		}
		for _, dir := range dirs {
			if fi, err := os.Lstat(dir); filepath.IsAbs(dir) && err == nil && fi.IsDir() && !slices.Contains(home[name], dir) {
				home[name] = append(home[name], dir)
			}
		}
		for _, root := range local {
			if !slices.Contains(project, root) {
				project = append(project, root)
			}
		}
	}
	return home, project
}
