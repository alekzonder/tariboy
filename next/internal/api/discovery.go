package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"
)

type inspectRequest struct {
	Name    string `json:"name"`
	Mode    string `json:"mode,omitempty"`
	Model   string `json:"model,omitempty"`
	CWD     string `json:"cwd,omitempty"`
	Refresh bool   `json:"refresh,omitempty"`
}

type inspection struct {
	harnesskit.Capabilities
	Notice string `json:",omitempty"`
	Stale  bool   `json:",omitempty"`
}

type suggestions struct {
	at                        time.Time
	version, notice           string
	model, effort, permission harnesskit.Field
}

type discoveryCache struct {
	path    string
	managed bool
	mu      sync.Mutex
	entries map[[32]byte]suggestions
	pending map[[32]byte]chan struct{}
}

func (d *discoveryCache) environment() []string {
	env := os.Environ()
	if d.path != "" {
		env = append(env, d.path)
	}
	return env
}

func (d *discoveryCache) inspect(ctx context.Context, p inspectRequest) (inspection, error) {
	c := harnesskit.Config{Harness: p.Name, Mode: p.Mode, Model: p.Model, CWD: p.CWD, Env: d.environment()}
	caps, err := c.PermissionCatalog(ctx)
	if err != nil {
		return inspection{}, err
	}
	if c.CWD == "" {
		c.CWD, err = os.Getwd()
		if err != nil {
			return inspection{}, err
		}
	}
	c.Mode = caps.Mode
	if err = c.Validate(ctx); err != nil {
		return inspection{}, err
	}
	caps.Model = p.Model
	result := inspection{Capabilities: caps}
	if !caps.Installed {
		result.Notice = "Harness executable not found on the launch PATH"
		return result, nil
	}
	if caps.Provider == "" {
		result.Notice = "This harness only provides static settings"
		return result, nil
	}
	return d.query(ctx, c, result, p.Refresh)
}

func (d *discoveryCache) query(ctx context.Context, c harnesskit.Config, result inspection, refresh bool) (inspection, error) {
	key, known := discoveryKey(c, d.managed)
	d.mu.Lock()
	if known {
		for d.pending[key] != nil {
			done := d.pending[key]
			d.mu.Unlock()
			select {
			case <-ctx.Done():
				return inspection{}, ctx.Err()
			case <-done:
				refresh = false
			}
			d.mu.Lock()
		}
	}
	old, found := d.entries[key]
	// A failed refresh must not make the next reader see stale choices as fresh.
	if found && refresh {
		old.at = time.Time{}
		d.entries[key] = old
	}
	if known && found && time.Since(old.at) < 5*time.Minute {
		d.mu.Unlock()
		result.apply(old)
		result.Notice = old.notice
		return result, nil
	}
	if known {
		if d.pending == nil {
			d.pending = make(map[[32]byte]chan struct{})
		}
		d.pending[key] = make(chan struct{})
		defer func() {
			d.mu.Lock()
			close(d.pending[key])
			delete(d.pending, key)
			d.mu.Unlock()
		}()
	}
	d.mu.Unlock()
	result, cache, err := discover(ctx, c, result, d.managed)
	if ctx.Err() != nil {
		return inspection{}, ctx.Err()
	}
	if err != nil {
		result.Notice = discoveryNotice(err)
		if known && found {
			result.apply(old)
			result.Stale = true
		}
	} else if known && cache {
		d.remember(key, result)
	}
	return result, nil
}

func discover(ctx context.Context, c harnesskit.Config, result inspection, managed bool) (inspection, bool, error) {
	if managed {
		routes, err := c.ProxyRoutes(ctx)
		if err != nil {
			var missing *harnesskit.ModelRequired
			if errors.As(err, &missing) {
				result.Notice = missing.Error()
				model := result.Fields["model"]
				model.Support, model.Default, model.Values = harnesskit.Supported, "", missing.Models
				result.Fields["model"] = model
				return result, len(missing.Models) != 0, nil
			} else {
				result.Notice = "Cannot verify the proxy route for these settings"
			}
			return result, false, nil
		}
		// Apply managed settings without granting discovery a live lease.
		c.Proxy = &harnesskit.Proxy{Routes: routes, BaseURL: "http://127.0.0.1:0/v1"}
		checked, err := harnesskit.Preflight(ctx, c)
		if err != nil {
			result.Version = checked.Version
			result.Fields["permission_mode"] = checked.Fields["permission_mode"]
			result.Notice = "Managed discovery requires proxy support in this mode"
			return result, false, nil
		}
	}
	var err error
	result.Capabilities, err = harnesskit.Discover(ctx, c)
	if !safeVersion.MatchString(result.Version) {
		result.Version = ""
	}
	if err != nil {
		return result, false, err
	}
	if len(result.Fields["model"].Values) == 0 && len(result.Fields["effort"].Values) == 0 {
		result.Notice = "No suggestions reported by the CLI"
		return result, false, nil
	}
	return result, true, nil
}

