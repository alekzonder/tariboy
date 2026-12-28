package module

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/events"
	"github.com/alekzonder/tariboy/next/core/internal/storage"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestMain(m *testing.M) {
	if token := os.Getenv("TARIBOY_MODULE_TOKEN"); token != "" && filepath.Base(os.Args[0]) == "program" {
		fmt.Println("launched", token, os.Getenv("TEST_PRIVATE"))
		if err := os.WriteFile("state", []byte(token), 0600); err != nil {
			os.Exit(1)
		}
		var reg rpckit.Registry
		if version, err := os.ReadFile("version"); err == nil {
			if rpckit.Register(&reg, moduleproto.ContractMethod, func(context.Context, struct{}) (moduleproto.Contract, error) {
				return moduleproto.Contract{Version: string(version), Methods: []rpckit.Method{}}, nil
			}) != nil {
				os.Exit(1)
			}
		}
		if moduleproto.RegisterOperations(&reg) != nil || rpckit.Register(&reg, "text.run", sampleRun) != nil || moduleproto.Serve(context.Background(), filepath.Base(filepath.Dir(os.Getenv("HOME"))), "1", &reg) != nil {
			os.Exit(2)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func newHost(t *testing.T) *Host {
	t.Helper()
	base := t.TempDir()
	runtime, err := os.MkdirTemp("/tmp", "mh")
	check(t, err)
	t.Cleanup(func() { os.RemoveAll(runtime) })
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TARIBOY_BASE_DIR", base)
	t.Setenv("TARIBOY_RUNTIME_DIR", runtime)
	t.Setenv("TEST_PRIVATE", "never-inherit")
	store, err := storage.Open(base)
	check(t, err)
	t.Cleanup(func() { store.Close() })
	bus, err := events.Open(store.DB, 100)
	check(t, err)
	h, err := Open(store, bus, base, runtime, Hooks{
		Catalog:  func() moduleproto.Permissions { return moduleproto.Permissions{Methods: []string{"core.agent.list"}} },
		Registry: func(*Session) *rpckit.Registry { return &rpckit.Registry{} },
	})
	check(t, err)
	check(t, h.Start(t.Context()))
	t.Cleanup(h.Close)
	return h
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	dir := t.TempDir()
	check(t, os.WriteFile(filepath.Join(dir, "module.json"), fmt.Appendf(nil, `{"name":%q,"version":"1","protocol":1,"binary":"program","permissions":{"methods":["core.agent.list"]}}`, name), 0600))
	program, err := os.Executable()
	check(t, err)
	data, err := os.ReadFile(program)
	check(t, err)
	check(t, os.WriteFile(filepath.Join(dir, "program"), data, 0700))
	return dir
}

func TestValidation(t *testing.T) {
	h := newHost(t)
	ctx := t.Context()
	for _, name := range []string{"version", "operation", "update", "rollback", "help", "transcript", "tui"} {
		if _, err := h.Preview(ctx, fixture(t, name)); err == nil {
			t.Fatal("CLI collision", name)
		}
	}
	dir := fixture(t, "sample")
	if _, err := h.Install(ctx, dir, moduleproto.Permissions{}); err == nil {
		t.Fatal("permission escalation")
	}
	check(t, os.Symlink("program", filepath.Join(dir, "extra")))
	if _, err := h.Preview(ctx, dir); err == nil {
		t.Fatal("extra file")
	}
	bin := filepath.Join(dir, "program")
	check(t, os.Remove(bin))
	check(t, os.Rename(filepath.Join(dir, "extra"), bin))
	if _, err := h.Preview(ctx, dir); err == nil {
		t.Fatal("symlink binary")
	}
}

func TestLifecycle(t *testing.T) {
	h := newHost(t)
	ctx := t.Context()
	installed := func(want bool) {
		t.Helper()
		var got bool
		check(t, h.store.Update(ctx, func(tx *sql.Tx) error {
			var err error
			got, err = Installed(ctx, tx, "sample")
			return err
		}))
		if got != want {
			t.Fatalf("installed = %t, want %t", got, want)
		}
	}
	dir := fixture(t, "sample")
	m, err := h.Preview(ctx, dir)
	check(t, err)
	_, err = h.Install(ctx, dir, m.Permissions)
	check(t, err)
	if _, err = h.Install(ctx, dir, m.Permissions); err == nil {
		t.Fatal("duplicate install")
	}
	check(t, h.Enable(ctx, m.Name))
	first := h.Ready(m.Name)
	state := filepath.Join(os.Getenv("TARIBOY_BASE_DIR"), "modules", m.Name, "data", "state")
	token, err := os.ReadFile(state)
	check(t, err)
	check(t, h.Restart(ctx, m.Name))
	second := h.Ready(m.Name)
	next, err := os.ReadFile(state)
	check(t, err)
	if first == nil || second == nil || first.Context.Err() == nil || first == second || string(token) == string(next) {
		t.Fatal("stale session")
	}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Module-Name", m.Name)
	req.Header.Set("X-Module-Version", m.Version)
	req.Header.Set("X-Module-Protocol", "1")
	req.Header.Set("Authorization", "Bearer "+string(token))
	rec := httptest.NewRecorder()
	h.server(second, string(next), nil, nil).Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatal("old token accepted")
	}
	check(t, h.Disable(ctx, m.Name))
	installed(true)
	if len(h.Active()) != 0 || second.Context.Err() == nil {
		t.Fatal("not revoked")
	}
	logs, err := h.Logs(ctx, m.Name)
	check(t, err)
	if !strings.Contains(logs, "launched") || strings.Contains(logs, string(next)) || strings.Contains(logs, "never-inherit") {
		t.Fatal("missing or unsafe logs")
	}
	check(t, h.Uninstall(ctx, m.Name, false))
	installed(false)
	_, err = os.Stat(state)
	check(t, err)
	_, err = h.Install(ctx, dir, m.Permissions)
	check(t, err)
	check(t, h.Uninstall(ctx, m.Name, true))
	if _, err = os.Stat(state); !os.IsNotExist(err) {
		t.Fatal("purge failed")
	}
}

func TestCrashLimit(t *testing.T) {
	h := newHost(t)
	ctx := t.Context()
	dir := fixture(t, "sample")
	check(t, os.WriteFile(filepath.Join(dir, "program"), []byte("#!/bin/sh\necho crash\nexit 1\n"), 0700))
	m, err := h.Preview(ctx, dir)
	check(t, err)
	_, err = h.Install(ctx, dir, m.Permissions)
	check(t, err)
	if h.Enable(ctx, m.Name) == nil {
		t.Fatal("accepted crashed module")
	}
	select {
	case <-h.runs[m.Name].done:
	case <-time.After(5 * time.Second):
		t.Fatal("supervisor did not stop")
	}
	logs, err := h.Logs(ctx, m.Name)
	check(t, err)
	if strings.Count(logs, "crash") != 3 || h.Ready(m.Name) != nil {
		t.Fatalf("restart limit: %s", logs)
	}
}

func TestRejectTamperedPackage(t *testing.T) {
	h := newHost(t)
	ctx := t.Context()
	dir := fixture(t, "sample")
	m, err := h.Preview(ctx, dir)
	check(t, err)
	_, err = h.Install(ctx, dir, m.Permissions)
	check(t, err)
	pkg := filepath.Join(h.root, m.Name, "package")
	extra := filepath.Join(pkg, "extra")
	check(t, os.WriteFile(extra, nil, 0600))
	if h.Enable(ctx, m.Name) == nil {
		t.Fatal("unexpected file accepted at launch")
	}
	check(t, h.Disable(ctx, m.Name))
	check(t, os.Remove(extra))
	check(t, os.WriteFile(filepath.Join(pkg, m.Binary), []byte("#!/bin/sh\nexit 0\n"), 0700))
	if err = h.Enable(ctx, m.Name); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("expected digest mismatch, got %v", err)
	}
}

func TestUninstallRejectsRedirect(t *testing.T) {
	h := newHost(t)
	ctx := t.Context()
	dir := fixture(t, "sample")
	m, err := h.Preview(ctx, dir)
	check(t, err)
	_, err = h.Install(ctx, dir, m.Permissions)
	check(t, err)
	parent := filepath.Join(h.root, m.Name)
	target := t.TempDir()
	check(t, os.Rename(parent, filepath.Join(h.root, "saved")))
	check(t, os.WriteFile(filepath.Join(target, "package"), nil, 0600))
	check(t, os.Symlink(target, parent))
	if h.Uninstall(ctx, m.Name, false) == nil {
		t.Fatal("followed symlink during uninstall")
	}
	_, err = os.Stat(filepath.Join(target, "package"))
	check(t, err)
}

func TestRestoreEnabled(t *testing.T) {
	h := newHost(t)
	ctx := t.Context()
	dir := fixture(t, "sample")
	m, err := h.Preview(ctx, dir)
	check(t, err)
	_, err = h.Install(ctx, dir, m.Permissions)
	check(t, err)
	check(t, h.Enable(ctx, m.Name))
	h.Close()
	if h.Ready(m.Name) != nil {
		t.Fatal("active after shutdown")
	}
	check(t, os.RemoveAll(dir))
	resumed, err := Open(h.store, h.bus, filepath.Dir(h.root), h.runtime, h.hooks)
	check(t, err)
	defer resumed.Close()
	check(t, resumed.Start(ctx))
	info, err := resumed.Inspect(ctx, m.Name)
	check(t, err)
	if !info.Enabled || !info.Running {
		t.Fatal("did not restore enabled module")
	}
}

func TestPresenceHints(t *testing.T) {
	h := newHost(t)
	ctx := t.Context()
	dir := fixture(t, "sample")
	m, err := h.Preview(ctx, dir)
	check(t, err)
	_, err = h.Install(ctx, dir, m.Permissions)
	check(t, err)
	ch, unsubscribe := h.bus.Subscribe()
	defer unsubscribe()
	check(t, h.Enable(ctx, m.Name))
	check(t, h.Disable(ctx, m.Name))
	var got []string
	for len(ch) > 0 {
		e := <-ch
		if e.ID == 0 {
			got = append(got, e.Name)
		}
	}
	if strings.Join(got, ",") != "core.module.connected,core.module.disconnected" {
		t.Fatalf("presence hints: %v", got)
	}
}

func TestClosePendingHandshake(t *testing.T) {
	h := newHost(t)
	ctx := t.Context()
	dir := fixture(t, "sample")
	check(t, os.WriteFile(filepath.Join(dir, "program"), []byte("#!/bin/sh\necho waiting\nexec sleep 20\n"), 0700))
	m, err := h.Preview(ctx, dir)
	check(t, err)
	_, err = h.Install(ctx, dir, m.Permissions)
	check(t, err)
	started := make(chan error, 1)
	go func() { started <- h.Enable(ctx, m.Name) }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		logs, err := h.Logs(ctx, m.Name)
		check(t, err)
		if strings.Contains(logs, "waiting") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("did not launch")
		}
		time.Sleep(10 * time.Millisecond)
	}
	now := time.Now()
	h.Close()
	if <-started == nil || time.Since(now) > 2*time.Second {
		t.Fatal("did not interrupt handshake")
	}
}

