package harnesskit

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
)

// sessionNamespace anchors the UUIDv5 derivation of session ids. It is an
// arbitrary fixed UUID; changing it would remap every iteration to a new
// session id, so treat it as stable.
var sessionNamespace = uuid.MustParse("2f1c8d3e-9b4a-4c6d-8e0f-1a2b3c4d5e6f")

// ensureUUID returns a valid UUID string for use as a harness --session-id.
// claude requires --session-id to be a UUID, but tariboy identifies
// iterations with human-readable ids like "daring-sparrow-20260705161437-1".
// A value that already parses as a UUID is passed through unchanged; anything
// else is mapped to a deterministic UUIDv5 so the session id stays stable and
// unique per iteration.
func ensureUUID(sid string) string {
	if sid == "" {
		return uuid.NewString()
	}
	if _, err := uuid.Parse(sid); err == nil {
		return sid
	}
	return uuid.NewSHA1(sessionNamespace, []byte(sid)).String()
}

func probeCommand(ctx context.Context, bin string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	return cmd
}

// Executable resolves the harness program in the launch environment.
func (c Config) Executable() (string, error) {
	switch c.Harness {
	case "cursor":
		return c.executable("agent")
	case "stub":
		env := c.Env
		if env == nil {
			env = os.Environ()
		}
		for i := len(env) - 1; i >= 0; i-- {
			if path, ok := strings.CutPrefix(env[i], "TARIBOY_STUB_HARNESS="); ok {
				if filepath.IsAbs(path) {
					if _, err := exec.LookPath(path); err == nil {
						return path, nil
					}
				}
				break
			}
		}
		return "", ErrUnsupported
	}
	if _, ok := commands[c.Harness]; !ok {
		return "", ErrUnsupported
	}
	return c.executable(c.Harness)
}

// Preflight checks the actual CLI and proxy route without opening a conversation.
// Session protocols check their native handshake independently.
func Preflight(ctx context.Context, c Config) (Capabilities, error) {
	caps, err := c.Catalog()
	if err != nil {
		return caps, err
	}
	if err = c.validate(caps); err != nil {
		return caps, err
	}
	_, err = c.preflight(ctx, &caps)
	return caps, err
}

func (c Config) preflight(ctx context.Context, caps *Capabilities) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	bin, err := c.Executable()
	caps.Installed = err == nil
	if err != nil {
		return "", err
	}
	if DescribeMode(c.Mode).Terminal {
		if _, err = c.executable("tmux"); err != nil {
			return "", err
		}
	}
	if c.Proxy == nil && c.ForkSessionID == "" && (DescribeMode(c.Mode).Session || c.PermissionMode == "" || c.PermissionMode == "default") {
		return bin, nil
	}
	if caps.Provider == "" || caps.VerifiedVersion == "" {
		return "", ErrUnsupported
	}
	version, err := c.probeVersion(ctx, bin)
	if err != nil {
		return "", err
	}
	caps.setVersion(version)
	err = c.checkPermissions(caps)
	if version != caps.VerifiedVersion {
		caps.Version = ""
		if match := semanticVersion.FindStringSubmatch(version); match != nil {
			caps.Version = strings.Join(match[1:], ".")
		}
		if c.Proxy != nil {
			caps.Proxy = Unsupported
			return "", ErrUnsupported
		}
	}
	if err != nil {
		return "", err
	}
	if c.ForkSessionID != "" && caps.Fork != Supported {
		return "", ErrUnsupported
	}
	if c.Proxy != nil {
		caps.Proxy = Supported
	}
	return bin, nil
}

func (c Config) probeVersion(ctx context.Context, bin string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := probeCommand(ctx, bin, "--version")
	cmd.Dir, cmd.Env = c.CWD, c.environment()
	if c.Proxy == nil {
		// Permission checks can run before managed discovery installs a proxy.
		cmd.Env = withoutCredentials(cmd.Env)
	}
	out := &boundedOutput{remaining: 4096}
	cmd.Stdout = out
	if err := cmd.Run(); err != nil || out.remaining == 0 {
		return "", ErrRejected
	}
	version := strings.TrimSpace(out.buf.String())
	switch c.Harness {
	case "claude":
		version = strings.TrimSuffix(version, " (Claude Code)")
	case "codex":
		version = strings.TrimPrefix(version, "codex-cli ")
	case "opencode":
		version = strings.TrimPrefix(version, "opencode v")
	}
	return version, nil
}

