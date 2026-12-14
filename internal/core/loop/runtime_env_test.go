package loop

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/agentdir"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/scriptproto"
	"github.com/alekzonder/tariboy/internal/testutil"
)

func TestWorkflowShellProfiles(t *testing.T) {
	// Sequential because the daemon directory and environment are process-wide.
	m, as, agentsDir, _ := newManager(t, &fakeRunner{})
	base := filepath.Dir(agentsDir)
	t.Chdir(base)
	m.cfg.AgentsDir = "data/agents"
	if err := os.Mkdir("work", 0700); err != nil {
		t.Fatal(err)
	}
	if err := as.Create(agent.Agent{Name: "worker", ImageRef: "basic:latest", Cwd: "work", Env: map[string]string{"SHARED": "agent"}}); err != nil {
		t.Fatal(err)
	}
	if err := as.SecretSet("worker", "SHARED", "secret"); err != nil {
		t.Fatal(err)
	}
	startup := filepath.Join(base, "startup")
	if err := os.WriteFile(startup, []byte(`printf 'noise\0FAKE=startup\0'`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BASH_ENV", startup)
	t.Setenv("AAA_KEEP", "first")
	t.Setenv("SHARED", "base")
	var exports string
	for _, name := range scriptproto.DaemonAccessEnv {
		t.Setenv(name, "daemon")
		exports += `[[ -z "${` + name + `+set}" ]] || exit 4` + "\nexport " + name + "=profile\n"
	}
	global := `printf 'noise\0FAKE=global\0'
export n=preserved EMPTY='' RAW=$'A\xff=B\nC'
export INITIAL="$SHARED" SHARED=global
` + exports
	own := `printf 'noise\0FAKE=agent\0'
export SHARED="$SHARED+own"
`
	writeAgentShellScripts(t, m.cfg.AgentsDir, "worker", global, own)
	env, err := GlobalShellEnv(t.Context(), "data")
	if err != nil {
		t.Error("global setup failed")
	}
	checkProfileExports(t, env, "INITIAL=base", "SHARED=global")
	cwd, env, err := m.ScriptRuntime(t.Context(), "worker")
	if err != nil || cwd != filepath.Join(base, "work") {
		t.Error("relative agent setup failed")
	}
	bin := agentdir.New(filepath.Join(base, m.cfg.AgentsDir), "worker").BinDir()
	if !slices.ContainsFunc(env, func(v string) bool { return strings.HasPrefix(v, "PATH="+bin+":") }) {
		t.Error("agent bin was not made absolute")
	}
	checkProfileExports(t, env, "INITIAL=secret", "SHARED=global+own")
}

func checkProfileExports(t *testing.T, env []string, initial, shared string) {
	t.Helper()
	for _, entry := range []string{"AAA_KEEP=first", "n=preserved", "EMPTY=", "RAW=A\xff=B\nC", initial, shared} {
		if !slices.Contains(env, entry) {
			t.Error("missing or corrupted variable", strings.SplitN(entry, "=", 2)[0])
		}
	}
	seen := map[string]bool{}
	for _, entry := range env {
		name, _, ok := strings.Cut(entry, "=")
		if !ok || seen[name] || name == "FAKE" || slices.Contains(scriptproto.DaemonAccessEnv, name) {
			t.Error("malformed, duplicate, spurious or reserved export")
			return
		}
		seen[name] = true
	}
}

func TestWorkflowShellExportedOptions(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, options, pattern string }{
		{"wildcards", "set +f", "match.json"},
		{"noglob", "set -f", "*.json"},
		{"no errexit", "set +e", "match.json"},
		{"trace", "set -x", "match.json"},
		{"allexport", "set -a", "match.json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			profile := "set -o pipefail\nexport SHELLOPTS\n" + tc.options + "\nexport EXPECTED=$SHELLOPTS\n"
			if err := os.WriteFile(filepath.Join(dir, "global-agent-shell.sh"), []byte(profile), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "match.json"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			env, err := agentShellEnv(t.Context(), dir, "", dir, []string{"PATH=/usr/bin:/bin"})
			if err != nil {
				t.Fatal("could not capture exported shell options")
			}
			if slices.ContainsFunc(env, func(entry string) bool { return strings.HasPrefix(entry, "IFS=") }) {
				t.Error("capture added a private IFS to the environment")
			}
			cmd := exec.CommandContext(t.Context(), "/bin/bash", "-c", `printf '%s' *.json
[[ $SHELLOPTS == "$EXPECTED" ]]`)
			cmd.Dir, cmd.Env = dir, env
			out, err := cmd.Output()
			if err != nil {
				t.Error("downstream Bash did not inherit the profile's shell options")
			}
			if string(out) != tc.pattern {
				t.Error("downstream wildcard expansion changed")
			}
		})
	}
}

func TestWorkflowShellExportedIFS(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "global-agent-shell.sh"), []byte("export IFS REPLY=preserved"), 0600); err != nil {
		t.Fatal(err)
	}
	env, err := agentShellEnv(t.Context(), dir, "", dir, []string{"PATH=/usr/bin:/bin"})
	if err != nil || !slices.Contains(env, "IFS= \t\n") || !slices.Contains(env, "REPLY=preserved") {
		t.Error("capture changed the profile's exported IFS or REPLY")
	}
}

