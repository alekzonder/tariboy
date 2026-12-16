package modulehost

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/testutil"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func supervisedFixture(t *testing.T, core string, m Manifest, check string) BundledModule {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(filepath.Dir(core), m.Exec)
	script := "#!/bin/sh\nif [ \"$1\" = manifest ]; then echo '" + string(raw) + "'; exit; fi\n" +
		"[ \"$TARIBOY_DAEMON_SOCKET\" = '" + core + "' ] || exit 1\n" +
		check + " || exit 1\nexec env TARIBOY_FAKE_MODULE=module '" + exe + "'\n"
	if err := testutil.WriteExecutable(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return BundledModule{Manifest: m, Executable: path}
}

// These siblings print different declarations and run the test module on
// real sockets. A wrong private socket or Tasks environment fails the start.
func supervisedFixtures(t *testing.T) (TasksLaunch, BundledModule) {
	t.Helper()
	dir := t.TempDir()
	core := filepath.Join(dir, "private.sock")
	launch := TasksLaunch{CoreSocket: core, TaskConfig: bundled.TaskConfig{CustomerLogin: "alice", Attempted: make(chan struct{})}}
	launch.Source = supervisedFixture(t, core, Manifest{Name: "tasks", Version: "1.0.0", ProtocolVersion: 2, Exec: "tariboy-module-tasks",
		Permissions: []string{modproto.PermAgentsReferences}}, `[ "$TARIBOY_TASKS_CUSTOMER_LOGIN" = alice ]`)
	launch.CallService = func(_ context.Context, module, service string, _, out any) error {
		if module != "tasks" || service != "startup.status" {
			t.Errorf("unexpected poll %s.%s", module, service)
		}
		return json.Unmarshal([]byte(`{"ready":true,"attempted":true}`), out)
	}
	return launch, supervisedFixture(t, core, Manifest{Name: "assessments", Version: "2.0.0", ProtocolVersion: 2, Exec: "tariboy-module-assessments",
		Permissions: []string{modproto.PermIterationsImages, modproto.PermAIUsage, "modules.call:tasks"},
		Hooks:       []string{modproto.HookMaintenanceNightly}}, `[ -z "$TARIBOY_TASKS_INSTALLATION_ID" ]`)
}

func prepareSiblings(t *testing.T, h *Host, launch TasksLaunch, src BundledModule) {
	t.Helper()
	if enabled, err := launch.prepare(t, h); err != nil || !enabled {
		t.Fatalf("Tasks enabled = %v, %v", enabled, err)
	}
	if _, err := h.prepareProvider(t.Context(), src, launch.CoreSocket, bundled.Assessments()); err != nil {
		t.Fatal(err)
	}
	if h.serving["tasks"] == nil || h.serving["assessments"] == nil || len(h.running) != 0 || h.cfg.Tokens.Count() != 0 {
		t.Fatal("expected both declarations before either process starts")
	}
	if len(h.serving["tasks"].manifest.State.OperatorDeadlines) == 0 || len(h.serving["assessments"].manifest.State.OperatorDeadlines) != 0 {
		t.Fatal("workflow deadlines belong only to Tasks")
	}
}

func waitSupervised(t *testing.T, h *Host, name string) Identity {
	t.Helper()
	if !testutil.WaitFor(10*time.Second, func() bool {
		socket, _, release, ok := h.AgentSocket(name)
		if release == nil {
			return false
		}
		release()
		return ok && socket == filepath.Join(h.cfg.EmbeddedSocketDir, name+".sock")
	}) {
		t.Fatalf("%s never accepted tools", name)
	}
	h.mu.Lock()
	rp := h.running[name]
	h.mu.Unlock()
	rp.mu.Lock()
	token := rp.token
	rp.mu.Unlock()
	id := resolveLiveToken(t, h.cfg.Tokens, token)
	if id.Name != name || !id.TrustedModule() {
		t.Fatalf("%s missing trusted identity", name)
	}
	return id
}

