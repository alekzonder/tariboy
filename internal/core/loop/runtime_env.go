package loop

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/agentdir"
	"github.com/alekzonder/tariboy/internal/core/harness"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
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
	ag, secrets, err := m.cfg.Store.RuntimeSnapshot(ctx, agentName)
	if ctx.Err() != nil {
		return "", nil, ctx.Err()
	}
	if errors.Is(err, agent.ErrNotFound) {
		return "", nil, fmt.Errorf("agent %q: %w", agentName, agent.ErrNotFound)
	}
	if err != nil {
		return "", nil, errors.New("agent environment unavailable")
	}
	// Reject NUL before filepath.Abs can clean away a component.
	if strings.ContainsRune(ag.Cwd, 0) || strings.ContainsRune(m.cfg.AgentsDir, 0) {
		return "", nil, environmentFailure()
	}
	agentsDir, err := filepath.Abs(m.cfg.AgentsDir)
	if err != nil {
		return "", nil, environmentFailure()
	}
	l := agentdir.New(agentsDir, ag.Name)
	cwd, err = filepath.Abs(cwdOf(ag, l))
	if err != nil {
		return "", nil, environmentFailure()
	}
	env, err = agentShellEnv(ctx, filepath.Dir(agentsDir), l.ShellScriptPath(), cwd, agentScriptEnv(m.cfg.BaseEnv, ag, l.BinDir(), secrets, ""))
	if err != nil {
		return "", nil, err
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
	bin := l.BinDir()
	if toolsSock != "" {
		var err error
		bin, err = launchBins(cfg.ProgramDir, ag.Name, bin)
		if err != nil {
			return agentLaunch{}, err
		}
	}
	env := agentScriptEnv(cfg.BaseEnv, ag, bin, secrets, toolsSock)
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

// Only launches with an agent socket receive module clients.
func launchBins(programDir func(string) (string, error), name, imageBin string) (string, error) {
	if programDir == nil {
		return imageBin, nil
	}
	dir, err := programDir(name)
	if err != nil {
		return "", err
	}
	if imageBin != "" {
		dir += ":" + imageBin
	}
	return dir, nil
}

// agentScriptEnv is the environment of a script that runs as ag: the daemon
// baseline (base, or the process environment when nil), the agent's
// environment and secrets, and the agent bin directory on PATH. toolsSock is
// the agent tools socket, or "" for a script that must not reach it.
func agentScriptEnv(base []string, ag agent.Agent, bin string, secrets map[string]string, toolsSock string) []string {
	env := BuildEnv(baseEnv(base), bin, ag.Name, "", toolsSock, false, "", "", ag.Env, secrets)
	if toolsSock != "" {
		return env
	}
	return withoutDaemonAccess(env)
}

func withoutDaemonAccess(env []string) []string {
	return slices.DeleteFunc(env, func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(modproto.DaemonAccessEnv, name)
	})
}

// GlobalShellEnv returns the daemon environment as global-agent-shell.sh under
// baseDir leaves it: the environment of workflow scripts that run as the queue.
func GlobalShellEnv(ctx context.Context, baseDir string) ([]string, error) {
	if strings.ContainsRune(baseDir, 0) {
		return nil, environmentFailure()
	}
	baseDir, err := filepath.Abs(baseDir)
	if err != nil {
		return nil, environmentFailure()
	}
	return agentShellEnv(ctx, baseDir, "", baseDir, withoutDaemonAccess(os.Environ()))
}

func environmentFailure() error {
	return &modproto.LaunchError{Msg: "could not prepare script environment"}
}

// The dump uses positional parameters so an exported variable cannot collide
// with its loop variable. Disable startup tracing and verify fd 3 still
// points at the original pipe before writing any values. The extra NUL
// distinguishes completion from an early successful exit.
//
// Save SHELLOPTS before enabling errexit and noglob. If tracing is on,
// switch it off before expanding any values and retain xtrace in the
// saved list only. Keep the saved list in the last argument (${!#}) and
// restore IFS as soon as the export names have been split. Disable
// allexport so assigning IFS cannot add it to the exported names.
const dumpExports = `case $- in
  *x*) set +x; set -- "${SHELLOPTS:+$SHELLOPTS:}xtrace" ;;
  *) set -- "$SHELLOPTS" ;;
esac
set -ef +a
[[ -p /dev/fd/3 && /dev/fd/3 -ef /dev/fd/9 ]]
builtin printf '\0' >&3
( IFS= builtin read -r -t 2 -u 4 && [[ $REPLY == ok ]] )
set -- "${IFS-}" "$1"
IFS=$'\n'
set -- "$1" $(builtin compgen -e) "$2"
IFS=$1
shift
(( $# > 1 ))
while (( $# > 1 )); do
  if builtin test "$1" = SHELLOPTS; then
    builtin printf '%s=%s\0' "$1" "${!#}" >&3
  else
    builtin printf '%s=%s\0' "$1" "${!1}" >&3
  fi
  shift
done
builtin printf '\0' >&3`