func TestWorkflowShellRejectsFailedOrIncompleteSetup(t *testing.T) {
	t.Parallel()
	m, as, agentsDir, _ := newManager(t, &fakeRunner{})
	if err := as.Create(agent.Agent{Name: "worker", ImageRef: "basic:latest", Cwd: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	for name, script := range map[string]string{
		"stderr":     "echo fictitious >&2; exit 3",
		"errexit":    "false; export NEVER=yes",
		"early exit": "exit 0",
		"oversized":  "printf -v HUGE '%8388608s' x; export HUGE",
		"malformed":  "printf 'invalid\\0' >&3",
	} {
		t.Run(name, func(t *testing.T) {
			writeAgentShellScripts(t, agentsDir, "worker", "", script)
			cwd, env, err := m.ScriptRuntime(t.Context(), "worker")
			if cwd != "" {
				t.Error("setup failure returned a directory")
			}
			checkSetupFailure(t, env, err)
			writeAgentShellScripts(t, agentsDir, "worker", script, "")
			env, err = GlobalShellEnv(t.Context(), filepath.Dir(agentsDir))
			checkSetupFailure(t, env, err)
		})
	}
}

func checkSetupFailure(t *testing.T, env []string, err error) {
	t.Helper()
	var launch *modproto.LaunchError
	if env != nil || !errors.As(err, &launch) || strings.Contains(err.Error(), "fictitious") {
		t.Error("expected a sanitized launch error and no environment")
	}
}

func TestWorkflowShellNoProfileLimits(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	boundary := []string{"K=" + strings.Repeat("x", (8<<20)-4)}
	got, err := agentShellEnv(t.Context(), dir, "", dir, boundary)
	if err != nil || !slices.Equal(got, boundary) {
		t.Error("failed to preserve an environment at the byte limit")
	}
	many := slices.Repeat([]string{"K="}, 65537)
	for _, env := range [][]string{{"=x"}, {"invalid"}, {"A=x\x00B=y"}, {boundary[0] + "x"}, many} {
		got, err := agentShellEnv(t.Context(), dir, "", dir, env)
		checkSetupFailure(t, got, err)
	}
	m, as, _, _ := newManager(t, &fakeRunner{})
	if err := as.Create(agent.Agent{Name: "worker", ImageRef: "basic:latest", Cwd: "work\x00invalid/.."}); err != nil {
		t.Fatal(err)
	}
	_, env, err := m.ScriptRuntime(t.Context(), "worker")
	checkSetupFailure(t, env, err)
}

func TestWorkflowShellBoundsInheritedPipe(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	// Startup runs before the profiles' scoped redirection and inherits the pipe.
	startup := filepath.Join(dir, "startup")
	if err := os.WriteFile(startup, []byte("sleep 4 &\nunset BASH_ENV\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "global-agent-shell.sh"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	env, err := agentShellEnv(t.Context(), dir, "", dir, []string{"PATH=/usr/bin:/bin", "BASH_ENV=" + startup})
	if time.Since(start) > 3*time.Second {
		t.Error("waited for the descendant to exit")
	}
	checkSetupFailure(t, env, err)
}

func TestScriptRuntimeReadSnapshot(t *testing.T) {
	t.Parallel()
	m, as, _, st := newManager(t, &fakeRunner{})
	m.cfg.BaseEnv = []string{"PATH=/usr/bin:/bin"}
	if err := as.Create(agent.Agent{Name: "worker", ImageRef: "basic:latest", Cwd: "one"}); err != nil {
		t.Fatal(err)
	}
	if err := as.SecretSet("worker", "GENERATION", "one"); err != nil {
		t.Fatal(err)
	}
	tx, err := st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	done := make(chan error, 1)
	go func() {
		_, _, err := m.ScriptRuntime(t.Context(), "worker")
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal("could not read during write")
		}
	case <-time.After(time.Second):
		t.Error("environment read waited for the writer")
		_ = tx.Rollback()
		<-done
		return
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	go func() {
		for i := range 50 {
			value := []string{"two", "one"}[i%2]
			if _, err := st.DB.Exec(`BEGIN; UPDATE agents SET cwd=? WHERE name='worker'; UPDATE secrets SET value=? WHERE agent='worker'; COMMIT`, value, value); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	for range 50 {
		cwd, env, err := m.ScriptRuntime(t.Context(), "worker")
		if err != nil || !slices.Contains(env, "GENERATION="+filepath.Base(cwd)) {
			t.Error("mixed agent and secret generations")
			break
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	st.Reader().SetMaxOpenConns(1)
	conn, err := st.Reader().Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		_, _, err := m.ScriptRuntime(ctx, "worker")
		done <- err
	}()
	if !testutil.WaitFor(time.Second, func() bool { return st.Reader().Stats().WaitCount > 0 }) {
		t.Error("never waited on the reader pool")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Error("reader cancellation lost")
		}
	case <-time.After(time.Second):
		t.Error("reader was not released on cancellation")
	}
}

func TestScriptRuntimeLookupErrors(t *testing.T) {
	t.Parallel()
	m, as, _, st := newManager(t, &fakeRunner{})
	ag := agent.Agent{Name: "worker", ImageRef: "basic:latest"}
	if err := as.Create(ag); err != nil {
		t.Fatal(err)
	}
	if err := as.Remove("worker"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := m.ScriptRuntime(ctx, "worker"); !errors.Is(err, context.Canceled) {
		t.Error("cancellation did not precede lookup")
	}
	if _, _, err := m.ScriptRuntime(t.Context(), "worker"); !errors.Is(err, agent.ErrNotFound) {
		t.Error("missing agent was not classified")
	}
	if err := as.Create(ag); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`DROP TABLE secrets`); err != nil {
		t.Fatal(err)
	}
	_, _, err := m.ScriptRuntime(t.Context(), "worker")
	var launch *modproto.LaunchError
	if err == nil || errors.As(err, &launch) || errors.Is(err, agent.ErrNotFound) || strings.Contains(err.Error(), "no such table") {
		t.Error("secret read failed without a sanitized transient error")
	}
}

func TestWorkflowShellKeepsDumpOffProfileFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	profile := filepath.Join(dir, "global-agent-shell.sh")
	if err := os.WriteFile(profile, []byte("exec 3>output\necho hello >&3\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, startup := range []bool{false, true} {
		base := []string{"PATH=/usr/bin:/bin", "SYNTHETIC=fixture"}
		if startup {
			base = append(base, "BASH_ENV="+profile)
		}
		env, err := agentShellEnv(t.Context(), dir, "", dir, base)
		if !startup && (err != nil || !slices.Contains(env, "SYNTHETIC=fixture")) {
			t.Error("could not use descriptor 3 in a profile")
		}
		if startup {
			checkSetupFailure(t, env, err)
		}
		if content, err := os.ReadFile(filepath.Join(dir, "output")); err != nil || string(content) != "hello\n" {
			t.Error("a profile's output file did not contain just its own log line")
		}
	}
}

func TestWorkflowShellDumpLimits(t *testing.T) {
	t.Parallel()
	for _, input := range []string{"K=V\x00", "=V\x00\x00", strings.Repeat("X=\x00", 65537) + "\x00"} {
		out := environmentDump{limit: len(input)}
		if _, err := out.Write([]byte(input)); err != nil {
			t.Fatal(err)
		}
		env, err := out.exports()
		checkSetupFailure(t, env, err)
	}
	out := environmentDump{limit: 4}
	if _, err := out.Write([]byte("X=V\x00\x00")); err == nil || out.buf.Len() != 0 {
		t.Error("accepted an oversized dump")
	}
}

func TestWorkflowShellDumpIsPrivate(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "global-agent-shell.sh"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	startup := filepath.Join(dir, "startup")
	for _, script := range []string{"exec 2>debug; set -x", "exec 3> >(cat >debug)"} {
		if err := os.WriteFile(startup, []byte(script), 0600); err != nil {
			t.Fatal(err)
		}
		env, err := agentShellEnv(t.Context(), dir, "", dir, []string{"PATH=/usr/bin:/bin", "BASH_ENV=" + startup, "SYNTHETIC=fixture"})
		if strings.Contains(script, "set -x") {
			if err != nil || !slices.Contains(env, "SYNTHETIC=fixture") {
				t.Error("could not prepare environment with startup tracing")
			}
		} else {
			checkSetupFailure(t, env, err)
		}
		if content, err := os.ReadFile(filepath.Join(dir, "debug")); err != nil || strings.Contains(string(content), "fixture") {
			t.Error("startup logger received the dump")
		}
	}
}

func TestWorkflowShellStartupRedirection(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "global-agent-shell.sh"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	startup := filepath.Join(dir, "startup")
	base := []string{"PATH=/usr/bin:/bin", "BASH_ENV=" + startup, "SYNTHETIC=fixture"}
	for i, script := range []string{
		`exec 3> >(cat >>debug; printf x >>done) 4>&3`,
		`exec 3> >(cat >>debug; printf x >>done) 9>&3`,
		`exec 3> >(tee -a debug >&3; printf x >>done)`,
	} {
		if err := os.WriteFile(startup, []byte(script), 0600); err != nil {
			t.Fatal(err)
		}
		env, err := agentShellEnv(t.Context(), dir, "", dir, base)
		checkSetupFailure(t, env, err)
		// One logger for each Bash invocation. Wait for both to drain before checking.
		if !testutil.WaitFor(3*time.Second, func() bool {
			info, err := os.Stat(filepath.Join(dir, "done"))
			return err == nil && info.Size() == int64(2*(i+1))
		}) {
			t.Fatal("startup loggers did not finish")
		}
		if log, err := os.ReadFile(filepath.Join(dir, "debug")); err != nil || strings.Contains(string(log), "fixture") {
			t.Error("startup logger received the dump")
		}
	}

	if err := os.WriteFile(startup, []byte("export IFS=' '"), 0600); err != nil {
		t.Fatal(err)
	}
	env, err := agentShellEnv(t.Context(), dir, "", dir, base)
	if err != nil || !slices.Contains(env, "SYNTHETIC=fixture") || !slices.Contains(env, "IFS= ") {
		t.Error("startup IFS was changed or corrupted the dump")
	}
}
