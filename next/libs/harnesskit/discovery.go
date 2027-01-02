package harnesskit

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Discover asks only for metadata. A non-nil error can accompany partial results.
func Discover(ctx context.Context, c Config) (Capabilities, error) {
	caps, err := c.Catalog()
	if err != nil {
		return caps, err
	}
	c.SessionID, c.ForkSessionID = "", ""
	c.metadataOnly()
	if err = c.validate(caps); err != nil {
		return caps, err
	}
	caps.Model, caps.Effort, caps.PermissionMode = c.Model, c.Effort, c.PermissionMode
	if c.Harness == "cursor" || c.Harness == "stub" {
		return caps, ErrUnsupported
	}
	bin, err := c.Executable()
	if err != nil {
		return caps, ErrUnsupported
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c.Mode, c.discovery = "session", &caps
	c.Started, c.StartupLease = nil, nil
	c.PermissionMode, c.Effort = "", ""
	if err = c.prepareProxy(ctx); err != nil {
		return caps, err
	}
	// OpenCode exposes reasoning choices only in an ACP session. Keep
	// metadata probes out of the operator's native conversation database.
	probe := c.Harness == "opencode" && c.nativeProxy() && caps.Mode == "session"
	if probe {
		dir, err := os.MkdirTemp("", "harnesskit-discovery-")
		if err != nil {
			return caps, err
		}
		defer os.RemoveAll(dir)
		c.Env = append(c.Env, "XDG_DATA_HOME="+dir, "XDG_STATE_HOME="+dir, "OPENCODE_DB=:memory:")
	}
	s, err := connect(ctx, c)
	if err != nil {
		return caps, err
	}
	defer s.Close()
	switch c.Harness {
	case "codex":
		if err = s.initCodex(ctx); err == nil {
			err = codexModels(ctx, s, &caps)
		}
	case "claude":
		err = s.openClaude(ctx, c)
		caps.Fields["model"], caps.Fields["effort"] = s.caps.Fields["model"], s.caps.Fields["effort"]
	case "opencode":
		if probe {
			if err = s.openACP(ctx, c); err == nil {
				caps.Fields["effort"] = s.caps.Fields["effort"]
			}
		} else if _, err = s.initACP(ctx); err == nil && !c.nativeProxy() {
			err = openCodeModels(ctx, c, bin, &caps)
		}
	}
	caps.Version = s.caps.Version
	return caps, err
}

func codexModels(ctx context.Context, s *Session, c *Capabilities) error {
	model, effort := c.Fields["model"], c.Fields["effort"]
	defer func() { c.Fields["model"], c.Fields["effort"] = model, effort }()
	p := object{}
	seen := map[string]bool{}
	for {
		r, err := s.call(ctx, "model/list", p)
		if err != nil {
			return err
		}
		if _, ok := r["data"].([]any); !ok {
			return ErrRejected
		}
		for _, m := range list(r, "data") {
			id := str(m, "model")
			if id == "" {
				continue
			}
			model.Values = append(model.Values, id)
			if m["isDefault"] == true {
				model.Default = id
			}
			if id != c.Model && !(c.Model == "" && m["isDefault"] == true) {
				continue
			}
			effort.Default = str(m, "defaultReasoningEffort")
			for _, level := range list(m, "supportedReasoningEfforts") {
				effort.Values = append(effort.Values, str(level, "reasoningEffort"))
			}
		}
		cursor := str(r, "nextCursor")
		if cursor == "" {
			return nil
		}
		if seen[cursor] {
			return ErrRejected
		}
		seen[cursor] = true
		p["cursor"] = cursor
	}
}

func openCodeModels(ctx context.Context, c Config, bin string, caps *Capabilities) error {
	cmd := probeCommand(ctx, bin, "models", "--standalone")
	cmd.Dir = c.CWD
	env, err := c.openCodeEnv(c.environment())
	if err != nil {
		return err
	}
	cmd.Env = env
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return ErrClosed
	}
	model := caps.Fields["model"]
	provider, _, qualified := strings.Cut(caps.Model, "/")
	if c.Proxy != nil && !c.nativeProxy() {
		provider, qualified = "tariboy", true
	}
	stop := context.AfterFunc(ctx, func() { out.Close() })
	defer stop()
	scan := bufio.NewScanner(out)
	for scan.Scan() {
		id := scan.Text()
		prefix, name, ok := strings.Cut(id, "/")
		if !ok || prefix == "" || name == "" || strings.ContainsAny(id, " \t") || qualified && provider != prefix {
			continue
		}
		if c.Proxy != nil && !c.nativeProxy() {
			id = name
		}
		model.Values = append(model.Values, id)
		model.Support = Supported
	}
	caps.Fields["model"] = model
	out.Close()
	if cmd.Wait() != nil || scan.Err() != nil {
		return ErrRejected
	}
	return nil
}

// SettingsFiles lists discovery cache inputs, including absent files.
func SettingsFiles(cwd string, env map[string]string) []string {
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
