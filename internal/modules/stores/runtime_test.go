package stores_test

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/gateway"
	"github.com/alekzonder/tariboy/internal/core/plugins"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/stores"
	"github.com/alekzonder/tariboy/internal/modules/stores/catalogdb"
	"github.com/alekzonder/tariboy/internal/storeproto"
	"github.com/alekzonder/tariboy/internal/testutil"
)

func storesConfig(t *testing.T, base, runtime string) (string, modkit.ServeConfig) {
	t.Helper()
	t.Setenv("TARIBOY_BASE_DIR", base)
	t.Setenv("TARIBOY_RUNTIME_DIR", runtime)
	pluginsDir := filepath.Join(base, "plugins")
	return pluginsDir, modkit.ServeConfig{
		Socket:       filepath.Join(runtime, "stores.sock"),
		Workdir:      filepath.Join(pluginsDir, "stores", "workdir"),
		DaemonSocket: callbackSocket(t, runtime),
		Token:        "test",
	}
}

// Sequential because the module and Git read the process environment.
func TestStoresPrivateSocketRestart(t *testing.T) {
	base, runtime := t.TempDir(), testutil.ShortDir(t)
	pluginsDir, cfg := storesConfig(t, base, runtime)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	root, remote := localRepository(t, false)
	first := serveStores(t, ctx, pluginsDir, cfg)
	first.read(t, true)
	add := storeproto.CatalogAddRequest{Name: "team", Source: remote, Ref: "main"}
	for name, input := range map[string]any{
		storeproto.CatalogReadService: storeproto.CatalogReadRequest{},
		storeproto.CatalogAddService:  add,
	} {
		if err := first.gateway.CallModuleService(ctx, "tasks", stores.Name, name, input, nil); !modproto.IsModuleUnavailable(err) {
			t.Fatalf("module called %s: %v", name, err)
		}
	}
	team := first.add(t, add)
	if team.Path != filepath.Join(cfg.Workdir, "stores", team.Name) || team.Commit == "" {
		t.Fatalf("managed clone: %+v", team)
	}
	snapshot := t.TempDir()
	if err := plugins.NewClient(cfg.Socket).Hook(ctx, modproto.HookDataSnapshot, map[string]string{"dir": snapshot}, nil); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(snapshot); err != nil || len(entries) != 1 || entries[0].Name() != catalogdb.DatabaseName {
		t.Fatalf("snapshot contents %v, %v", entries, err)
	}
	local := first.add(t, storeproto.CatalogAddRequest{Name: "local", Source: root})
	if local.Path != root || local.Commit != team.Commit {
		t.Fatalf("external tree: %+v", local)
	}
	first.read(t, true, local, team)
	old, stream := first.open(t, team)
	if !strings.HasPrefix(old.Path, filepath.Join(cfg.Workdir, "image-build")+string(os.PathSeparator)) {
		t.Fatalf("export outside the private workdir: %s", old.Path)
	}
	first.read(t, false, local, team)
	first.cancelAdd(t, root)
	second := stores.New("1.2.3", pluginsDir)
	duplicate := cfg
	duplicate.Socket = filepath.Join(runtime, "duplicate.sock")
	if err := modkit.Serve(ctx, second.Module, second.Start, duplicate); !errors.Is(err, modkit.ErrLocked) {
		t.Fatalf("second instance: %v", err)
	}
	first.stop()
	if _, err := stream.ReadByte(); err != io.EOF {
		t.Fatalf("source stream after shutdown: %v", err)
	}
	if _, err := os.Stat(old.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary export survives shutdown: %v", err)
	}
	checkDatabase(t, snapshot, 1, team)
	checkDatabase(t, cfg.Workdir, 2, team)

	other := cfg
	other.Workdir = t.TempDir()
	empty := serveStores(t, ctx, pluginsDir, other)
	empty.read(t, true)
	empty.stop()

	replacement := serveStores(t, ctx, pluginsDir, cfg)
	replacement.read(t, true, local, team)
	current, _ := replacement.open(t, team)
	replacement.control(t, storeproto.CheckPath, old.ID, http.StatusNotFound)
	replacement.control(t, storeproto.CheckPath, current.ID, http.StatusOK)
	replacement.stop()
	if data, err := os.ReadFile(filepath.Join(root, "images/demo/Tariboyfile.yaml")); err != nil || string(data) != manifest {
		t.Fatalf("external tree changed: %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(base, "tariboyd.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected core database: %v", err)
	}
}

// Sequential because the module, Git and the local installer use the environment.
func TestStoresStopDuringInstall(t *testing.T) {
	base := t.TempDir()
	pluginsDir, cfg := storesConfig(t, base, testutil.ShortDir(t))
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	root, _ := localRepository(t, true)
	gate := filepath.Join(base, "gate")
	if err := syscall.Mkfifo(gate, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GATE", gate)
	t.Setenv("PATH", base+string(os.PathListSeparator)+os.Getenv("PATH"))
	const installer = "#!/bin/sh\nread -r line < \"$GATE\" &\nwait\n"
	if err := testutil.WriteExecutable(filepath.Join(base, "npx"), []byte(installer), 0700); err != nil {
		t.Fatal(err)
	}
	first := serveStores(t, ctx, pluginsDir, cfg)
	reg := first.add(t, storeproto.CatalogAddRequest{Name: "team", Source: root})
	resp := first.post(t, storeproto.OpenPath, storeproto.OpenRequest{Kind: storeproto.KindAuto, Selector: "team/demo"})
	var pre storeproto.SourceEvent
	if err := json.NewDecoder(resp.Body).Decode(&pre); err != nil || pre.Event != storeproto.EventPreflight || pre.Path == "" {
		t.Fatalf("preflight: %+v, %v", pre, err)
	}
	first.control(t, storeproto.ConfirmPath, pre.ID, 200)

	// Only the installer child opens the FIFO. Once connected it holds both
	// output pipes open until it is killed or the test closes the writer.
	var writer *os.File
	if !testutil.WaitFor(5*time.Second, func() bool {
		var err error
		writer, err = os.OpenFile(gate, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		return err == nil
	}) {
		t.Fatal("installer child did not start")
	}
	defer writer.Close()
	first.stop()
	if _, err := writer.WriteString("release\n"); !errors.Is(err, syscall.EPIPE) {
		t.Fatalf("installer child survived shutdown: %v", err)
	}
	if _, err := os.Stat(pre.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary export survives shutdown: %v", err)
	}
	replacement := serveStores(t, ctx, pluginsDir, cfg)
	replacement.read(t, true, reg)
	replacement.stop()
}

type runningStores struct {
	ctx     context.Context
	gateway *gateway.Gateway
	socket  gateway.Backend
	stop    func()
}

func serveStores(t *testing.T, ctx context.Context, pluginsDir string, cfg modkit.ServeConfig) runningStores {
	t.Helper()
	m := stores.New("1.2.3", pluginsDir)
	mf, err := plugins.ManifestOf(m.FullManifest())
	if err != nil {
		t.Fatal(err)
	}
	socket := gateway.NewSocketBackend(func(name string) (string, bool) { return cfg.Socket, name == stores.Name })
	g := gateway.New(registry.New(), socket, nil, nil, nil)
	if err := g.Activate(mf); err != nil {
		t.Fatal(err)
	}
	cfg.OnListening = func() {
		if err := plugins.NewClient(cfg.Socket).Health(ctx); err != nil {
			t.Errorf("health before start: %v", err)
		}
		var out storeproto.CatalogReadResult
		if err := g.CallService(ctx, stores.Name, storeproto.CatalogReadService, storeproto.CatalogReadRequest{}, &out); !modproto.IsModuleUnavailable(err) {
			t.Errorf("catalog before start: %+v, %v", out, err)
		}
	}
	life, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := modkit.Serve(life, m.Module, m.Start, cfg); err != nil {
			t.Errorf("serve Stores: %v", err)
		}
	}()
	stop := func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("Stores did not stop")
		}
	}
	t.Cleanup(stop)
	select {
	case <-m.Ready():
	case <-done:
		t.Fatal("Stores exited before ready")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	return runningStores{ctx, g, socket, stop}
}

func (s runningStores) add(t *testing.T, req storeproto.CatalogAddRequest) storeproto.Registration {
	t.Helper()
	var got storeproto.Registration
	err := s.gateway.CallService(s.ctx, stores.Name, storeproto.CatalogAddService, req, &got)
	if err != nil || got.Name != req.Name || got.Source != req.Source || got.Ref != req.Ref {
		t.Fatalf("add %+v: %+v, %v", req, got, err)
	}
	return got
}

func (s runningStores) read(t *testing.T, setup bool, want ...storeproto.Registration) {
	t.Helper()
	var got storeproto.CatalogReadResult
	err := s.gateway.CallService(s.ctx, stores.Name, storeproto.CatalogReadService, storeproto.CatalogReadRequest{Setup: setup}, &got)
	if !setup {
		// Only setup guarantees name order.
		slices.SortFunc(got.Registrations, func(a, b storeproto.RegistrationSource) int { return strings.Compare(a.Name, b.Name) })
	}
	if err != nil || got.Registrations == nil || !slices.EqualFunc(got.Registrations, want, func(a storeproto.RegistrationSource, b storeproto.Registration) bool {
		return a.Name == b.Name && a.Source == b.Source
	}) {
		t.Fatalf("catalog (setup=%t): %+v, %v, want %+v", setup, got, err, want)
	}
}

func (s runningStores) cancelAdd(t *testing.T, root string) {
	t.Helper()
	// Cancel after dispatch, with the catalog still locked by the open source.
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err == nil {
				cancel()
			}
		},
	})
	req := storeproto.CatalogAddRequest{Name: "cancelled", Source: root}
	var reg storeproto.Registration
	if err := s.gateway.CallService(ctx, stores.Name, storeproto.CatalogAddService, req, &reg); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled registration: %+v, %v", reg, err)
	}
}