func TestCursorBeforeReady(t *testing.T) {
	h := newHost(t)
	ctx := t.Context()
	dir := fixture(t, "sample")
	h.hooks.Catalog = func() moduleproto.Permissions {
		return moduleproto.Permissions{Subscriptions: []string{"core.agent.created"}}
	}
	check(t, os.WriteFile(filepath.Join(dir, "module.json"), []byte(`{"name":"sample","version":"1","protocol":1,"binary":"program","permissions":{"subscriptions":["core.agent.created"]}}`), 0600))
	_, err := h.Install(ctx, dir, h.hooks.Catalog())
	check(t, err)
	_, err = h.store.DB.Exec("CREATE TRIGGER fail_cursor BEFORE INSERT ON event_cursors BEGIN SELECT RAISE(FAIL,'cursor rejected'); END")
	check(t, err)
	if err := h.Enable(ctx, "sample"); err == nil || !strings.Contains(err.Error(), "cursor rejected") || h.Ready("sample") != nil {
		t.Fatalf("advertised before registration: %v", err)
	}
	check(t, h.Disable(ctx, "sample"))
	_, err = h.store.DB.Exec("DROP TRIGGER fail_cursor")
	check(t, err)
	check(t, h.Enable(ctx, "sample"))
	var count int
	check(t, h.store.DB.QueryRow("SELECT COUNT(*) FROM event_cursors WHERE consumer='module:sample'").Scan(&count))
	if count != 1 {
		t.Fatal("cursor missing at readiness")
	}
}

