package harnesskit

import (
	"bufio"
	"context"
	"strings"
)

// Discover asks only for metadata. A non-nil error can accompany partial results.
func Discover(ctx context.Context, c Config) (Capabilities, error) {
	caps, err := c.Catalog()
	if err != nil {
		return caps, err
	}
	c.SessionID, c.ForkSessionID = "", ""
	c.MCP = nil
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
	c.Mode, c.discovery = "session", true
	c.Started, c.StartupLease = nil, nil
	c.PermissionMode, c.Effort = "", ""
	if err = c.prepareProxy(ctx); err != nil {
		return caps, err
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
		if _, err = s.initACP(ctx); err == nil {
			err = openCodeModels(ctx, c, bin, &caps)
		}
	}
	caps.Version = s.caps.Version
	return caps, err
}

func codexModels(ctx context.Context, s *Session, c *Capabilities) error {
	model, effort := c.Fields["model"], c.Fields["effort"]
	defer func() { c.Fields["model"], c.Fields["effort"] = model, effort }()
	p := object{"includeHidden": true}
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
	cmd.Dir, cmd.Env = c.CWD, c.environment()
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
