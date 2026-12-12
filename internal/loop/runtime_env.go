package loop

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/alekzonder/tariboy/internal/agent"
	"github.com/alekzonder/tariboy/internal/agentdir"
	"github.com/alekzonder/tariboy/internal/harness"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/scriptproto"
)

// shellEnvTimeout bounds sourcing the shell scripts for a script environment:
// a bind, a secret list, and every workflow run wait for it.
var shellEnvTimeout = 30 * time.Second

// ScriptRuntime returns the working directory and environment a script run
// "as the agent" uses: the daemon baseline, the agent's environment and
// secrets, the agent bin directory on PATH, and no tools socket.
func (m *Manager) ScriptRuntime(ctx context.Context, agentName string) (cwd string, env []string, err error) {
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	ag, err := m.cfg.Store.Get(agentName)
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, agent.ErrNotFound) {
		return "", nil, fmt.Errorf("agent %q not found", agentName)
	}
	if err != nil {
		return "", nil, fmt.Errorf("load agent %q: %w", agentName, err)
	}
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	secrets, err := m.cfg.Store.SecretMap(ag.Name)
	if err != nil {
		return "", nil, fmt.Errorf("load secrets of agent %q: %w", agentName, err)
	}
	l := agentdir.New(m.cfg.AgentsDir, ag.Name).WithRuntime(m.cfg.RuntimeDir)
	cwd = cwdOf(ag, l)
	env, err = agentShellEnv(ctx, filepath.Dir(m.cfg.AgentsDir), l.ShellScriptPath(), cwd, agentScriptEnv(m.cfg.BaseEnv, ag, l, secrets, ""))
	if err != nil {
		return "", nil, fmt.Errorf("agent shell scripts of agent %q: %w", agentName, err)
	}
	return cwd, env, nil
}

// agentLaunch is how a process starts as an agent: its environment, its
// command wrapped in the agent shell scripts, and its working directory.
type agentLaunch struct {
	Env  []string
	Argv []string
	Cwd  string
}

// buildAgentLaunch is the one place that computes the launch of a process "as
// the agent", for script runs and for modules. toolsSock is the agent tools
// socket, or "" for a process that must not reach the daemon. extraEnv is
// appended after the agent environment, before bash is looked up.
func buildAgentLaunch(cfg *ManagerConfig, ag agent.Agent, l agentdir.Layout, secrets map[string]string, toolsSock string, extraEnv, command []string) (agentLaunch, error) {
	env := agentScriptEnv(cfg.BaseEnv, ag, l, secrets, toolsSock)
	env = append(env, extraEnv...)
	cwd := cwdOf(ag, l)
	bash, err := harness.FindExecutable("bash", env, cwd)
	if err != nil {
		return agentLaunch{}, errors.New("bash is required for agent shell scripts")
	}
	return agentLaunch{Env: env, Argv: agentShellCommand(bash, filepath.Dir(cfg.AgentsDir), l, command), Cwd: cwd}, nil
}