func TestUninstallMissing(t *testing.T) {
	h := newHost(t)
	ctx := t.Context()
	dir := fixture(t, "sample")
	for _, purge := range []bool{false, true} {
		_, err := h.Install(ctx, dir, h.hooks.Catalog())
		check(t, err)
		check(t, os.RemoveAll(filepath.Join(h.root, "sample")))
		check(t, h.Uninstall(ctx, "sample", purge))
	}
}

func TestRetryFailedPurge(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("requires enforced directory permissions")
	}
	h := newHost(t)
	ctx := t.Context()
	dir := fixture(t, "sample")
	_, err := h.Install(ctx, dir, h.hooks.Catalog())
	check(t, err)
	data := filepath.Join(h.root, "sample", "data")
	check(t, os.Mkdir(data, 0700))
	check(t, os.WriteFile(filepath.Join(data, "secret"), nil, 0600))
	f, err := os.Open(data)
	check(t, err)
	defer f.Close()
	check(t, f.Chmod(0500))
	err = h.Uninstall(ctx, "sample", true)
	check(t, f.Chmod(0700))
	if err == nil {
		t.Fatal("expected cleanup failure")
	}
	if _, err = h.Install(ctx, dir, h.hooks.Catalog()); err == nil {
		t.Fatal("reinstalled with outstanding purge")
	}
	retry, err := h.PrepareUninstall(ctx, "sample", true)
	check(t, err)
	check(t, retry(ctx))
	_, err = h.Install(ctx, dir, h.hooks.Catalog())
	check(t, err)
	if _, err = os.Stat(data); !os.IsNotExist(err) {
		t.Fatal("retained private data")
	}
}