func TestSupervisedSiblingDrain(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	launch, src := supervisedFixtures(t)
	prepareSiblings(t, h, launch, src)
	if err := h.StartAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	tasks := waitSupervised(t, h, "tasks")
	assessments := waitSupervised(t, h, "assessments")
	if !tasks.CanReferenceAgents() || assessments.CanReferenceAgents() || !slices.Equal(assessments.Permissions, src.Manifest.Permissions) {
		t.Fatal("unexpected grants")
	}
	if err := h.RemoveForOperator("assessments", false); err != ErrRunning {
		t.Fatalf("running removal = %v", err)
	}
	_, _, release, ok := h.AgentSocket("assessments")
	if !ok || release == nil {
		t.Fatal("no tools reservation")
	}
	finish := sync.OnceFunc(release)
	defer finish()
	disabled := make(chan error, 1)
	go func() { _, err := h.Disable("assessments"); disabled <- err }()
	if !testutil.WaitFor(5*time.Second, func() bool { _, ok := h.RunningSocket("assessments"); return !ok }) {
		t.Fatal("still running during disable")
	}
	if !h.HasActiveTools(assessments) || h.HasActiveTools(tasks) {
		t.Fatal("wrong callback lifetime")
	}
	if err := h.Restart("assessments"); err == nil {
		t.Fatal("overlapping operation succeeded")
	}
	if err := h.Restart("tasks"); err != nil {
		t.Fatal(err)
	}
	next := waitSupervised(t, h, "tasks")
	if next.Lifetime() == tasks.Lifetime() || !h.HasActiveTools(assessments) {
		t.Fatal("restarting Tasks disrupted draining sibling")
	}
	select {
	case <-assessments.Lifetime():
		t.Fatal("revoked while draining")
	default:
	}
	finish()
	select {
	case err := <-disabled:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("disable did not finish")
	}
	select {
	case <-assessments.Lifetime():
	default:
		t.Fatal("old token still live")
	}
	if _, err := h.Enable("assessments"); err != nil {
		t.Fatal(err)
	}
	if waitSupervised(t, h, "assessments").Lifetime() == assessments.Lifetime() {
		t.Fatal("token reused")
	}
}

func TestPrepareAssessmentsMissingSibling(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	launch, src := supervisedFixtures(t)
	path := src.Executable
	move := func(from, to string) {
		t.Helper()
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
	}
	move(path, path+".old")
	if _, err := h.prepareProvider(t.Context(), src, launch.CoreSocket, bundled.Assessments()); err != nil {
		t.Fatal(err)
	}
	if h.serving["assessments"] != nil || h.Restart("assessments") != ErrNotFound {
		t.Fatal("missing fresh sibling announced")
	}
	move(path+".old", path)
	reopen := func() *Host {
		host := NewHost(h.cfg)
		t.Cleanup(host.StopAll)
		prepareSiblings(t, host, launch, src)
		return host
	}
	reopen().StopAll()
	move(path, path+".old")
	next := reopen()
	if err := next.StartAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitModuleState(t, next, "assessments", "unhealthy")
	task := waitSupervised(t, next, "tasks")
	if next.cfg.Tokens.Count() != 1 {
		t.Fatal("issued token to missing executable")
	}
	if err := next.RemoveForOperator("assessments", false); err != ErrRunning {
		t.Fatalf("removing starting owner = %v", err)
	}
	move(path+".old", path)
	waitSupervised(t, next, "assessments")
	if next.servingLifetime("tasks") != task.Lifetime() {
		t.Fatal("Tasks replaced during repair")
	}
}