// ModuleRuntime returns the launch environment of agentName for a module: the
// environment without protocol variables (the module adds its own), the argv
// wrapped in the agent's shell scripts, the working directory and the agent
// directory. toolsSocket false strips the daemon access variables. An unknown
// agent returns an error that wraps agent.ErrNotFound; an existing agent whose
// launch cannot be built returns a *modproto.LaunchError.
func (m *Manager) ModuleRuntime(agentName string, argv []string, toolsSocket bool) (modproto.RuntimeResponse, error) {
	if len(argv) == 0 {
		return modproto.RuntimeResponse{}, errors.New("argv is empty")
	}
	ag, err := m.cfg.Store.Get(agentName)
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, agent.ErrNotFound) {
		return modproto.RuntimeResponse{}, fmt.Errorf("agent %q: %w", agentName, agent.ErrNotFound)
	}
	if err != nil {
		return modproto.RuntimeResponse{}, fmt.Errorf("load agent %q: %w", agentName, err)
	}
	l := agentdir.New(m.cfg.AgentsDir, ag.Name).WithRuntime(m.cfg.RuntimeDir)
	root, err := filepath.Abs(l.Root)
	if err != nil {
		return modproto.RuntimeResponse{}, fmt.Errorf("resolve agent directory: %w", err)
	}
	// From here the agent exists: a failure carries its directory and the
	// text startScript writes into a script log for it.
	secrets, err := m.cfg.Store.SecretMap(ag.Name)
	if err != nil {
		return modproto.RuntimeResponse{}, &modproto.LaunchError{AgentDir: root, Msg: fmt.Sprintf("load agent secrets: %v", err)}
	}
	sock := ""
	if toolsSocket {
		sock = l.Sock()
	}
	launch, err := buildAgentLaunch(&m.cfg, ag, l, secrets, sock, nil, argv)
	if err != nil {
		return modproto.RuntimeResponse{}, &modproto.LaunchError{AgentDir: root, Msg: err.Error()}
	}
	return modproto.RuntimeResponse{Cwd: launch.Cwd, Env: launch.Env, Argv: launch.Argv, AgentDir: root}, nil
}

// agentScriptEnv is the environment of a script that runs as ag: the daemon
// baseline (base, or the process environment when nil), the agent's
// environment and secrets, and the agent bin directory on PATH. toolsSock is
// the agent tools socket, or "" for a script that must not reach it.
func agentScriptEnv(base []string, ag agent.Agent, l agentdir.Layout, secrets map[string]string, toolsSock string) []string {
	env := BuildEnv(baseEnv(base), l.BinDir(), ag.Name, "", toolsSock, false, "", "", ag.Env, secrets)
	if toolsSock != "" {
		return env
	}
	// A script without the tools socket gets none of the variables that reach
	// the socket or the daemon API.
	out := env[:0]
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if !slices.Contains(scriptproto.DaemonAccessEnv, name) {
			out = append(out, kv)
		}
	}
	return out
}

// GlobalShellEnv returns the daemon environment as global-agent-shell.sh under
// baseDir leaves it: the environment of workflow scripts that run as the queue.
func GlobalShellEnv(ctx context.Context, baseDir string) ([]string, error) {
	// The script sees none of the variables that reach the daemon API.
	base := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(scriptproto.DaemonAccessEnv, name)
	})
	env, err := agentShellEnv(ctx, baseDir, "", baseDir, base)
	if err != nil {
		return nil, fmt.Errorf("global agent shell script: %w", err)
	}
	return env, nil
}

// agentShellEnv returns env as the global and agent shell scripts leave it
// after they are sourced the way a harness launch sources them. An empty
// agentScript sources the global script only.
func agentShellEnv(parent context.Context, baseDir, agentScript, cwd string, env []string) ([]string, error) {
	if err := parent.Err(); err != nil {
		return nil, err
	}
	_, globalErr := os.Stat(filepath.Join(baseDir, "global-agent-shell.sh"))
	_, agentErr := os.Stat(agentScript)
	if globalErr != nil && (agentScript == "" || agentErr != nil) {
		return env, nil
	}
	bash, err := harness.FindExecutable("bash", env, cwd)
	if err != nil {
		return nil, errors.New("bash is required for agent shell scripts")
	}
	argv := []string{bash, "-c", agentShellPrelude, "tariboy-agent-shell", filepath.Join(baseDir, "global-agent-shell.sh"), agentScript,
		bash, "-c", `for n in $(compgen -e); do printf '%s=%s\0' "$n" "${!n}"; done`}
	ctx, cancel := context.WithTimeout(parent, shellEnvTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = cwd, env
	// Cancellation kills the scripts' children too, and stops waiting for a pipe
	// one of them still holds.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err := parent.Err(); err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, fmt.Errorf("shell scripts did not finish within %v", shellEnvTimeout)
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) > 0 {
			return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(string(exit.Stderr)))
		}
		return nil, err
	}
	return strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00"), nil
}