func TestPurgeRollback(t *testing.T) {
	h := newHost(t)
	ctx := t.Context()
	dir := fixture(t, "sample")
	_, err := h.Install(ctx, dir, h.hooks.Catalog())
	check(t, err)
	_, err = h.store.DB.Exec("CREATE TRIGGER reject_delete BEFORE DELETE ON modules BEGIN SELECT RAISE(FAIL,'keep module'); END")
	check(t, err)
	if err = h.Uninstall(ctx, "sample", true); err == nil {
		t.Fatal("expected purge error")
	}
	check(t, h.Enable(ctx, "sample"))
}

func TestApprovalIdentity(t *testing.T) {
	h := newHost(t)
	ctx := t.Context()
	dir := fixture(t, "sample")
	m, digest, err := h.PreviewDigest(ctx, dir)
	check(t, err)
	install, err := h.PrepareInstall(ctx, dir, m.Permissions, digest)
	check(t, err)
	check(t, os.WriteFile(filepath.Join(dir, m.Binary), []byte("replacement"), 0700))
	if _, err = h.PrepareInstall(ctx, dir, m.Permissions, digest); err == nil {
		t.Fatal("approved changed package")
	}
	if _, err = install(ctx); err == nil {
		t.Fatal("published changed package")
	}
	_, err = h.Install(ctx, dir, m.Permissions)
	check(t, err)
	remove, err := h.PrepareUninstall(ctx, m.Name, true)
	check(t, err)
	check(t, h.Uninstall(ctx, m.Name, false))
	_, err = h.Install(ctx, dir, m.Permissions)
	check(t, err)
	if err = remove(ctx); err == nil {
		t.Fatal("purged replacement")
	}
	_, err = h.Inspect(ctx, m.Name)
	check(t, err)
}

