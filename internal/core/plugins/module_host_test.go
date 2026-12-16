package plugins

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// fakeModuleSource writes an installable package of the fake protocol 2
// module (TARIBOY_FAKE_PLUGIN=module) named name at version. Its run.sh
// re-execs the test binary with the module environment; env adds variables.
// The module declares hooks, an agent program t<name> and records to logPath.
func fakeModuleSource(t *testing.T, name, version, logPath string, hooks []string, env ...string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	quotedHooks := make([]string, len(hooks))
	for i, h := range hooks {
		quotedHooks[i] = strconv.Quote(h)
	}
	manifest := fmt.Sprintf(`{"name":%q,"version":%q,"protocol_version":2,"exec":"run.sh",
"hooks":[%s],"agent_bins":[{"name":"t%s","exec":"bin/t%s"}]}`, name, version, strings.Join(quotedHooks, ","), name, name)
	vars := append([]string{"TARIBOY_FAKE_PLUGIN=module", fakeModuleLogEnv + "=" + logPath}, env...)
	for i, v := range vars {
		vars[i] = "'" + v + "'"
	}
	// While the file block beside the log exists, a new life exits at once.
	block := filepath.Join(filepath.Dir(logPath), "block")
	script := "#!/bin/sh\n[ -e '" + block + "' ] && exit 1\nexec env " + strings.Join(vars, " ") + " '" + exe + "'\n"
	files := map[string]string{
		"plugin.json":  manifest,
		"run.sh":       script,
		"bin/t" + name: "#!/bin/sh\necho " + name + "\n",
	}
	for rel, body := range files {
		path := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// installCoreModule installs src the way the daemon installs a module shipped
// beside it (bundled): the fake module declares an agent program, which only
// a core module may.
func installCoreModule(h *Host, src string) (map[string]any, error) {
	return h.install(src, installOptions{bundled: true})
}

// moduleHost is a host with the real exec runner and real timers, for tests
// that run the fake module as a process.
func moduleHost(t *testing.T, mutate func(*HostConfig)) *Host {
	t.Helper()
	s := storetest.Open(t)
	ps := NewStore(s, nil)
	cfg := HostConfig{
		Store: ps, Mail: mail.New(s, time.Now, pluginDirectory{ps}), Tokens: NewTokenRegistry(nil),
		PluginsDir: filepath.Join(testutil.ShortDir(t), "plugins"), DaemonSocket: "/tmp/d.sock",
		EmbeddedSocketDir: filepath.Join(testutil.ShortDir(t), "modules"),
		Log:               slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	if mutate != nil {
		mutate(&cfg)
	}
	h := NewHost(cfg)
	t.Cleanup(h.StopAll)
	return h
}

// readModuleLog returns the records of the fake module.
func readModuleLog(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return strings.Fields(strings.ReplaceAll(strings.TrimSpace(string(raw)), " ", "_"))
}

// waitLog waits until the module log holds a record that has prefix.
func waitLog(t *testing.T, path, prefix string) {
	t.Helper()
	if !testutil.WaitFor(15*time.Second, func() bool {
		return slices.ContainsFunc(readModuleLog(t, path), func(e string) bool { return strings.HasPrefix(e, prefix) })
	}) {
		t.Fatalf("module log never had %q: %v", prefix, readModuleLog(t, path))
	}
}

// waitModuleState waits until the host reports name in state.
func waitModuleState(t *testing.T, h *Host, name, state string) {
	t.Helper()
	var list []map[string]any
	if !testutil.WaitFor(15*time.Second, func() bool {
		list, _ = h.List()
		for _, e := range list {
			if e["name"] == name && e["state"] == state {
				return true
			}
		}
		return false
	}) {
		t.Fatalf("module %s never %s: %v", name, state, list)
	}
}

// startCount is how many lives of the fake module started.
func startCount(t *testing.T, path string) int {
	t.Helper()
	n := 0
	for _, e := range readModuleLog(t, path) {
		if strings.HasPrefix(e, "start_") {
			n++
		}
	}
	return n
}

// wantStopBeforeSignal checks that the life's last records are the
// module.stop hook with reason, then SIGTERM.
func wantStopBeforeSignal(t *testing.T, path, reason string) {
	t.Helper()
	waitLog(t, path, "signal_TERM")
	got := readModuleLog(t, path)
	hook := slices.Index(got, "hook_module.stop_"+reason)
	signal := slices.Index(got, "signal_TERM")
	if hook < 0 || hook > signal {
		t.Fatalf("module log = %v, want hook module.stop %s before signal TERM", got, reason)
	}
}

func TestModuleStopReasons(t *testing.T) {
	t.Parallel()
	stopHook := []string{modproto.HookModuleStop}
	for _, tc := range []struct {
		name   string
		reason string
		mutate func(*HostConfig)
		stop   func(t *testing.T, h *Host, logPath string)
	}{
		{"daemon stop", modproto.StopReasonStop, nil, func(t *testing.T, h *Host, _ string) { h.StopAll() }},
		{"daemon stop with handoff marker", modproto.StopReasonHandoff,
			func(c *HostConfig) { c.StopReason = func() string { return modproto.StopReasonHandoff } },
			func(t *testing.T, h *Host, _ string) { h.StopAll() }},
		{"restart", modproto.StopReasonHandoff, nil, func(t *testing.T, h *Host, _ string) {
			if err := h.Restart("mod"); err != nil {
				t.Fatal(err)
			}
		}},
		{"version switch", modproto.StopReasonHandoff, nil, func(t *testing.T, h *Host, logPath string) {
			if _, err := installCoreModule(h, fakeModuleSource(t, "mod", "2.0.0", logPath, stopHook)); err != nil {
				t.Fatal(err)
			}
		}},
		{"disable", modproto.StopReasonDisable, nil, func(t *testing.T, h *Host, _ string) {
			if _, err := h.Disable("mod"); err != nil {
				t.Fatal(err)
			}
		}},
		{"remove", modproto.StopReasonDisable, nil, func(t *testing.T, h *Host, _ string) {
			if err := h.Remove("mod"); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			logPath := filepath.Join(t.TempDir(), "module.log")
			h := moduleHost(t, tc.mutate)
			if _, err := installCoreModule(h, fakeModuleSource(t, "mod", "1.0.0", logPath, stopHook)); err != nil {
				t.Fatal(err)
			}
			waitModuleState(t, h, "mod", "running")
			tc.stop(t, h, logPath)
			wantStopBeforeSignal(t, logPath, tc.reason)
		})
	}
}

// A module.stop that never answers delays the stop by the hook limit, not
// more: the process is then signalled.
func TestModuleHungStopHookIsBounded(t *testing.T) {
	t.Parallel()
	const hookTimeout = 300 * time.Millisecond
	logPath := filepath.Join(t.TempDir(), "module.log")
	h := moduleHost(t, func(c *HostConfig) { c.HookTimeout = hookTimeout })
	src := fakeModuleSource(t, "mod", "1.0.0", logPath, []string{modproto.HookModuleStop}, fakeModuleHangEnv+"="+modproto.HookModuleStop)
	if _, err := installCoreModule(h, src); err != nil {
		t.Fatal(err)
	}
	waitModuleState(t, h, "mod", "running")
	start := time.Now()
	if _, err := h.Disable("mod"); err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start)
	if elapsed < hookTimeout || elapsed > hookTimeout+defaultStopGrace {
		t.Fatalf("disable took %v, want between %v and %v", elapsed, hookTimeout, hookTimeout+defaultStopGrace)
	}
	wantStopBeforeSignal(t, logPath, modproto.StopReasonDisable)
}

// stateCalls records OnModuleState and the agent program link calls.
type stateCalls struct {
	mu     sync.Mutex
	calls  []string
	refuse error
}

func (s *stateCalls) add(c string) {
	s.mu.Lock()
	s.calls = append(s.calls, c)
	s.mu.Unlock()
}

func (s *stateCalls) get() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls)
}