func TestSupervisedRemovalRecovery(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, func(cfg *HostConfig) {
		cfg.OnModuleRemoved = func(name string) error { t.Errorf("unexpected Tasks registration cleanup for %s", name); return nil }
	})
	launch, src := supervisedFixtures(t)
	prepareSiblings(t, h, launch, src)
	const name = "assessments"
	store := h.cfg.Store
	rec, _, err := store.Get(name)
	if err != nil || rec.installationID == "" {
		t.Fatal("missing installation ID", err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := store.db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO module_agent_reference_versions VALUES('tasks','0123456789abcdef0123456789abcdef')")
	if err := h.StartAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitSupervised(t, h, name)
	task := waitSupervised(t, h, "tasks")
	exec("UPDATE modules SET installation_id='other' WHERE name=?", name)
	if err := h.Remove(name); err == nil {
		t.Fatal("removed changed installation")
	}
	exec("UPDATE modules SET installation_id=? WHERE name=?", rec.installationID, name)
	lock, err := os.Create(filepath.Join(h.workdir(name), "module.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Disable(name); err != nil {
		t.Fatal(err)
	}
	if err := h.Remove(name); err == nil {
		t.Fatal("removed locked workdir")
	}
	if _, err := os.Stat(lock.Name()); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	exec(`CREATE TRIGGER reject BEFORE DELETE ON modules WHEN OLD.name='assessments' BEGIN SELECT RAISE(FAIL,'blocked'); END`)
	if err := h.Remove(name); err == nil {
		t.Fatal("did not interrupt finalization")
	}
	if removed, err := store.HasTombstone(name); err != nil || !removed {
		t.Fatal("missing removal marker", err)
	}
	if _, err := h.Enable(name); err == nil {
		t.Fatal("enabled interrupted removal")
	}
	if err := h.Prepare(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(h.dir(name)); !os.IsNotExist(err) {
		t.Fatalf("recreated directory: %v", err)
	}
	exec("DROP TRIGGER reject")
	if err := h.Remove(name); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.ActiveVersion(name); err != nil || ok {
		t.Fatal("stale version", err)
	}
	if _, err := h.Enable(name); err != nil {
		t.Fatal(err)
	}
	waitSupervised(t, h, name)
	if next, ok, err := store.Get(name); err != nil || !ok || next.installationID == rec.installationID {
		t.Fatal("reinstalled same owner", err)
	}
	if h.servingLifetime("tasks") != task.Lifetime() {
		t.Fatal("Tasks replaced")
	}
	var refs int
	if err := store.db.QueryRow("SELECT count(*) FROM module_agent_reference_versions WHERE module='tasks'").Scan(&refs); err != nil || refs != 1 {
		t.Fatal("lost Tasks references", err)
	}
	if v, ok, err := store.ActiveVersion("tasks"); err != nil || !ok || v != launch.Source.Manifest.Version {
		t.Fatal("lost Tasks version", err)
	}
}

func TestSupervisedPreparationRejectsStaleRecord(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	launch, src := supervisedFixtures(t)
	prepareSiblings(t, h, launch, src)
	// Simulate disable completing between Store.List and marker synchronization.
	rec, ok, err := h.cfg.Store.Get("assessments")
	if err != nil || !ok {
		t.Fatal("missing record", err)
	}
	if _, err := h.Disable(rec.Name); err != nil {
		t.Fatal(err)
	}
	if h.prepareRecord(rec) {
		t.Fatal("prepared a stale enabled record")
	}
	if _, err := os.Stat(h.disabledMarker(rec.Name)); err != nil {
		t.Fatal("lost disabled marker", err)
	}
}

func TestProviderRejectsSubstitution(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	provider := bundled.Tasks(bundled.TaskConfig{})
	provider.Declaration = bundled.Assessments().Declaration
	if _, err := h.PrepareProvider(t.Context(), "", "", "1.0.0", provider); err == nil || len(h.supervised) != 0 {
		t.Fatal("accepted a different module with Tasks launch settings")
	}
}

func TestProviderEnvironmentIsPrivate(t *testing.T) {
	t.Parallel()
	env := []string{"PATH=/usr/bin"}
	for _, provider := range bundled.Providers("1.0.0", "/modules", bundled.TaskConfig{}) {
		if provider.Environment != nil {
			env = append(env, provider.Environment("installation")...)
		}
	}
	if got := scrubProviderKeys(env); !slices.Equal(got, env[:1]) {
		t.Fatalf("inherited private launch settings: %q", got)
	}
}