func TestModuleProgress(t *testing.T) {
	h := newHost(t)
	ctx := t.Context()
	dir := fixture(t, "sample")
	check(t, os.WriteFile(filepath.Join(dir, "module.json"), []byte(`{"name":"sample","version":"1","protocol":1,"binary":"program",
 "caller_context":true, "services":[{"name":"text","methods":["run"]}],
 "commands":[{"name":"run","method":"text.run","command":{"path":"sample.run","summary":"Run","model":"operation"},
 "operation":{"stages":{"scan":"Scanning"},"result":{"count":"integer"}}}]}`), 0600))
	_, err := h.Install(ctx, dir, moduleproto.Permissions{})
	check(t, err)
	check(t, h.Enable(ctx, "sample"))
	if _, _, err = h.PrepareOperation(ctx, "sample.text.run", []byte(`{"private":1}`)); err == nil {
		t.Fatal("unexpected argument")
	}
	_, run, err := h.PrepareOperation(ctx, "sample.text.run", []byte("{}"))
	check(t, err)
	var got []moduleproto.Progress
	result, err := run(rpckit.WithAPIVersion(ctx, "1.15.0"), 7, func(p moduleproto.Progress) { got = append(got, p) })
	check(t, err)
	if string(result) != `{"count":1}` || len(got) != 1 || got[0].ID != 7 {
		t.Fatal(string(result), got)
	}
	if out, err := run(ctx, 8, nil); err == nil || out != nil || strings.Contains(err.Error(), "private") {
		t.Fatal("unsafe result", string(out), err)
	}
	cooperative, stop := context.WithCancel(ctx)
	defer stop()
	if _, err := run(cooperative, 11, func(moduleproto.Progress) { stop() }); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation not acknowledged", err)
	}
	started := make(chan struct{})
	done := make(chan error, 1)
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { _, err := run(work, 10, func(moduleproto.Progress) { close(started) }); done <- err }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("provider did not start")
	}
	duplicate, stopDuplicate := context.WithTimeout(ctx, time.Second)
	defer stopDuplicate()
	if _, err := run(duplicate, 10, nil); err == nil || !strings.Contains(err.Error(), "duplicate operation ID") {
		t.Fatal("duplicate operation", err)
	}
	cancel()
	check(t, h.Restart(ctx, "sample"))
	if err := <-done; err == nil || !strings.Contains(err.Error(), "unconfirmed") {
		t.Fatal("lost provider cancellation", err)
	}
	if _, err = run(ctx, 9, nil); err == nil {
		t.Fatal("used replacement provider")
	}
}

func sampleRun(ctx context.Context, in moduleproto.Invocation) (map[string]int, error) {
	if rpckit.APIVersion(ctx) != "" {
		return nil, errors.New("operator API version leaked to module")
	}
	if in.Caller != (moduleproto.Caller{Kind: "operator", Name: "local"}) || string(in.Params) != "{}" {
		return nil, errors.New("missing operation caller")
	}
	id := moduleproto.OperationID(ctx)
	for _, p := range []moduleproto.Progress{{ID: id + 1, Stage: "scan", Total: 1}, {ID: id, Stage: "other", Total: 1}, {ID: id, Stage: "scan", Current: 2, Total: 1}} {
		if err := rpckit.PeerFromContext(ctx).Call(ctx, moduleproto.ProgressMethod, p, nil); err == nil {
			return nil, fmt.Errorf("accepted invalid progress")
		}
	}
	if id == 11 {
		_ = moduleproto.Report(ctx, "scan", 1, 1)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if id == 10 {
		_ = moduleproto.Report(ctx, "scan", 1, 1)
		select {}
	}
	if id == 8 {
		return map[string]int{"private": 1}, nil
	}
	return map[string]int{"count": 1}, moduleproto.Report(ctx, "scan", 1, 1)
}

func TestCleanupApprovalCannotRemoveNewInstall(t *testing.T) {
	h := newHost(t)
	ctx := t.Context()
	staged := filepath.Join(h.root, ".removing-sample")
	check(t, os.Mkdir(staged, 0700))
	remove, err := h.PrepareUninstall(ctx, "sample", true)
	check(t, err)
	check(t, os.Remove(staged))
	_, err = h.Install(ctx, fixture(t, "sample"), h.hooks.Catalog())
	check(t, err)
	if err = remove(ctx); err == nil {
		t.Fatal("cleanup removed new installation")
	}
}

func TestInterruptedUninstall(t *testing.T) {
	for _, purge := range []bool{false, true} {
		t.Run(fmt.Sprintf("retry purge=%t", purge), func(t *testing.T) {
			h := newHost(t)
			ctx := t.Context()
			source := fixture(t, "sample")
			_, err := h.Install(ctx, source, h.hooks.Catalog())
			check(t, err)
			dir := filepath.Join(h.root, "sample")
			data := filepath.Join(dir, "data")
			check(t, os.Mkdir(data, 0700))
			check(t, os.WriteFile(filepath.Join(data, "state"), []byte("keep"), 0600))
			from := dir
			if purge {
				from = filepath.Join(dir, "package")
			}
			staged := filepath.Join(h.root, ".removing-sample")
			check(t, os.Rename(from, staged))
			retry, err := h.PrepareUninstall(ctx, "sample", purge)
			check(t, err)
			check(t, retry(ctx))
			if _, err := h.Inspect(ctx, "sample"); !errors.Is(err, sql.ErrNoRows) {
				t.Fatal("installation still registered", err)
			}
			if _, err := os.Stat(staged); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("staging still present", err)
			}
			_, err = h.Install(ctx, source, h.hooks.Catalog())
			check(t, err)
			got, err := os.ReadFile(filepath.Join(data, "state"))
			if purge && !errors.Is(err, os.ErrNotExist) || !purge && (err != nil || string(got) != "keep") {
				t.Fatal("wrong data after reinstall", string(got), err)
			}
			if err := retry(ctx); err == nil {
				t.Fatal("old cleanup approval removed replacement")
			}
		})
	}
}