func (c Config) launch(bin string) (argv, env []string, err error) {
	tui := DescribeMode(c.Mode).Terminal
	argv = []string{bin}
	env = c.environment()
	switch c.Harness {
	case "stub":
		return append(argv, c.PromptPath), env, nil
	case "codex":
		argv = append(argv, c.codexFlags()...)
	case "claude":
		if !tui {
			argv = append(argv, "-p", "--output-format", "stream-json", "--verbose")
		}
		argv = append(argv, "--session-id", c.SessionID)
		argv = c.claudePermissionArgs(argv)
		argv = c.claudeMCP(argv)
		if c.Proxy != nil {
			argv = append(argv, "--setting-sources", "")
		}
		if c.Effort != "" {
			argv = append(argv, "--effort", c.Effort)
		}
		if !c.Bare {
			env = append([]string{"CLAUDE_CODE_ENABLE_PROMPT_SUGGESTION=false"}, env...)
		}
	case "cursor":
		if !tui {
			argv = append(argv, "-p", "--output-format", "stream-json", "--trust")
		}
	case "opencode":
		if !tui {
			argv = append(argv, "run")
		}
		if tui || c.Proxy != nil || len(c.MCP) > 0 || len(c.Skills.Env) > 0 {
			argv = append(argv, "--standalone")
		}
		env, err = c.openCodeEnv(env)
		if err != nil {
			return nil, nil, err
		}
		if c.Proxy != nil {
			c.Model = "tariboy/" + c.Model
		}
	}
	if c.Model != "" && !(c.Harness == "opencode" && tui) {
		argv = append(argv, "--model", c.Model)
	}
	if c.Bare {
		return argv, env, nil
	}
	argv = append(argv, c.Skills.Args...)
	env = append(env, c.Skills.Env...)
	argv, err = c.withPrompt(argv)
	return argv, env, err
}

func (c Config) withPrompt(argv []string) ([]string, error) {
	// Keep large prompts out of argv except where the TUI requires a tty.
	if c.Harness == "cursor" || DescribeMode(c.Mode).Terminal && c.Harness != "claude" {
		info, err := os.Stat(c.PromptPath)
		if err != nil || info.Size() >= 32*4096 {
			return nil, ErrInvalid
		}
		flag := "--"
		if c.Harness == "opencode" {
			flag = "--prompt"
		}
		// A sentinel preserves trailing newlines in the prompt.
		const positional = `p=$(cat <"$1" && printf .) || exit 1; shift; exec "$@" "${p%.}"`
		argv = append([]string{"/bin/sh", "-c", positional, "prompt", c.PromptPath}, argv...)
		return append(argv, flag), nil
	}
	const stdin = `p=$1; shift; exec "$@" <"$p"`
	return append([]string{"/bin/sh", "-c", stdin, "prompt", c.PromptPath}, argv...), nil
}

func (c Config) codexFlags() []string {
	args := []string{"-c", "allow_login_shell=false", "--cd", c.CWD}
	switch c.PermissionMode {
	case "full-access":
		args = append(args, "--yolo")
	case "auto-review":
		args = append(args, "--approve-for-me")
	case "ask":
		args = append(args, "--sandbox", "workspace-write", "--ask-for-approval", "on-request", "-c", `approvals_reviewer="user"`)
	case "read-only", "deny":
		sandbox := "workspace-write"
		if c.PermissionMode == "read-only" {
			sandbox = "read-only"
		}
		args = append(args, "--sandbox", sandbox, "-c", `approval_policy="never"`)
	}
	if !DescribeMode(c.Mode).Terminal {
		args = append([]string{"exec", "--json", "--skip-git-repo-check"}, args...)
	}
	if c.Proxy != nil {
		args = append(args, "-c", `model_provider="tariboy"`,
			"-c", `model_providers.tariboy.name="Tariboy"`,
			"-c", "model_providers.tariboy.base_url="+strconv.Quote(c.Proxy.BaseURL),
			"-c", `model_providers.tariboy.env_key="OPENAI_API_KEY"`,
			"-c", `model_providers.tariboy.wire_api="responses"`)
	}
	if c.Effort != "" {
		args = append(args, "-c", "model_reasoning_effort="+strconv.Quote(c.Effort))
	}
	for _, server := range c.MCP {
		key := "mcp_servers." + server.nativeName()
		args = append(args, "-c", key+".command="+codexMCPValue(server.Command),
			"-c", key+".args="+codexMCPValue(server.args()))
	}
	return args
}

// OpenCode 2.5.1 accepts --model for run but its TUI reads the config.
func (c Config) openCodeEnv(env []string) ([]string, error) {
	setModel := DescribeMode(c.Mode).Terminal && c.Proxy == nil && c.Model != ""
	if !setModel && len(c.MCP) == 0 {
		return env, nil
	}
	const key = "OPENCODE_CONFIG_CONTENT="
	config := map[string]json.RawMessage{}
	for i := len(env) - 1; i >= 0; i-- {
		if raw, ok := strings.CutPrefix(env[i], key); ok {
			if raw != "" && (json.Unmarshal([]byte(raw), &config) != nil || config == nil) {
				return nil, ErrInvalid
			}
			break
		}
	}
	if setModel {
		config["model"], _ = json.Marshal(c.Model)
	}
	if len(c.MCP) > 0 {
		if err := c.addOpenCodeMCP(config); err != nil {
			return nil, err
		}
	}
	b, err := json.Marshal(config)
	if err != nil || len(key)+len(b) >= 128<<10 {
		return nil, ErrInvalid
	}
	clean := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if !strings.HasPrefix(kv, key) {
			clean = append(clean, kv)
		}
	}
	return append(clean, key+string(b)), nil
}
