package harnesskit

import (
	"crypto/sha1"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/tidwall/pretty"
	"golang.org/x/mod/semver"
)

func pluginConfig(path string) []byte {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil
	}
	data, _ := os.ReadFile(path)
	return data
}

func codexPluginRoots(profile string) []string {
	var cfg struct {
		Plugins map[string]struct{ Enabled bool }
	}
	if toml.Unmarshal(pluginConfig(filepath.Join(profile, "config.toml")), &cfg) != nil {
		return nil
	}
	var roots []string
	cache := filepath.Join(profile, "plugins", "cache")
	markets, _ := os.ReadDir(cache)
	for _, market := range markets {
		if !market.IsDir() {
			continue
		}
		dir := filepath.Join(cache, market.Name())
		plugins, _ := os.ReadDir(dir)
		for _, plugin := range plugins {
			setting, configured := cfg.Plugins[plugin.Name()+"@"+market.Name()]
			// Remote installs can be present without a local config entry.
			enabled := setting.Enabled || !configured && market.Name() == "openai-curated-remote"
			if !plugin.IsDir() || !enabled || SensitiveText(plugin.Name()) {
				continue
			}
			if root := latestPlugin(filepath.Join(dir, plugin.Name())); root != "" {
				roots = append(roots, root)
			}
		}
	}
	return roots
}

// Codex uses release versions and OpenCode uses installation timestamps.
func latestPlugin(dir string) string {
	entries, _ := os.ReadDir(dir)
	var latest string
	for _, e := range entries {
		if e.IsDir() && (latest == "" || semver.Compare("v"+e.Name(), "v"+latest) >= 0) {
			latest = e.Name()
		}
	}
	if latest == "" {
		return ""
	}
	return filepath.Join(dir, latest)
}

var packageName = regexp.MustCompile(`^((?:@[a-zA-Z0-9_-]+/)?[a-zA-Z0-9_-][a-zA-Z0-9._-]*)(?:@.+)?$`)

func (c Config) openCodeSkillRoots(cache, profile string) (roots, remote []string) {
	cache = filepath.Join(cache, "opencode")
	packages, _ := os.ReadDir(filepath.Join(cache, "npm"))
	files := []string{filepath.Join(profile, "opencode.json"), filepath.Join(profile, "opencode.jsonc"), c.env("OPENCODE_CONFIG")}
	if dir := c.env("OPENCODE_CONFIG_DIR"); dir != "" {
		files = append(files, filepath.Join(dir, "opencode.json"), filepath.Join(dir, "opencode.jsonc"))
	}
	configs := [][]byte{[]byte(c.env("OPENCODE_CONFIG_CONTENT"))}
	for _, file := range files {
		if filepath.IsAbs(file) {
			configs = append(configs, pluginConfig(file))
		}
	}
	for _, raw := range configs {
		var cfg struct {
			Plugin, Plugins []any
			Skills          json.RawMessage
		}
		if json.Unmarshal(pretty.SpecInPlace(raw), &cfg) != nil {
			continue
		}
		remote = append(remote, openCodeRemoteDirs(cache, cfg.Skills)...)
		for _, item := range append(cfg.Plugin, cfg.Plugins...) {
			if pair, ok := item.([]any); ok && len(pair) > 0 {
				item = pair[0]
			}
			spec, _ := item.(string)
			match := packageName.FindStringSubmatch(spec)
			if match == nil {
				continue
			}
			name := match[1]
			if root := openCodePackage(cache, packages, spec); root != "" {
				roots = append(roots, filepath.Join(root, "node_modules", name))
			}
		}
	}
	return roots, remote
}

func openCodeRemoteDirs(cache string, raw json.RawMessage) []string {
	var urls []string
	if json.Unmarshal(raw, &urls) != nil {
		var legacy struct{ URLs []string }
		if json.Unmarshal(raw, &legacy) != nil {
			return nil
		}
		urls = legacy.URLs
	}
	var dirs []string
	for _, item := range urls {
		u, err := url.Parse(item)
		if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
			continue
		}
		// OpenCode keys each downloaded catalog by its slash-terminated URL.
		key := sha1.Sum([]byte(strings.TrimRight(item, "/") + "/"))
		dirs = append(dirs, filepath.Join(cache, "skills", fmt.Sprintf("%x", key)))
	}
	return dirs
}

func openCodePackage(cache string, packages []os.DirEntry, spec string) string {
	// OpenCode keys npm installs by the first six bytes of the full plugin spec hash.
	hash := sha256.Sum256([]byte(spec))
	suffix := fmt.Sprintf("-%x", hash[:6])
	for _, pkg := range packages {
		if pkg.IsDir() && strings.HasSuffix(pkg.Name(), suffix) {
			return latestPlugin(filepath.Join(cache, "npm", pkg.Name()))
		}
	}
	// Older releases used the literal package spec as the cache directory.
	if filepath.IsLocal(spec) && !strings.Contains(spec, "..") && !SensitiveText(spec) {
		return filepath.Join(cache, "packages", spec)
	}
	return ""
}
