// Package harnesskit runs one harness process, private terminal or native session.
package harnesskit

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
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
	MCP            []MCPServer       `json:"mcp,omitempty"`
	PromptPath     string            `json:"prompt_path,omitempty"`
	Bare           bool              `json:"bare,omitempty"`
	Skills         SkillLaunchConfig `json:"skills,omitempty"`
	Stdout, Stderr io.Writer         `json:"-"`
	TermGrace      time.Duration     `json:"-"`
	Tmux           *TerminalConfig   `json:"-"`
	// Started receives the child process group before handshake. An error aborts startup.
	Started func(int) error `json:"-"`
	// StartupLease is inherited as fd 3 so a child holds the host lock even before Started.
	StartupLease *os.File `json:"-"`

	Mode           string `json:"mode,omitempty"`
	Iteration      bool   `json:"iteration,omitempty"`
	discovery      bool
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
	BaseURL  string `json:"-"`
	Provider string `json:"-"`
}
type Support string

const (
	Unknown     Support = "unknown"
	Supported   Support = "supported"
	Unsupported Support = "unsupported"
)

type Field struct {
	Support                 Support
	Type                    string
	Values                  []string
	Default                 string
	ModelDependent, Mutable bool
}
type Capabilities struct {
	Mode, Provider, VerifiedVersion                                      string
	Modes                                                                []string
	OfflineHistory, ExclusiveHistory, AcceptsOnStart, RequiresProxyModel bool
	Send, Terminal                                                       Support
	Harness, Transport, Version, Model, Effort, PermissionMode           string
	Installed                                                            bool
	History, Resume, Steering, Permissions, Proxy                        Support
	Fields, HarnessOptions                                               map[string]Field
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
	return Catalog(name, "")
}

// ModeFeatures describes the execution lifecycle before a harness starts.
type ModeFeatures struct {
	Session, Terminal, Send bool
}

// DescribeMode needs no executable or handshake. As in Config, an empty mode
// selects a session. Use Catalog to validate a harness and mode together.
func DescribeMode(mode string) ModeFeatures {
	switch mode {
	case "", "session":
		return ModeFeatures{Session: true, Send: true}
	case "tmux":
		return ModeFeatures{Terminal: true, Send: true}
	default:
		return ModeFeatures{}
	}
}

// DefaultExecutionMode selects a mode for a new agent only.
func DefaultExecutionMode(name string) string {
	if _, ok := commands[name]; ok {
		return "session"
	}
	return "exec"
}

// Catalog returns the static schema for one mode. Empty mode selects session.
func Catalog(name, mode string) (Capabilities, error) {
	return Config{Harness: name, Mode: mode}.Catalog()
}