func (s *stateCalls) wire(c *HostConfig) {
	c.OnModuleState = func(m Manifest, running bool) error {
		s.add(fmt.Sprintf("state %s %v", m.Name, running))
		if running {
			return s.refuse
		}
		return nil
	}
	c.LinkAgentBin = func(name, target string) error {
		s.add("link " + name + " " + filepath.Base(filepath.Dir(filepath.Dir(target))) + "/" + filepath.Base(target))
		return nil
	}
	c.UnlinkAgentBin = func(name string) error {
		s.add("unlink " + name)
		return nil
	}
}

func (s *stateCalls) waitCalls(t *testing.T, want []string) {
	t.Helper()
	if !testutil.WaitFor(15*time.Second, func() bool { return slices.Equal(s.get(), want) }) {
		t.Fatalf("calls = %v, want %v", s.get(), want)
	}
}

// A serving module is announced and its program linked. A crash and a
// restart withdraw nothing (its routes answer 503 meanwhile) and the next life
// announces it again; disable withdraws it.
func TestModuleServingCallbacksFollowLives(t *testing.T) {
	t.Parallel()
	logPath := filepath.Join(t.TempDir(), "module.log")
	calls := &stateCalls{}
	h := moduleHost(t, calls.wire)
	if _, err := installCoreModule(h, fakeModuleSource(t, "mod", "1.0.0", logPath, nil)); err != nil {
		t.Fatal(err)
	}
	up := []string{"state mod true", "link tmod 1.0.0/tmod"}
	down := []string{"state mod false", "unlink tmod"}
	calls.waitCalls(t, up)

	pid := 0
	for _, e := range readModuleLog(t, logPath) {
		if n, ok := strings.CutPrefix(e, "start_"); ok {
			pid, _ = strconv.Atoi(n)
		}
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	calls.waitCalls(t, slices.Concat(up, up))

	if err := h.Restart("mod"); err != nil {
		t.Fatal(err)
	}
	calls.waitCalls(t, slices.Concat(up, up, up))

	if _, err := h.Disable("mod"); err != nil {
		t.Fatal(err)
	}
	calls.waitCalls(t, slices.Concat(up, up, up, down))
}

// A module disabled while it is down after a crash is withdrawn too.
func TestModuleDisabledWhileDownIsWithdrawn(t *testing.T) {
	t.Parallel()
	logPath := filepath.Join(t.TempDir(), "module.log")
	calls := &stateCalls{}
	h := moduleHost(t, calls.wire)
	if _, err := installCoreModule(h, fakeModuleSource(t, "mod", "1.0.0", logPath, nil)); err != nil {
		t.Fatal(err)
	}
	up := []string{"state mod true", "link tmod 1.0.0/tmod"}
	calls.waitCalls(t, up)
	if err := os.WriteFile(filepath.Join(filepath.Dir(logPath), "block"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	pid := 0
	for _, e := range readModuleLog(t, logPath) {
		if n, ok := strings.CutPrefix(e, "start_"); ok {
			pid, _ = strconv.Atoi(n)
		}
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitModuleState(t, h, "mod", "unhealthy")
	if _, err := h.Disable("mod"); err != nil {
		t.Fatal(err)
	}
	calls.waitCalls(t, slices.Concat(up, []string{"state mod false", "unlink tmod"}))
}

// A version switch whose new manifest the daemon refuses withdraws the
// programs of the old version and leaves the module in error.
func TestModuleRefusedVersionSwitchUnlinksOldPrograms(t *testing.T) {
	t.Parallel()
	logPath := filepath.Join(t.TempDir(), "module.log")
	calls := &stateCalls{}
	h := moduleHost(t, func(c *HostConfig) {
		calls.wire(c)
		c.OnModuleState = func(m Manifest, running bool) error {
			calls.add(fmt.Sprintf("state %s %s %v", m.Name, m.Version, running))
			if running && m.Version == "2.0.0" {
				return errors.New("command conflict")
			}
			return nil
		}
	})
	if _, err := installCoreModule(h, fakeModuleSource(t, "mod", "1.0.0", logPath, nil)); err != nil {
		t.Fatal(err)
	}
	calls.waitCalls(t, []string{"state mod 1.0.0 true", "link tmod 1.0.0/tmod"})
	if _, err := installCoreModule(h, fakeModuleSource(t, "mod", "2.0.0", logPath, nil)); err != nil {
		t.Fatal(err)
	}
	calls.waitCalls(t, []string{"state mod 1.0.0 true", "link tmod 1.0.0/tmod", "state mod 2.0.0 true", "unlink tmod"})
	waitModuleState(t, h, "mod", "error")
}

// When the daemon refuses a module, it stops with the reason as its state
// detail and is not restarted.
func TestModuleRefusedActivationStopsWithError(t *testing.T) {
	t.Parallel()
	logPath := filepath.Join(t.TempDir(), "module.log")
	calls := &stateCalls{refuse: errors.New("module mod: route GET /api/x is already owned by the core")}
	h := moduleHost(t, calls.wire)
	if _, err := installCoreModule(h, fakeModuleSource(t, "mod", "1.0.0", logPath, []string{modproto.HookModuleStop})); err != nil {
		t.Fatal(err)
	}
	waitModuleState(t, h, "mod", "error")
	wantStopBeforeSignal(t, logPath, modproto.StopReasonStop)
	view, err := h.Inspect("mod")
	if err != nil {
		t.Fatal(err)
	}
	list, _ := h.List()
	if view["state"] != "error" || !strings.Contains(fmt.Sprintf("%s", list[0]["health"]), "already owned by the core") {
		t.Fatalf("view state %v, list %v", view["state"], list)
	}
	if got := calls.get(); !slices.Equal(got, []string{"state mod true"}) {
		t.Fatalf("calls = %v, want one refused announcement", got)
	}
	// No restart loop: one life only.
	time.Sleep(time.Second) // a restart would start within the 500 ms backoff
	if n := startCount(t, logPath); n != 1 {
		t.Fatalf("lives = %d, want 1", n)
	}
}

func TestModulesWithDiscoveryErrors(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	addEmbedded(t, h)
	if err := h.cfg.Store.Upsert(Record{Name: "broken", Version: "1", ProtocolVersion: modproto.ProtocolV2, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	mods, err := h.ModulesWithError()
	if err == nil || err.Error() != "module broken: manifest unreadable" || len(mods) != 1 || mods[0].Name != "demo" {
		t.Fatalf("missing manifest: modules = %v, error = %v", mods, err)
	}
	if got := h.Modules(); len(got) != 1 || got[0].Name != "demo" {
		t.Fatalf("ordinary listing with missing manifest = %v", got)
	}
	if err := h.cfg.Store.SetEnabled("broken", false); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ModulesWithError(); err != nil {
		t.Fatalf("disabled module: %v", err)
	}
	if _, err := h.cfg.Store.db.Exec(`UPDATE plugins SET types='invalid' WHERE name='broken'`); err != nil {
		t.Fatal(err)
	}
	if got := h.Modules(); got != nil {
		t.Fatalf("ordinary listing with invalid record = %v", got)
	}
}

func TestHostHookAndModules(t *testing.T) {
	t.Parallel()
	logPath := filepath.Join(t.TempDir(), "module.log")
	h := moduleHost(t, nil)
	if err := h.Hook("mod", modproto.HookAgentExport, nil, nil, 0); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("Hook before install = %v, want ErrNotRunning", err)
	}
	if _, err := installCoreModule(h, fakeModuleSource(t, "mod", "1.0.0", logPath, []string{modproto.HookAgentExport})); err != nil {
		t.Fatal(err)
	}
	waitModuleState(t, h, "mod", "running")
	var out struct {
		Hook string `json:"hook"`
	}
	if err := h.Hook("mod", modproto.HookAgentExport, modproto.ExportRequest{Agent: "bob"}, &out, time.Second); err != nil {
		t.Fatal(err)
	}
	if out.Hook != modproto.HookAgentExport {
		t.Fatalf("hook answer = %+v", out)
	}
	waitLog(t, logPath, "hook_agent.export")

	mods := h.Modules()
	if len(mods) != 1 || mods[0].Name != "mod" || !mods[0].Running || !mods[0].Enabled || !mods[0].Bundled ||
		!mods[0].Manifest.HasHook(modproto.HookAgentExport) || len(mods[0].Manifest.AgentBins) != 1 {
		t.Fatalf("Modules = %+v", mods)
	}
	if _, err := h.Disable("mod"); err != nil {
		t.Fatal(err)
	}
	if mods := h.Modules(); len(mods) != 1 || mods[0].Running || mods[0].Enabled {
		t.Fatalf("Modules after disable = %+v", mods)
	}
	if err := h.Hook("mod", modproto.HookAgentExport, nil, nil, 0); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("Hook after disable = %v, want ErrNotRunning", err)
	}
}

// A protocol 1 plugin gets no serving callback and no stop reason hook.
func TestProtocol1LifeHasNoModuleCallbacks(t *testing.T) {
	t.Parallel()
	calls := &stateCalls{}
	h := moduleHost(t, calls.wire)
	rec := sampleRecord("echo")
	cfg := h.supervisorConfig(&runningPlugin{}, manifestFromRecord(rec), Identity{}, SpawnSpec{Name: "echo", Socket: "/x"}, "/pkg", io.Discard)
	if cfg.OnRunning != nil {
		t.Fatal("protocol 1 life has OnRunning")
	}
}

// The drain wait covers the whole stop of a life: the module.stop hook, the
// SIGTERM grace and a margin, so a module that hangs in module.stop and
// ignores SIGTERM is killed before the next life or the file removal.
func TestDrainGraceCoversHookAndStopGrace(t *testing.T) {
	t.Parallel()
	for _, hook := range []time.Duration{0, 300 * time.Millisecond} {
		h := moduleHost(t, func(c *HostConfig) { c.HookTimeout = hook })
		want := hook
		if want == 0 {
			want = modproto.HookTimeout
		}
		if got := h.drainGrace(); got < want+defaultStopGrace+time.Second {
			t.Fatalf("HookTimeout %v: drainGrace = %v, want at least %v", hook, got, want+defaultStopGrace+time.Second)
		}
	}
}

// Restart waits the drain grace, not a shorter fixed time.
func TestRestartWaitsDrainGrace(t *testing.T) {
	t.Parallel()
	var asked []time.Duration
	var mu sync.Mutex
	logPath := filepath.Join(t.TempDir(), "module.log")
	h := moduleHost(t, func(c *HostConfig) {
		c.DrainAfter = func(d time.Duration) <-chan time.Time {
			mu.Lock()
			asked = append(asked, d)
			mu.Unlock()
			return time.After(d)
		}
	})
	if _, err := installCoreModule(h, fakeModuleSource(t, "mod", "1.0.0", logPath, nil)); err != nil {
		t.Fatal(err)
	}
	waitModuleState(t, h, "mod", "running")
	if err := h.Restart("mod"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(asked) == 0 || asked[len(asked)-1] < modproto.HookTimeout+defaultStopGrace {
		t.Fatalf("drain waits = %v, want at least hook timeout plus stop grace", asked)
	}
}

func dependencySource(t *testing.T, name, version, requires string) string {
	t.Helper()
	return writeModuleSource(t, fmt.Sprintf(`{"name":%q,"version":%q,"protocol_version":2,"exec":"run.sh","requires":{"modules":%s}}`, name, version, requires))
}

func TestDependencyInstall(t *testing.T) {
	h, _, ps := newHost(t, nameRunner{})
	t.Cleanup(h.StopAll)
	provider := dependencySource(t, "provider", "1.10.0", "{}")
	for _, src := range []string{
		provider, provider,
		dependencySource(t, "consumer", "1", `{"provider":">=1.9.0"}`),
		dependencySource(t, "unknown", "dev", "{}"),
		dependencySource(t, "any", "1", `{"unknown":"*"}`),
	} {
		if _, err := h.Install(src); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ name, version, requires string }{
		{"provider", "1.11.0", `{"consumer":""}`},
		{"provider", "1.8.0", "{}"},
		{"self", "1", `{"self":"*"}`},
		{"exact", "1", `{"provider":"1.9.0"}`},
		{"floor", "1", `{"unknown":">=0.0.0"}`},
		{"historic", "1", `{"provider":"latest"}`},
		{"missing", "1", `{"absent":"*"}`},
	} {
		_, err := h.Install(dependencySource(t, tc.name, tc.version, tc.requires))
		ue := wantUserError(t, err, "requires_unmet", 409)
		if (tc.name == "self" || tc.version == "1.11.0") && !strings.Contains(ue.Msg, "cycle") {
			t.Errorf("want cycle error, got %v", ue)
		}
		if _, err := os.Stat(h.versionDir(tc.name, tc.version)); !os.IsNotExist(err) {
			t.Errorf("wrote rejected version %+v", tc)
		}
	}
	if _, err := h.Install(dependencySource(t, "pinned", "1", `{"provider":"1.10.0"}`)); err != nil {
		t.Fatal(err)
	}
	if rec, ok, err := ps.Get("provider"); err != nil || !ok || rec.Version != "1.10.0" || !isRunning(h, "provider") {
		t.Fatalf("provider changed: %+v %v", rec, err)
	}
}

func TestDependencyStartup(t *testing.T) {
	h := moduleHost(t, func(cfg *HostConfig) { cfg.ModulesOff = true })
	dir := t.TempDir()
	for _, name := range []string{"zulu", "alpha", "free", "broken"} {
		src := fakeModuleSource(t, name, "1.0.0", filepath.Join(dir, name), nil)
		if name == "alpha" || name == "broken" {
			path := filepath.Join(src, legacyManifestFile)
			body, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, append([]byte(`{"requires":{"modules":{"zulu":"*"}},`), body[1:]...), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := installCoreModule(h, src); err != nil {
			t.Fatal(err)
		}
		if isRunning(h, name) {
			t.Fatal("started with modules off")
		}
	}
	path := filepath.Join(h.versionDir("broken", "1.0.0"), legacyManifestFile)
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	historic := strings.Replace(string(body), `"zulu":"*"`, `"zulu":"latest"`, 1)
	if err := os.WriteFile(path, []byte(historic), 0600); err != nil {
		t.Fatal(err)
	}

	registered := make(chan struct{})
	release := sync.OnceFunc(func() { close(registered) })
	defer release()
	h.cfg.ModulesOff = false
	h.cfg.OnModuleState = func(m Manifest, running bool) error {
		if running && m.Name == "zulu" {
			<-registered
		}
		return nil
	}
	again := reopenHost(t, h)
	if err := again.StartAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitModuleState(t, again, "zulu", "running")
	waitLog(t, filepath.Join(dir, "free"), "start_")
	if startCount(t, filepath.Join(dir, "alpha")) != 0 {
		t.Error("consumer started before registration")
	}
	if isRunning(again, "broken") {
		t.Error("started invalid historic declaration")
	}
	if rec, _, err := again.cfg.Store.Get("broken"); err != nil || rec.State != "error" || !strings.Contains(rec.Health, "latest") {
		t.Errorf("no constraint diagnostic: %+v %v", rec, err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != historic {
		t.Fatal("historic data changed")
	}
	release()
	waitModuleState(t, again, "alpha", "running")
	if _, err := again.Disable("zulu"); err != nil {
		t.Fatal(err)
	}
	if _, ok := again.RunningSocket("zulu"); ok {
		t.Fatal("disabled provider available")
	}
	if _, err := again.Enable("zulu"); err != nil {
		t.Fatal(err)
	}
	waitModuleState(t, again, "zulu", "running")
	if startCount(t, filepath.Join(dir, "alpha")) != 1 {
		t.Error("restarted consumer")
	}
}

func TestDependencyReservation(t *testing.T) {
	h, _, _ := newHost(t, nameRunner{})
	t.Cleanup(h.StopAll)
	if _, err := h.Install(dependencySource(t, "provider", "1.0.0", "{}")); err != nil {
		t.Fatal(err)
	}
	m := Manifest{Name: "consumer", Version: "1.0.0"}
	m.Requires.Modules = map[string]string{"provider": "*"}
	release, err := h.reserveChange(m)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := h.Install(dependencySource(t, "provider", "2.0.0", "{}")); err == nil {
		t.Error("concurrent provider change")
	}
	if err := h.RemoveForOperator("provider", true); err == nil {
		t.Error("concurrent provider removal")
	}
	if _, err := h.Install(dependencySource(t, "free", "1", "{}")); err != nil {
		t.Fatal(err)
	}
}

func TestDependencyRollbackReservation(t *testing.T) {
	h, _, ps := newHost(t, nameRunner{})
	t.Cleanup(h.StopAll)
	h.cfg.ModulesOff = true
	for _, src := range []string{
		dependencySource(t, "provider", "1.0.0", "{}"),
		dependencySource(t, "consumer", "1.0.0", `{"provider":"1.0.0"}`),
	} {
		if _, err := h.Install(src); err != nil {
			t.Fatal(err)
		}
	}
	src := dependencySource(t, "consumer", "2.0.0", "{}")
	m, err := LoadManifest(src)
	if err != nil {
		t.Fatal(err)
	}
	release, err := h.reserveChange(m)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	prior, err := h.capturePriorInstall(m.Name)
	if err != nil {
		t.Fatal(err)
	}
	if err := placeVersion(src, h.versionDir(m.Name, m.Version), m); err != nil {
		t.Fatal(err)
	}
	next := prior.record
	next.Version = m.Version
	// Pause activation after publishing the candidate record, before its marker.
	if err := ps.Upsert(next); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Install(dependencySource(t, "provider", "2.0.0", "{}")); err == nil {
		t.Error("provider changed during consumer activation")
	}
	if err := ps.SetActiveVersion(m.Name, m.Version); err != nil {
		t.Fatal(err)
	}
	marker := blockMarker(t, h, m.Name, true)
	if err := writeActiveVersion(h.dir(m.Name), m.Version); err == nil {
		t.Fatal("expected marker failure")
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := prior.restore(); err != nil {
		t.Fatal(err)
	}
	if err := h.checkInstalledRequirements(prior.record); err != nil {
		t.Fatalf("incompatible rollback: %v", err)
	}
}
