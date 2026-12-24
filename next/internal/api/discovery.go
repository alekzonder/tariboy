package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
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
	version                   string
	model, effort, permission harnesskit.Field
}

type discoveryCache struct {
	path    string
	managed bool
	mu      sync.Mutex
	entries map[[32]byte]suggestions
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
	if d.managed {
		if caps.RequiresProxyModel && p.Model == "" {
			result.Notice = "Specify a model to inspect managed settings"
			return result, nil
		}
		// Apply managed settings without granting discovery a live lease.
		c.Proxy = &harnesskit.Proxy{Provider: caps.Provider, BaseURL: "http://127.0.0.1:0/v1"}
		if err = c.Validate(ctx); err != nil {
			return inspection{}, err
		}
		checked, err := harnesskit.Preflight(ctx, c)
		if err != nil {
			result.Version = checked.Version
			result.Fields["permission_mode"] = checked.Fields["permission_mode"]
			result.Notice = "Managed discovery requires a verified CLI version and mode"
			return result, nil
		}
	}
	return d.query(ctx, c, result, p.Refresh)
}

func (d *discoveryCache) query(ctx context.Context, c harnesskit.Config, result inspection, refresh bool) (inspection, error) {
	key, known := discoveryKey(ctx, c)
	d.mu.Lock()
	old, found := d.entries[key]
	// A failed refresh must not make the next reader see stale choices as fresh.
	if found && refresh {
		old.at = time.Time{}
		d.entries[key] = old
	}
	d.mu.Unlock()
	if known && found && time.Since(old.at) < 5*time.Minute {
		result.apply(old)
		return result, nil
	}
	var err error
	result.Capabilities, err = harnesskit.Discover(ctx, c)
	if ctx.Err() != nil {
		return inspection{}, ctx.Err()
	}
	if !safeVersion.MatchString(result.Version) {
		result.Version = ""
	}
	if err != nil {
		result.Notice = discoveryNotice(err)
		if known && found && (result.Version == "" || result.Version == old.version) {
			result.apply(old)
			result.Stale = true
		}
		return result, nil
	}
	model, effort := result.Fields["model"], result.Fields["effort"]
	if len(model.Values) == 0 && len(effort.Values) == 0 {
		result.Notice = "No suggestions reported by the CLI"
		return result, nil
	}
	if known && result.Version != "" && cacheable(model) && cacheable(effort) {
		d.store(key, suggestions{time.Now(), result.Version, model, effort, result.Fields["permission_mode"]})
	}
	return result, nil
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
		return "Settings discovery unavailable for this harness or version"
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
func discoveryKey(ctx context.Context, c harnesskit.Config) ([32]byte, bool) {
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
	enc.Encode([]any{bin, info.ModTime(), info.Size(), c.Harness, c.Mode, c.Model, c.CWD, cwd, c.Proxy != nil, env})
	for _, path := range settingsFiles(cwd, env) {
		enc.Encode(path)
		data, ok := settingDigest(path)
		if !ok {
			return key, false
		}
		enc.Encode(data)
	}
	if c.Proxy == nil && !fingerprintVersion(ctx, h, bin, c) {
		return key, false
	}
	copy(key[:], h.Sum(nil))
	return key, true
}

func fingerprintVersion(ctx context.Context, h io.Writer, bin string, c harnesskit.Config) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--version")
	cmd.Dir, cmd.Env = c.CWD, c.Env
	cmd.WaitDelay = time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	v := sha256.New()
	cmd.Stdout = v
	if cmd.Run() != nil || bytes.Equal(v.Sum(nil), sha256.New().Sum(nil)) {
		return false
	}
	h.Write(v.Sum(nil))
	return true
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