// Catalog checks installation using the same environment as Start.
func (c Config) Catalog() (Capabilities, error) {
	name, mode := c.Harness, c.Mode
	if mode == "" {
		mode = "session"
	}
	modes := []string{"exec", "tmux"}
	if name != "cursor" && name != "stub" {
		if _, ok := commands[name]; !ok {
			return Capabilities{}, ErrUnsupported
		}
		modes = append(modes, "session")
	}
	if !slices.Contains(modes, mode) {
		return Capabilities{}, ErrUnsupported
	}
	features := DescribeMode(mode)
	_, err := c.Executable()
	caps := Capabilities{
		Mode: mode, Modes: modes, Harness: name, Transport: "acp-v1", Installed: err == nil,
		Send: support(features.Send), Terminal: support(features.Terminal),
		History: Unknown, Resume: Unknown, Steering: Unknown, Permissions: Unknown, Proxy: Unknown,
		Fields: map[string]Field{
			"harness":         {Support: Supported, Type: "string", Values: []string{name}},
			"cwd":             {Support: Supported, Type: "absolute-path"},
			"model":           {Support: Supported, Type: "string", Default: "native"},
			"effort":          {Support: Supported, Type: "string", Default: "native", ModelDependent: true},
			"permission_mode": {Support: Supported, Type: "string", Default: "native"},
		}, HarnessOptions: map[string]Field{}}
	switch name {
	case "claude":
		caps.Provider = "anthropic"
	case "codex", "opencode":
		caps.Provider = "openai"
	}
	if !features.Session {
		return processCatalog(caps), nil
	}
	caps.VerifiedVersion = verifiedVersion[name]
	caps.OfflineHistory = name != "opencode"
	caps.ExclusiveHistory = name == "opencode"
	caps.RequiresProxyModel = name == "opencode"
	caps.AcceptsOnStart = name == "codex"
	if name == "opencode" {
		for _, key := range []string{"model", "effort", "permission_mode"} {
			f := caps.Fields[key]
			f.Support = Unknown
			caps.Fields[key] = f
		}
	}
	if name == "claude" {
		caps.Transport = "stream-json"
		caps.Steering = Unsupported
		caps.Fields["permission_mode"] = Field{Support: Supported, Type: "string", Default: "native", Values: []string{"default", "plan", "acceptEdits", "dontAsk"}}
	}
	if name == "codex" {
		caps.Transport = "app-server"
		caps.Fields["permission_mode"] = Field{Support: Supported, Type: "string", Default: "native", Values: []string{"yolo", "approve-for-me", "on-request", "never", "untrusted", "on-failure"}}
		caps.HarnessOptions["sandbox"] = Field{Support: Supported, Type: "string", Default: "native", Values: []string{"read-only", "workspace-write", "danger-full-access"}}
	}
	return caps, nil
}

func processCatalog(c Capabilities) Capabilities {
	// Process routes must be rechecked separately from the native protocols.
	c.VerifiedVersion = map[string]string{"claude": "2.1.346", "opencode": "2.5.1", "codex": "0.178.0"}[c.Harness]
	c.RequiresProxyModel = c.Harness == "opencode"
	c.Transport = c.Mode
	c.History, c.Resume, c.Steering, c.Permissions = Unsupported, Unsupported, Unsupported, Unsupported
	if c.Provider == "" {
		c.Proxy = Unsupported
	}
	if c.Harness == "stub" {
		c.Fields["model"] = Field{Type: "string", Support: Unsupported}
	}
	if c.Harness != "codex" && c.Harness != "claude" {
		c.Fields["effort"] = Field{Type: "string", Support: Unsupported}
	}
	c.Fields["permission_mode"] = Field{Type: "string", Support: Unsupported}
	if c.Harness == "codex" {
		c.Fields["permission_mode"] = Field{Type: "string", Support: Supported, Default: "yolo", Values: []string{"yolo", "approve-for-me"}}
	}
	return c
}

func (c Config) validate(caps Capabilities) error {
	if err := c.validateMCP(); err != nil {
		return err
	}
	if !filepath.IsAbs(c.CWD) || strings.ContainsRune(c.CWD, 0) {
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
	for k, v := range map[string]string{"model": c.Model, "effort": c.Effort, "permission_mode": c.PermissionMode} {
		if v == "" {
			continue
		}
		if !utf8.ValidString(v) || strings.ContainsAny(v, "\x00\r\n") || strings.HasPrefix(v, "-") || strings.TrimSpace(v) != v {
			return ErrInvalid
		}
		f := caps.Fields[k]
		if f.Support == Unsupported || k == "permission_mode" && len(f.Values) > 0 && !slices.Contains(f.Values, v) {
			return ErrUnsupported
		}
	}
	if DescribeMode(caps.Mode).Session && c.Harness == "claude" && c.SessionID != "" && !claudeID.MatchString(c.SessionID) {
		return ErrInvalid
	}
	if c.Proxy != nil {
		return c.validateProxy(caps)
	}
	return nil
}

func (c Config) validateProxy(caps Capabilities) error {
	if caps.Provider == "" || c.Proxy.Provider != "" && c.Proxy.Provider != caps.Provider {
		return ErrUnsupported
	}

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
	if err := ctx.Err(); err != nil {
		return err
	}
	caps, err := c.Catalog()
	if err != nil {
		return err
	}
	return c.validate(caps)
}
