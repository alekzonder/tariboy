// Package harnesskit runs one native harness session over private stdio.
package harnesskit

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

var (
	ErrSessionLost = errors.New("native session not found")
	ErrUnsupported = errors.New("unsupported harness operation or setting")
	ErrBusy        = errors.New("session busy")
	ErrClosed      = errors.New("harness disconnected; delivery uncertain")
	ErrRejected    = errors.New("harness rejected request")
	ErrInvalid     = errors.New("invalid session configuration or input")
)

type Config struct {
	// Started receives the child process group before handshake. An error aborts startup.
	Started func(int) error `json:"-"`
	// StartupLease is inherited as fd 3 so a child holds the host lock even before Started.
	StartupLease *os.File `json:"-"`

	Harness        string         `json:"harness"`
	CWD            string         `json:"cwd"`
	SessionID      string         `json:"session_id,omitempty"`
	Model          string         `json:"model,omitempty"`
	Effort         string         `json:"effort,omitempty"`
	PermissionMode string         `json:"permission_mode,omitempty"`
	HarnessOptions map[string]any `json:"harness_options,omitempty"`
	Env            []string       `json:"-"`
	Proxy          *Proxy         `json:"-"`
}
type Proxy struct {
	BaseURL string `json:"-"`
}
type Support string

const (
	Unknown     Support = "unknown"
	Supported   Support = "supported"
	Unsupported Support = "unsupported"
)

type Field struct {
	Type                    string
	Values                  []string
	Default                 string
	ModelDependent, Mutable bool
}
type Capabilities struct {
	Harness, Transport, Version, Model, Effort, PermissionMode string
	Installed                                                  bool
	History, Resume, Steering, Permissions, Proxy              Support
	Fields, HarnessOptions                                     map[string]Field
}

// These releases were exercised against a controlled upstream (see README).
var verifiedVersion = map[string]string{
	"codex": "0.178.0", "claude": "2.1.346", "opencode": "2.5.1",
}

var commands = map[string][]string{
	"codex":    {"codex", "app-server"},
	"claude":   {"claude", "-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--include-partial-messages", "--permission-prompt-tool", "stdio"},
	"opencode": {"opencode", "acp"},
}

func Inspect(ctx context.Context, name string) (Capabilities, error) {
	if err := ctx.Err(); err != nil {
		return Capabilities{}, err
	}
	cmd, ok := commands[name]
	if !ok {
		return Capabilities{}, ErrUnsupported
	}
	_, err := exec.LookPath(cmd[0])
	caps := Capabilities{Harness: name, Transport: "acp-v1", Installed: err == nil,
		History: Unknown, Resume: Unknown, Steering: Unknown, Permissions: Unknown, Proxy: Unknown,
		Fields: map[string]Field{
			"harness":         {Type: "string", Values: []string{name}},
			"cwd":             {Type: "absolute-path"},
			"model":           {Type: "string", Default: "native"},
			"effort":          {Type: "string", Default: "native", ModelDependent: true},
			"permission_mode": {Type: "string", Default: "native"},
		}, HarnessOptions: map[string]Field{}}
	if name == "claude" {
		caps.Transport = "stream-json"
		caps.Steering = Unsupported
		caps.Fields["permission_mode"] = Field{Type: "string", Default: "native", Values: []string{"default", "plan", "acceptEdits", "dontAsk"}}
	}
	if name == "codex" {
		caps.Transport = "app-server"
		caps.Fields["permission_mode"] = Field{Type: "string", Default: "native", Values: []string{"yolo", "approve-for-me", "on-request", "never", "untrusted", "on-failure"}}
		caps.Fields["effort"] = Field{Type: "string", Default: "native", ModelDependent: true, Values: []string{"none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra", "persistent"}}
		caps.HarnessOptions["sandbox"] = Field{Type: "string", Default: "native", Values: []string{"read-only", "workspace-write", "danger-full-access"}}
	}
	return caps, nil
}

func (c Config) validate(caps Capabilities) error {
	if !filepath.IsAbs(c.CWD) || strings.ContainsRune(c.Model, 0) {
		return ErrInvalid
	}
	for key, value := range c.HarnessOptions {
		opt, ok := caps.HarnessOptions[key]
		v, isString := value.(string)
		if !ok || !isString || !slices.Contains(opt.Values, v) {
			return ErrUnsupported
		}
		if c.PermissionMode == "yolo" || c.PermissionMode == "approve-for-me" {
			return ErrInvalid
		}
	}
	for k, v := range map[string]string{"effort": c.Effort, "permission_mode": c.PermissionMode} {
		if values := caps.Fields[k].Values; v != "" && len(values) > 0 && !slices.Contains(values, v) {
			return ErrUnsupported
		}
	}
	if c.Harness == "claude" && !c.validClaudeArgs() {
		return ErrInvalid
	}
	if c.Proxy != nil {
		return c.validateProxy()
	}
	return nil
}

func (c Config) validateProxy() error {
	u, err := url.Parse(c.Proxy.BaseURL)
	if err != nil || u.Scheme != "http" || !net.ParseIP(u.Hostname()).IsLoopback() || u.Port() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !strings.HasSuffix(c.Proxy.BaseURL, "/v1") {
		return ErrInvalid
	}
	if c.Harness == "opencode" && (c.Model == "" || strings.Contains(c.Model, "/")) {
		return ErrInvalid
	}
	return nil
}

func (c Config) environment() []string {
	env := c.Env
	if env == nil {
		env = os.Environ()
	}
	if c.Proxy == nil {
		return env
	}
	clean := make([]string, 0, len(env))
	for _, kv := range env {
		if !strings.HasPrefix(kv, "ANTHROPIC_") && !strings.HasPrefix(kv, "OPENAI_") && !strings.HasPrefix(kv, "CLAUDE_CODE_USE_") && !strings.HasPrefix(kv, "OPENCODE_CONFIG") && !strings.HasPrefix(kv, "TARIBOY_PROXY_URL=") && !strings.HasPrefix(kv, "CLAUDE_CODE_OAUTH_TOKEN=") {
			clean = append(clean, kv)
		}
	}
	switch c.Harness {
	case "codex":
		return append(clean, "OPENAI_API_KEY=sk-local")
	case "claude":
		return append(clean, "ANTHROPIC_API_KEY=sk-local", "ANTHROPIC_BASE_URL="+strings.TrimSuffix(c.Proxy.BaseURL, "/v1"), "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1")
	default:
		model := "tariboy/" + c.Model
		cfg, _ := json.Marshal(object{"enabled_providers": []string{"tariboy"}, "model": model, "small_model": model, "provider": object{"tariboy": object{
			"npm": "@ai-sdk/openai", "name": "Tariboy", "options": object{"baseURL": c.Proxy.BaseURL, "apiKey": "sk-local"}, "models": object{c.Model: object{"name": c.Model}},
		}}})
		return append(clean, "OPENCODE_CONFIG_CONTENT="+string(cfg), "OPENCODE_DISABLE_AUTOUPDATE=1", "OPENCODE_DISABLE_MODELS_FETCH=1")
	}
}

// Validate checks static settings without starting a harness.
func (c Config) Validate(ctx context.Context) error {
	caps, err := Inspect(ctx, c.Harness)
	if err != nil {
		return err
	}
	return c.validate(caps)
}