func TestInterruptedInstall(t *testing.T) {
	h := newHost(t)
	ctx := t.Context()
	source := fixture(t, "sample")
	dir := filepath.Join(h.root, "sample")
	dest := filepath.Join(dir, "package")
	data := filepath.Join(dir, "data")
	check(t, os.MkdirAll(data, 0700))
	check(t, os.WriteFile(filepath.Join(data, "state"), []byte("keep"), 0600))
	for _, copied := range []bool{false, true} {
		check(t, os.Mkdir(dest, 0700))
		if copied {
			check(t, os.WriteFile(filepath.Join(dest, "program"), []byte("partial"), 0700))
		}
		info, err := h.Install(ctx, source, h.hooks.Catalog())
		check(t, err)
		_, err = h.verify(ctx, info.Manifest)
		check(t, err)
		if got, err := os.ReadFile(filepath.Join(data, "state")); err != nil || string(got) != "keep" {
			t.Fatal("lost retained data", string(got), err)
		}
		check(t, h.Uninstall(ctx, "sample", false))
	}
}

func TestInstallRejectsPackageRedirect(t *testing.T) {
	h := newHost(t)
	dir := filepath.Join(h.root, "sample")
	check(t, os.Mkdir(dir, 0700))
	target := t.TempDir()
	source := fixture(t, "sample")
	dest := filepath.Join(dir, "package")
	check(t, os.Symlink(target, dest))
	if _, err := h.Install(t.Context(), source, h.hooks.Catalog()); err == nil {
		t.Fatal("accepted redirected package")
	}
	check(t, os.Remove(dest))
	check(t, os.Mkdir(dest, 0700))
	check(t, os.WriteFile(filepath.Join(dest, "unexpected"), []byte("keep"), 0600))
	if _, err := h.Install(t.Context(), source, h.hooks.Catalog()); err == nil {
		t.Fatal("accepted unexpected contents")
	}
	if got, err := os.ReadFile(filepath.Join(dest, "unexpected")); err != nil || string(got) != "keep" {
		t.Fatal("lost unexpected file", string(got), err)
	}
}

func TestInstallRechecksRegistration(t *testing.T) {
	h := newHost(t)
	ctx := t.Context()
	source := fixture(t, "sample")
	catalog := h.hooks.Catalog
	var winner Info
	h.hooks.Catalog = func() moduleproto.Permissions {
		// Commit a competing install after Preview took its snapshot.
		h.hooks.Catalog = catalog
		var err error
		winner, err = h.Install(ctx, source, catalog())
		check(t, err)
		return catalog()
	}
	if _, err := h.Install(ctx, source, catalog()); err == nil {
		t.Fatal("duplicate install")
	}
	_, err := h.verify(ctx, winner.Manifest)
	check(t, err)
}

