package loop

import (
	"errors"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/agentdir"
	"github.com/alekzonder/tariboy/internal/scriptproto"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestModuleRuntimeEqualsTheScriptLaunch(t *testing.T) {
	m, as, agentsDir, _ := newManager(t, &fakeRunner{})
	t.Setenv("MODULE_RUNTIME_BASELINE", "base")
	workdir := t.TempDir()
	if err := as.Create(agent.Agent{Name: "worker", ImageRef: "basic:latest", Cwd: workdir,
		Env: map[string]string{"AGENT_ONLY": "a"}}); err != nil {
		t.Fatal(err)
	}
	if err := as.SecretSet("worker", "AGENT_TOKEN", "t0k3n"); err != nil {
		t.Fatal(err)
	}
	ag, err := as.Get("worker")
	if err != nil {
		t.Fatal(err)
	}
	secrets, err := as.SecretMap("worker")
	if err != nil {
		t.Fatal(err)
	}
	l := agentdir.New(agentsDir, "worker").WithRuntime(m.cfg.RuntimeDir)
	argv := []string{"sh", "-c", "echo hi"}

	// The launch of a process as the agent, through the shared helper.
	want, err := buildAgentLaunch(&m.cfg, ag, l, secrets, l.Sock(), scriptproto.ProtocolEnv(), argv)
	if err != nil {
		t.Fatal(err)
	}
	got, err := m.ModuleRuntime("worker", argv, true)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Argv, want.Argv) || got.Cwd != want.Cwd || got.Cwd != workdir {
		t.Fatalf("argv/cwd = %v %q, want %v %q", got.Argv, got.Cwd, want.Argv, want.Cwd)
	}
	// The module adds its own protocol variables, so none are present.
	if wantEnv := want.Env[:len(want.Env)-len(scriptproto.ProtocolEnv())]; !slices.Equal(got.Env, wantEnv) {
		t.Fatalf("env differs from the script environment without protocol variables:\n got %v\nwant %v", got.Env, wantEnv)
	}
	if !slices.Contains(got.Env, "AGENT_TOKEN=t0k3n") || !slices.Contains(got.Env, "AGENT_ONLY=a") {
		t.Fatalf("env misses the agent environment or secrets: %v", got.Env)
	}
	for _, kv := range scriptproto.ProtocolEnv() {
		if slices.Contains(got.Env, kv) {
			t.Fatalf("env carries the protocol variable %s", kv)
		}
	}
	wantRoot, _ := filepath.Abs(l.Root)
	if got.AgentDir != wantRoot || !filepath.IsAbs(got.AgentDir) {
		t.Fatalf("AgentDir = %q, want %q", got.AgentDir, wantRoot)
	}
	if got.Argv[len(got.Argv)-1] != "echo hi" {
		t.Fatalf("argv = %v, want the command last", got.Argv)
	}
}

func TestModuleRuntimeToolsSocketFlag(t *testing.T) {
	m, as, _, _ := newManager(t, &fakeRunner{})
	for _, name := range modproto.DaemonAccessEnv {
		t.Setenv(name, "/baseline/"+name)
	}
	if err := as.Create(agent.Agent{Name: "worker", ImageRef: "basic:latest"}); err != nil {
		t.Fatal(err)
	}
	has := func(env []string, name string) bool {
		return slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, name+"=") })
	}
	off, err := m.ModuleRuntime("worker", []string{"true"}, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range modproto.DaemonAccessEnv {
		if has(off.Env, name) {
			t.Errorf("%s present without the tools socket", name)
		}
	}
	on, err := m.ModuleRuntime("worker", []string{"true"}, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range modproto.DaemonAccessEnv {
		if name != "TARIBOY_TOOLS_SOCKET" && has(on.Env, name) {
			t.Errorf("%s reached script", name)
		}
	}
	if len(on.Env) <= len(off.Env) {
		t.Errorf("the tools socket added no variables: %d vs %d", len(on.Env), len(off.Env))
	}
}

func TestModuleRuntimeErrors(t *testing.T) {
	m, as, _, _ := newManager(t, &fakeRunner{})
	if err := as.Create(agent.Agent{Name: "worker", ImageRef: "basic:latest"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ModuleRuntime("ghost", []string{"true"}, false); !errors.Is(err, agent.ErrNotFound) {
		t.Fatalf("unknown agent error = %v, want agent.ErrNotFound", err)
	}
	if _, err := m.ModuleRuntime("worker", nil, false); err == nil || errors.Is(err, agent.ErrNotFound) {
		t.Fatalf("empty argv error = %v", err)
	}
}

// An agent whose launch cannot be built answers a LaunchError with the agent
// directory and the text the daemon wrote into a script log.
func TestModuleRuntimeLaunchFailureCarriesTheAgentDirectory(t *testing.T) {
	t.Parallel()
	m, as, agentsDir, raw := newManager(t, &fakeRunner{})
	if err := as.Create(agent.Agent{Name: "worker", ImageRef: "basic:latest", Cwd: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.DB.Exec(`DROP TABLE secrets`); err != nil {
		t.Fatal(err)
	}
	_, err := m.ModuleRuntime("worker", []string{"true"}, true)
	var le *modproto.LaunchError
	if !errors.As(err, &le) {
		t.Fatalf("err = %v, want a LaunchError", err)
	}
	wantDir, _ := filepath.Abs(agentdir.New(agentsDir, "worker").Root)
	if le.AgentDir != wantDir || !strings.HasPrefix(le.Msg, "load agent secrets: ") || err.Error() != le.Msg {
		t.Fatalf("launch error = %+v (%q), want dir %q and the secrets text", le, err, wantDir)
	}
	if errors.Is(err, agent.ErrNotFound) {
		t.Fatal("a launch failure reads as an unknown agent")
	}
}

// The launch a module gets runs its command after the global and the agent
// shell scripts, as an iteration does.
func TestModuleRuntimeSourcesAgentShellScripts(t *testing.T) {
	t.Parallel()
	m, as, agentsDir, _ := newManager(t, &fakeRunner{})
	if err := as.Create(agent.Agent{Name: "worker", ImageRef: "basic:latest", Cwd: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	writeAgentShellScripts(t, agentsDir, "worker",
		"export FROM_GLOBAL=g SHARED=global TARIBOY_DAEMON_SOCKET=hidden\n",
		"export SHARED=agent TARIBOY_TOOLS_SOCKET=hidden "+strings.Join(modproto.ModuleLaunchEnv, "=hidden ")+"=hidden\n")
	for _, enabled := range []bool{false, true} {
		rt, err := m.ModuleRuntime("worker", []string{"env"}, enabled)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(rt.Argv[0], rt.Argv[1:]...)
		cmd.Dir, cmd.Env = rt.Cwd, rt.Env
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		env := strings.Split(string(out), "\n")
		if !slices.Contains(env, "FROM_GLOBAL=g") || !slices.Contains(env, "SHARED=agent") {
			t.Fatal("missing profile exports")
		}
		for _, kv := range env {
			key, _, _ := strings.Cut(kv, "=")
			if slices.Contains(modproto.DaemonAccessEnv, key) && (!enabled || key != "TARIBOY_TOOLS_SOCKET" || !slices.Contains(rt.Env, kv)) {
				t.Errorf("tools=%v: profile supplied %s", enabled, key)
			}
		}
		socket := agentdir.New(agentsDir, "worker").WithRuntime(m.cfg.RuntimeDir).Sock()
		if enabled && !slices.Contains(env, "TARIBOY_TOOLS_SOCKET="+socket) {
			t.Error("original tools socket missing")
		}
	}
}