func (d *discoveryCache) remember(key [32]byte, r inspection) {
	model, effort := r.Fields["model"], r.Fields["effort"]
	if cacheable(model) && cacheable(effort) {
		d.store(key, suggestions{time.Now(), r.Version, r.Notice, model, effort, r.Fields["permission_mode"]})
	}
}

func (r *inspection) apply(s suggestions) {
	r.Version = s.version
	r.Fields["permission_mode"] = s.permission
	r.Fields["model"], r.Fields["effort"] = s.model, s.effort
}

func discoveryNotice(err error) string {
	switch {
	case errors.Is(err, harnesskit.ErrRejected):
		return "Harness rejected the settings query"
	case errors.Is(err, harnesskit.ErrUnsupported):
		return "Settings discovery unavailable for this harness"
	case errors.Is(err, context.DeadlineExceeded):
		return "Settings query timed out"
	default:
		return "Could not read all settings from the harness"
	}
}

var safeVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
var suggestionID = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_./:+-]{0,255}$`)

func cacheable(field harnesskit.Field) bool {
	if len(field.Values) > 2048 || field.Default != "" && (!suggestionID.MatchString(field.Default) || strings.Contains(field.Default, "://")) {
		return false
	}
	for _, v := range field.Values {
		if !suggestionID.MatchString(v) || strings.Contains(v, "://") {
			return false
		}
	}
	return true
}

func (d *discoveryCache) store(key [32]byte, s suggestions) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.entries == nil {
		d.entries = make(map[[32]byte]suggestions)
	}
	if _, exists := d.entries[key]; !exists && len(d.entries) >= 64 {
		var oldest [32]byte
		for k, v := range d.entries {
			if o, exists := d.entries[oldest]; !exists || v.at.Before(o.at) {
				oldest = k
			}
		}
		delete(d.entries, oldest)
	}
	d.entries[key] = s
}

// Hash settings instead of retaining project paths, environment or credentials.
func discoveryKey(c harnesskit.Config, managed bool) ([32]byte, bool) {
	var key [32]byte
	bin, err := c.Executable()
	if err != nil {
		return key, false
	}
	info, err := os.Stat(bin)
	if err != nil {
		return key, false
	}
	env := map[string]string{}
	for _, item := range c.Env {
		if key, value, ok := strings.Cut(item, "="); ok {
			env[key] = value
		}
	}
	cwd, err := filepath.EvalSymlinks(c.CWD)
	if err != nil || env["HOME"] == "" {
		return key, false
	}
	h := sha256.New()
	enc := json.NewEncoder(h)
	enc.Encode([]any{bin, info.ModTime(), info.Size(), c.Harness, c.Mode, c.Model, c.CWD, cwd, managed, env})
	for _, path := range settingsFiles(cwd, env) {
		enc.Encode(path)
		data, ok := settingDigest(path)
		if !ok {
			return key, false
		}
		enc.Encode(data)
	}
	copy(key[:], h.Sum(nil))
	return key, true
}

func settingDigest(path string) ([]byte, bool) {
	// A harness may resolve overrides relative to its project instead of the daemon.
	if !filepath.IsAbs(path) {
		return nil, false
	}
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return nil, true
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, false
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, 1<<20+1))
	return h.Sum(nil), err == nil && n == info.Size()
}

func settingsFiles(cwd string, env map[string]string) []string {
	var files []string
	add := func(dir string, names ...string) {
		for _, name := range names {
			files = append(files, filepath.Join(dir, name))
		}
	}
	for dir := filepath.Clean(cwd); ; dir = filepath.Dir(dir) {
		add(dir, ".codex/config.toml", ".claude/settings.json", ".claude/settings.local.json", "opencode.json", "opencode.jsonc", ".opencode/opencode.json", ".opencode/opencode.jsonc", ".env")
		if dir == filepath.Dir(dir) {
			break
		}
	}
	home := env["HOME"]
	add(home, ".claude.json", ".codex/config.toml", ".codex/auth.json", ".claude/settings.json", ".claude/.credentials.json", ".local/share/opencode/auth.json", ".config/opencode/opencode.json", ".config/opencode/opencode.jsonc")
	for name, names := range map[string][]string{
		"CODEX_HOME":          {"config.toml", "auth.json"},
		"CLAUDE_CONFIG_DIR":   {"settings.json", ".credentials.json"},
		"XDG_CONFIG_HOME":     {"opencode/opencode.json", "opencode/opencode.jsonc"},
		"XDG_DATA_HOME":       {"opencode/auth.json"},
		"OPENCODE_CONFIG_DIR": {"opencode.json", "opencode.jsonc"},
	} {
		if dir := env[name]; dir != "" {
			add(dir, names...)
		}
	}
	if path := env["OPENCODE_CONFIG"]; path != "" {
		files = append(files, path)
	}
	slices.Sort(files)
	return files
}