// agentShellEnv returns env as the global and agent shell scripts leave it
// after they are sourced the way a harness launch sources them. An empty
// agentScript sources the global script only.
func agentShellEnv(parent context.Context, baseDir, agentScript, cwd string, env []string) ([]string, error) {
	if err := parent.Err(); err != nil {
		return nil, err
	}
	limit := modproto.MaxEnvironmentBytes - 1
	if agentScript != "" {
		limit -= len(cwd)
	}
	if strings.ContainsRune(cwd, 0) || len(env) > modproto.MaxEnvironmentEntries || limit < 0 {
		return nil, environmentFailure()
	}
	remaining := limit
	for _, kv := range env {
		remaining -= len(kv) + 1
		if remaining < 0 || strings.IndexByte(kv, '=') <= 0 || strings.ContainsRune(kv, 0) {
			return nil, environmentFailure()
		}
	}
	global := filepath.Join(baseDir, "global-agent-shell.sh")
	_, globalErr := os.Stat(global)
	_, agentErr := os.Stat(agentScript)
	if os.IsNotExist(globalErr) && (agentScript == "" || os.IsNotExist(agentErr)) {
		return env, nil
	}
	bash, err := harness.FindExecutable("bash", env, cwd)
	if err != nil {
		return nil, environmentFailure()
	}
	ctx, cancel := context.WithTimeout(parent, shellEnvTimeout)
	defer cancel()
	// A logger forwarding fd 3 can relay the acknowledgement probe too.
	// Reserve a separate reference on fd 9 before Bash runs BASH_ENV.
	// Keep stdin disconnected and let each profile use its own descriptors.
	prelude := strings.Replace(agentShellPrelude, `source "$script"`, `source "$script" 3>&- 4>&- 9>&-`, 1)
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", `exec "$@" 3>&1 4<&0 9>&1 >/dev/null </dev/null`, "tariboy-shell",
		bash, "-c", prelude, "tariboy-agent-shell", global, agentScript, bash, "-c", dumpExports)
	cmd.Dir, cmd.Env = cwd, env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	ack, err := cmd.StdinPipe()
	if err != nil {
		return nil, environmentFailure()
	}
	defer ack.Close()
	out := &environmentDump{ack: ack, limit: limit + 1}
	cmd.Stdout = out
	err = cmd.Run()
	if err := parent.Err(); err != nil {
		return nil, err
	}
	if err != nil || ctx.Err() != nil {
		return nil, environmentFailure()
	}
	return out.exports()
}

type environmentDump struct {
	ack   io.Writer
	buf   strings.Builder
	limit int
}

func (d *environmentDump) Write(p []byte) (int, error) {
	// If a startup logger captures both fd 3 and its reference, require
	// the initial NUL to reach the parent on the actual dump pipe too.
	if d.ack != nil {
		if len(p) != 1 || p[0] != 0 {
			return 0, environmentFailure()
		}
		_, err := io.WriteString(d.ack, "ok\n")
		d.ack = nil
		return 1, err
	}
	if len(p) > d.limit-d.buf.Len() {
		return 0, environmentFailure()
	}
	return d.buf.Write(p)
}

func (d *environmentDump) exports() ([]string, error) {
	data, complete := strings.CutSuffix(d.buf.String(), "\x00\x00")
	if !complete || strings.Count(data, "\x00") >= modproto.MaxEnvironmentEntries {
		return nil, environmentFailure()
	}
	for kv := range strings.SplitSeq(data, "\x00") {
		if strings.IndexByte(kv, '=') <= 0 {
			return nil, environmentFailure()
		}
	}
	return withoutDaemonAccess(strings.Split(data, "\x00")), nil
}