func (s runningStores) post(t *testing.T, path string, body any) *http.Response {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	r, err := http.NewRequestWithContext(s.ctx, http.MethodPost, "http://module"+path, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	r.Close = true
	r.Header.Set(modproto.HeaderCaller, "core")
	r.Header.Set("Content-Type", "application/json")
	resp, err := s.socket.Do(stores.Name, r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func (s runningStores) open(t *testing.T, reg storeproto.Registration) (storeproto.SourceEvent, *bufio.Reader) {
	t.Helper()
	resp := s.post(t, storeproto.OpenPath, storeproto.OpenRequest{Kind: storeproto.KindAuto, Selector: reg.Name + "/demo"})
	if resp.StatusCode != 200 {
		t.Fatalf("open: %s", resp.Status)
	}
	stream := bufio.NewReader(resp.Body)
	next := func() storeproto.SourceEvent {
		t.Helper()
		line, err := stream.ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		event, err := storeproto.DecodeEvent(storeproto.KindAuto, line)
		if err != nil {
			t.Fatalf("invalid event %s (%v)", line, err)
		}
		return event
	}
	pre := next()
	if pre.Event != storeproto.EventPreflight || pre.Commit != reg.Commit || pre.SourcePath != filepath.Join(reg.Path, "images/demo") {
		t.Fatalf("preflight: %+v", pre)
	}
	s.control(t, storeproto.ConfirmPath, pre.ID, 200)
	ready := next()
	for ready.Event == storeproto.EventLog && ready.ID == pre.ID {
		ready = next()
	}
	if ready.Event != storeproto.EventReady || ready.ID != pre.ID {
		t.Fatalf("expected ready for %s, got %+v", pre.ID, ready)
	}
	data, err := os.ReadFile(filepath.Join(ready.Path, "Tariboyfile.yaml"))
	if err != nil || string(data) != manifest {
		t.Fatalf("prepared source: %+v, %q, %v", ready, data, err)
	}
	s.control(t, storeproto.CheckPath, ready.ID, 200)
	return ready, stream
}

func (s runningStores) control(t *testing.T, path, id string, status int) {
	t.Helper()
	resp := s.post(t, path, storeproto.SourceID{ID: id})
	raw, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != status {
		t.Fatalf("control %s: %s %s, %v", path, resp.Status, raw, err)
	}
	var out storeproto.SourceID
	if status == 200 && (modproto.DecodeServiceResult(raw, &out) != nil || out.ID != id) {
		t.Fatalf("control %s returned %s", path, raw)
	}
}

func checkDatabase(t *testing.T, dir string, count int, team storeproto.Registration) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+url.PathEscape(filepath.Join(dir, catalogdb.DatabaseName))+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	var ref, source string
	err = db.QueryRow("SELECT (SELECT count(*) FROM image_stores), ref, source FROM image_stores WHERE name = ?", team.Name).Scan(&n, &ref, &source)
	if err != nil || n != count || ref != team.Ref || source != team.Source {
		t.Fatalf("catalog in %s: %d rows, ref=%q source=%q, %v", dir, n, ref, source, err)
	}
}

func callbackSocket(t *testing.T, runtime string) string {
	t.Helper()
	path := filepath.Join(runtime, "core.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected core call during registration or source preparation: %s", r.URL.Path)
		http.NotFound(w, r)
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return path
}

const manifest = "schema_version: 2\nplugins: []\nprompts: []\n"

func localRepository(t *testing.T, withSkills bool) (string, string) {
	t.Helper()
	root := t.TempDir()
	const remote = "https://store.example/team.git"
	config := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(config, []byte("[url \"file://"+root+"\"]\n\tinsteadOf = "+remote+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", config)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	dir := filepath.Join(root, "images/demo")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Tariboyfile.yaml"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	if withSkills {
		if err := os.WriteFile(filepath.Join(root, "skills-lock.json"), []byte(`{"skills":{}}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"add", "."},
		{"-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-qm", "test"},
	} {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = root
		if data, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s, %v", args, data, err)
		}
	}
	return root, remote
}