func TestLogTail(t *testing.T) {
	var log output
	const size = 64 << 10
	for _, part := range []string{"discard", strings.Repeat("a", size-4), "tail"} {
		n, err := log.Write([]byte(part))
		if n != len(part) || err != nil {
			t.Fatal(n, err)
		}
	}
	if got := log.String(); got != strings.Repeat("a", size-4)+"tail" {
		t.Fatalf("wrong log tail (%d bytes)", len(got))
	}
	log.rotate("secret-token")
	_, _ = log.Write([]byte("secret-"))
	_, _ = log.Write([]byte("token"))
	for range 2 {
		if got := log.String(); strings.Contains(got, "secret-token") || !strings.HasSuffix(got, "tail[redacted]") {
			t.Fatal("unsafe logs after split token")
		}
		log.rotate("new-token")
	}
}

func TestLogRedactsBeforeTruncation(t *testing.T) {
	t.Parallel()
	const size = 64 << 10
	const token = "fixture-secret"
	tail := strings.Repeat("x", size-len("secret"))
	for _, parts := range [][]string{{token + tail}, {"fixture-", "secret" + tail}, {"fixture-", "secret", tail}} {
		var log output
		log.rotate(token)
		for _, part := range parts {
			n, err := log.Write([]byte(part))
			if err != nil || n != len(part) {
				t.Fatal(n, err)
			}
		}
		checkTail := func() {
			t.Helper()
			if got := log.String(); len(got) != size || !strings.HasSuffix(got, tail) || strings.Contains(got, "secret") {
				t.Fatalf("unsafe or truncated log tail (%d bytes)", len(got))
			}
		}
		checkTail()
		log.rotate("")
		checkTail()
		log.rotate("replacement")
		checkTail()
	}
}

func TestLogHidesPendingTokenPrefix(t *testing.T) {
	t.Parallel()
	var log output
	log.rotate("fixture-secret")
	_, _ = log.Write([]byte("info fixture-"))
	if strings.Contains(log.String(), "fixture-") {
		t.Fatal("exposed partial token between writes")
	}
	_, _ = log.Write([]byte("text off"))
	log.rotate("other-secret")
	_, _ = log.Write([]byte("other-secret"))
	if got := log.String(); got != "info fixture-text off[redacted]" {
		t.Fatalf("unexpected rotated log %q", got)
	}
}

func TestRestoreInterruptedRemoval(t *testing.T) {
	h := newHost(t)
	ctx := t.Context()
	_, err := h.Install(ctx, fixture(t, "sample"), h.hooks.Catalog())
	check(t, err)
	check(t, h.Enable(ctx, "sample"))
	h.Close()
	dir := filepath.Join(h.root, "sample")
	state := filepath.Join(dir, "data", "retained")
	check(t, os.WriteFile(state, []byte("keep"), 0600))
	check(t, os.Rename(dir, filepath.Join(h.root, ".removing-sample")))
	resumed, err := Open(h.store, h.bus, filepath.Dir(h.root), h.runtime, h.hooks)
	check(t, err)
	defer resumed.Close()
	check(t, resumed.Start(ctx))
	if resumed.Ready("sample") == nil {
		t.Fatal("enabled module did not recover")
	}
	check(t, resumed.Uninstall(ctx, "sample", false))
	if got, err := os.ReadFile(state); err != nil || string(got) != "keep" {
		t.Fatal("lost retained data", string(got), err)
	}
}

func TestCleanupRetryRetiresApproval(t *testing.T) {
	h := newHost(t)
	ctx := t.Context()
	staged := filepath.Join(h.root, ".removing-sample")
	check(t, os.Mkdir(staged, 0700))
	retry, err := h.PrepareUninstall(ctx, "sample", true)
	check(t, err)
	check(t, retry(ctx))
	check(t, os.Mkdir(staged, 0700))
	if err := retry(ctx); err == nil {
		t.Fatal("old approval removed unrelated staging")
	}
	check(t, checkDir(staged))
}

func TestBackgroundCallWaitsForPublication(t *testing.T) {
	h := newHost(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	h.hooks.Registry = func(*Session) *rpckit.Registry {
		var reg rpckit.Registry
		check(t, rpckit.Register(&reg, "core.agent.list", func(context.Context, struct{}) (bool, error) { return true, nil }))
		return &reg
	}
	s := &Session{Context: ctx, Manifest: moduleproto.Manifest{Name: "sample", Version: "1", Protocol: 1}}
	peers := make(chan connection)
	published := make(chan struct{})
	srv := httptest.NewServer(h.server(s, "fresh", peers, published).Handler)
	defer srv.Close()
	headers := http.Header{}
	headers.Set("X-Module-Name", "sample")
	headers.Set("X-Module-Version", "1")
	headers.Set("X-Module-Protocol", "1")
	headers.Set("Authorization", "Bearer fresh")
	client, err := rpckit.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil, headers, nil)
	check(t, err)
	defer client.Close()
	s.Peer = (<-peers).peer
	defer s.Peer.Close()
	done := make(chan error, 1)
	go func() { done <- client.Call(ctx, "core.agent.list", nil, nil) }()
	select {
	case err := <-done:
		t.Fatal("invoked provider before session publication", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(published)
	check(t, <-done)
}

func TestModuleContracts(t *testing.T) {
	h := newHost(t)
	ctx := t.Context()
	dir := fixture(t, "sample")
	_, err := h.Install(ctx, dir, h.hooks.Catalog())
	check(t, err)
	check(t, h.Enable(ctx, "sample"))
	if h.Ready("sample").Contract.Version != "" {
		t.Fatal("legacy module has a version")
	}
	version := filepath.Join(h.root, "sample", "data", "version")
	check(t, os.WriteFile(version, []byte("1.0.0"), 0600))
	check(t, h.Restart(ctx, "sample"))
	if h.Ready("sample").Contract.Version != "1.0.0" {
		t.Fatal("missing contract")
	}
	check(t, os.WriteFile(version, []byte("bad"), 0600))
	if err := h.Restart(ctx, "sample"); err == nil || !strings.Contains(err.Error(), "contract") || h.Ready("sample") != nil {
		t.Fatal("invalid contract was published", err)
	}
}

func TestAPIDependencies(t *testing.T) {
	h := newHost(t)
	ctx := t.Context()
	add := func(name, apis string) {
		dir := fixture(t, name)
		check(t, os.WriteFile(filepath.Join(dir, "module.json"), fmt.Appendf(nil, `{"name":%q,"version":"1","protocol":1,"binary":"program","apis":%s}`, name, apis), 0600))
		_, err := h.Install(ctx, dir, moduleproto.Permissions{})
		check(t, err)
	}
	wait := func(name string, active bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if (h.Ready(name) != nil) == active {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("%s active != %t", name, active)
	}
	add("consumer", `{"required":{"sample":"2.2.9"}}`)
	add("optional", `{"optional":{"sample":"2.2.9"}}`)
	add("sample", `{}`)
	check(t, os.MkdirAll(filepath.Join(h.root, "sample", "data"), 0700))
	check(t, h.Enable(ctx, "optional"))
	first := h.Ready("optional")
	if err := h.Enable(ctx, "consumer"); err == nil || !strings.Contains(err.Error(), "sample") {
		t.Fatal(err)
	}
	for _, version := range []string{"1.9.0", "2.1.0", "2.2.0"} {
		check(t, os.WriteFile(filepath.Join(h.root, "sample", "data", "version"), []byte(version), 0600))
		check(t, h.Enable(ctx, "sample"))
		wait("consumer", version == "2.2.0")
		check(t, h.Disable(ctx, "sample"))
		wait("consumer", false)
	}
	check(t, h.Enable(ctx, "sample"))
	wait("consumer", true)
	if first == nil || first != h.Ready("optional") {
		t.Fatal("optional dependency restarted consumer")
	}
	add("a", `{"required":{"b":"1.0.0"}}`)
	add("b", `{"required":{"a":"1.0.0"}}`)
	if err := h.Enable(ctx, "a"); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatal(err)
	}
}
