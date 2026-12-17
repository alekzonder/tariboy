package modulehost

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// embeddedManifest is the manifest of the embedded module demo: a core
// module with a permission, a capability, a hook and an agent program.
func embeddedManifest() Manifest {
	return Manifest{
		Name: "demo", Version: "1.0.0", ProtocolVersion: modproto.ProtocolV2,
		Permissions:  []string{modproto.PermMailSend},
		Capabilities: []string{"demo"},
		Hooks:        []string{modproto.HookAgentExport},
		AgentBins:    []modproto.AgentBin{{Name: "tdemo", Exec: "bin/tdemo"}},
	}
}

// serveHooks serves a hook endpoint on sock until the test ends: it answers
// every hook with its name.
func serveHooks(t *testing.T, sock string) {
	t.Helper()
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/hooks/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"hook": strings.TrimPrefix(r.URL.Path, "/hooks/")}})
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
}

// addEmbedded registers the demo module and fails the test on an error.
func addEmbedded(t *testing.T, h *Host) EmbeddedEnv {
	t.Helper()
	env, err := h.AddEmbedded(embeddedManifest())
	if err != nil {
		t.Fatal(err)
	}
	return env
}

func TestEmbeddedModuleServesThroughTheHost(t *testing.T) {
	t.Parallel()
	calls := &stateCalls{}
	h := moduleHost(t, calls.wire)
	env := addEmbedded(t, h)
	// The socket lives in the host's embedded socket directory, never under
	// <modules>/<name>/: a long base directory cannot make it unbindable.
	if env.Name != "demo" || env.Socket != filepath.Join(h.cfg.EmbeddedSocketDir, "demo.sock") || env.DaemonSocket != "/tmp/d.sock" {
		t.Fatalf("env = %+v", env)
	}
	if fi, err := os.Stat(h.cfg.EmbeddedSocketDir); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Fatalf("socket directory %s: %v %v, want mode 0700", h.cfg.EmbeddedSocketDir, fi, err)
	}
	if env.Workdir != filepath.Join(h.dir("demo"), "embedded") {
		t.Fatalf("workdir = %s, want the embedded directory", env.Workdir)
	}
	if fi, err := os.Stat(env.Workdir); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Fatalf("workdir %s: %v %v", env.Workdir, fi, err)
	}
	m := embeddedManifest()
	want := Identity{Name: "demo", Protocol: modproto.ProtocolV2, Send: true, Permissions: m.Permissions, Bundled: true, trusted: true}
	got := resolveLiveToken(t, h.cfg.Tokens, env.Token)
	got.lifetime = nil
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("token identity = %+v, want %+v", got, want)
	}
	if _, ok := h.RunningSocket("demo"); ok {
		t.Fatal("running before ServeEmbedded")
	}
	if err := h.Hook("demo", modproto.HookAgentExport, nil, nil, 0); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("Hook before serve = %v, want ErrNotRunning", err)
	}

	serveHooks(t, env.Socket)
	if err := h.ServeEmbedded("demo"); err != nil {
		t.Fatal(err)
	}
	if got := calls.get(); !slices.Equal(got, []string{"state demo true"}) {
		t.Fatalf("calls = %v", got)
	}
	if sock, ok := h.RunningSocket("demo"); !ok || sock != env.Socket {
		t.Fatalf("RunningSocket = %q %v", sock, ok)
	}
	var out struct {
		Hook string `json:"hook"`
	}
	if err := h.Hook("demo", modproto.HookAgentExport, modproto.ExportRequest{Agent: "bob"}, &out, 0); err != nil || out.Hook != modproto.HookAgentExport {
		t.Fatalf("Hook = %+v %v", out, err)
	}

	h.StopEmbedded("demo")
	h.StopEmbedded("demo")    // a second stop changes nothing
	h.StopEmbedded("unknown") // an unknown name is a no-op
	if got := calls.get(); !slices.Equal(got, []string{"state demo true", "state demo false"}) {
		t.Fatalf("calls = %v", got)
	}
	if _, ok := h.cfg.Tokens.Resolve(env.Token); ok {
		t.Fatal("token still resolves after StopEmbedded")
	}
	if _, ok := h.RunningSocket("demo"); ok {
		t.Fatal("running after StopEmbedded")
	}
	if err := h.ServeEmbedded("demo"); err == nil {
		t.Fatal("ServeEmbedded after StopEmbedded succeeded")
	}
	if err := h.ServeEmbedded("ghost"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ServeEmbedded of an unknown name = %v, want ErrNotFound", err)
	}
}

// MarkEmbeddedDown, for a module whose server ended on its own, marks it not
// running and revokes its token but keeps its manifest active: the gateway
// answers its routes 503 module_unavailable. A later StopEmbedded still
// withdraws the manifest.
func TestMarkEmbeddedDownKeepsTheManifestActive(t *testing.T) {
	t.Parallel()
	calls := &stateCalls{}
	h := moduleHost(t, calls.wire)
	env := addEmbedded(t, h)
	serveHooks(t, env.Socket)
	if err := h.ServeEmbedded("demo"); err != nil {
		t.Fatal(err)
	}
	h.MarkEmbeddedDown("demo")
	h.MarkEmbeddedDown("demo")  // a second mark changes nothing
	h.MarkEmbeddedDown("ghost") // an unknown name is a no-op
	if got := calls.get(); !slices.Equal(got, []string{"state demo true"}) {
		t.Fatalf("calls = %v, want the manifest left active", got)
	}
	if _, ok := h.cfg.Tokens.Resolve(env.Token); ok {
		t.Fatal("token still resolves after MarkEmbeddedDown")
	}
	if _, ok := h.RunningSocket("demo"); ok {
		t.Fatal("running after MarkEmbeddedDown")
	}
	if err := h.Hook("demo", modproto.HookAgentExport, nil, nil, 0); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("Hook after MarkEmbeddedDown = %v, want ErrNotRunning", err)
	}
	list, err := h.List()
	if err != nil || len(list) != 1 || list[0]["state"] != "stopped" {
		t.Fatalf("List = %v %v, want demo stopped", list, err)
	}
	if err := h.ServeEmbedded("demo"); err == nil {
		t.Fatal("ServeEmbedded after MarkEmbeddedDown succeeded")
	}
	if err := h.RefuseEmbedded("demo"); err == nil {
		t.Fatal("the down module's name is no longer embedded")
	}
	h.StopEmbedded("demo")
	if got := calls.get(); !slices.Equal(got, []string{"state demo true", "state demo false"}) {
		t.Fatalf("calls after StopEmbedded = %v, want the manifest withdrawn", got)
	}
}

func TestEmbeddedModuleActivationErrorIsReturned(t *testing.T) {
	t.Parallel()
	refused := errors.New("route conflict")
	calls := &stateCalls{refuse: refused}
	h := moduleHost(t, calls.wire)
	addEmbedded(t, h)
	if err := h.ServeEmbedded("demo"); !errors.Is(err, refused) {
		t.Fatalf("ServeEmbedded = %v, want %v", err, refused)
	}
	if _, ok := h.RunningSocket("demo"); ok {
		t.Fatal("refused module is running")
	}
	list, err := h.List()
	if err != nil || len(list) != 1 || list[0]["state"] != "stopped" {
		t.Fatalf("List = %v %v", list, err)
	}
}

func TestEmbeddedModuleIsListedAndInspected(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	env := addEmbedded(t, h)
	if err := h.ServeEmbedded("demo"); err != nil {
		t.Fatal(err)
	}
	list, err := h.List()
	if err != nil {
		t.Fatal(err)
	}
	wantList := []map[string]any{{
		"name": "demo", "version": "1.0.0", "types": []string{}, "enabled": true,
		"state": "running", "health": json.RawMessage("{}"),
	}}
	if !reflect.DeepEqual(list, wantList) {
		t.Fatalf("List = %#v, want %#v", list, wantList)
	}
	view, err := h.Inspect("demo")
	if err != nil {
		t.Fatal(err)
	}
	m := embeddedManifest()
	for key, want := range map[string]any{
		"name": "demo", "version": "1.0.0", "protocol_version": modproto.ProtocolV2, "exec": "",
		"source_path": "", "installed_at": "", "socket": env.Socket, "bundled": true, "enabled": true,
		"state": "running", "permissions": m.Permissions, "capabilities": m.Capabilities,
	} {
		if !reflect.DeepEqual(view[key], want) {
			t.Fatalf("Inspect[%s] = %#v, want %#v", key, view[key], want)
		}
	}
	mods := h.Modules()
	if len(mods) != 1 || mods[0].Name != "demo" || !mods[0].Enabled || !mods[0].Bundled || !mods[0].Running ||
		!mods[0].Manifest.HasHook(modproto.HookAgentExport) {
		t.Fatalf("Modules = %+v", mods)
	}
	if progs := h.AgentPrograms(); len(progs) != 0 {
		t.Fatalf("AgentPrograms = %v, want none", progs)
	}
	h.StopEmbedded("demo")
	if mods := h.Modules(); len(mods) != 1 || mods[0].Running {
		t.Fatalf("Modules after stop = %+v", mods)
	}
}

func TestEmbeddedModuleRefusesLifecycleCommands(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	env := addEmbedded(t, h)
	if err := h.ServeEmbedded("demo"); err != nil {
		t.Fatal(err)
	}
	src := writeModuleSource(t, `{"name":"demo","version":"2.0.0","protocol_version":2,"exec":"run.sh"}`)
	for name, call := range map[string]func() error{
		"disable": func() error { _, err := h.Disable("demo"); return err },
		"enable":  func() error { _, err := h.Enable("demo"); return err },
		"remove":  func() error { return h.Remove("demo") },
		"restart": func() error { return h.Restart("demo") },
		"stop":    func() error { return h.Stop("demo") },
		"logs":    func() error { _, err := h.Logs("demo", 10); return err },
		"install": func() error { _, err := h.Install(src); return err },
	} {
		ue := wantUserError(t, call(), "module_embedded", http.StatusConflict)
		if ue.Msg != "module demo is part of the daemon in this version" {
			t.Fatalf("%s: message %q", name, ue.Msg)
		}
	}
	if _, ok := h.RunningSocket("demo"); !ok {
		t.Fatal("a refused command stopped the module")
	}
	if _, err := os.Stat(env.Workdir); err != nil {
		t.Fatalf("a refused command removed the files: %v", err)
	}
	if _, ok, _ := h.cfg.Store.Get("demo"); ok {
		t.Fatal("a refused install recorded the module")
	}
	if _, ok := h.cfg.Tokens.Resolve(env.Token); !ok {
		t.Fatal("a refused command revoked the token")
	}
}

func TestEmbeddedModuleShadowsARecordOfTheSameName(t *testing.T) {
	t.Parallel()
	logs := &syncBuffer{}
	h := moduleHost(t, func(c *HostConfig) {
		c.Runner = nameRunner{}
		c.Log = slog.New(slog.NewTextHandler(logs, nil))
	})
	// An operator module of the same name, installed and running before the
	// embedded module is added.
	if _, err := h.Install(writeInstallSource(t, "demo", "0.1.0")); err != nil {
		t.Fatal(err)
	}
	if !isRunning(h, "demo") {
		t.Fatal("operator module did not start")
	}
	addEmbedded(t, h)
	if isRunning(h, "demo") {
		t.Fatal("AddEmbedded left the operator module of the same name running")
	}
	if err := h.ServeEmbedded("demo"); err != nil {
		t.Fatal(err)
	}
	if err := h.StartAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	if isRunning(h, "demo") {
		t.Fatal("StartAll started the record of the embedded module")
	}
	warning := `level=WARN msg="module not started: its name belongs to a module of the daemon in this version; reinstall the module under another name" module=demo`
	if n := strings.Count(logs.String(), warning); n != 1 {
		t.Fatalf("StartAll logged the shadow warning %d times, want 1:\n%s", n, logs.String())
	}
	if err := h.Start(Record{Name: "demo", Version: "0.1.0", ProtocolVersion: 1, Exec: "run.sh", Enabled: true}); err == nil {
		t.Fatal("Start of the record succeeded")
	}
	list, err := h.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0]["name"] != "demo" || list[0]["version"] != "1.0.0" || list[0]["state"] != "running" {
		t.Fatalf("List = %v, want only the embedded demo", list)
	}
}

func TestEmbeddedModuleReservesItsNameAndCapabilities(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, func(c *HostConfig) { c.Runner = nameRunner{} })
	addEmbedded(t, h)
	wantUserError(t, h.checkNameFree("demo"), "name_reserved", http.StatusConflict)
	op := Manifest{Name: "demo", Version: "2.0.0", ProtocolVersion: modproto.ProtocolV2, Exec: "run.sh"}
	wantUserError(t, h.checkInstall(op, installOptions{}), "name_reserved", http.StatusConflict)

	_, err := h.Install(writeModuleSource(t, `{"name":"other","version":"1.0.0","protocol_version":2,"exec":"run.sh","capabilities":["demo"]}`))
	ue := wantUserError(t, err, "capability_conflict", http.StatusConflict)
	if !strings.Contains(ue.Msg, "module demo already provides") {
		t.Fatalf("message %q does not name the embedded module", ue.Msg)
	}
	// A module that requires the embedded module finds it installed.
	if _, err := h.Install(writeModuleSource(t, `{"name":"needs","version":"1.0.0","protocol_version":2,"exec":"run.sh","requires":{"modules":{"demo":""}}}`)); err != nil {
		t.Fatalf("requires.modules of the embedded module: %v", err)
	}
}

func TestEmbeddedModuleRunsWithModulesOff(t *testing.T) {
	t.Parallel()
	calls := &stateCalls{}
	h := moduleHost(t, func(c *HostConfig) {
		c.ModulesOff = true
		calls.wire(c)
	})
	env := addEmbedded(t, h)
	if err := h.ServeEmbedded("demo"); err != nil {
		t.Fatal(err)
	}
	if sock, ok := h.RunningSocket("demo"); !ok || sock != env.Socket {
		t.Fatalf("RunningSocket = %q %v", sock, ok)
	}
	if mods := h.Modules(); len(mods) != 1 || !mods[0].Running {
		t.Fatalf("Modules = %+v", mods)
	}
	if got := calls.get(); !slices.Equal(got, []string{"state demo true"}) {
		t.Fatalf("calls = %v", got)
	}
}

func TestAddEmbeddedRejectsAnInvalidManifest(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	v1 := Manifest{Name: "old", Version: "1.0.0", ProtocolVersion: ProtocolVersion, Types: []string{"tool"}}
	bad := embeddedManifest()
	bad.Name = "../demo"
	unknown := embeddedManifest()
	unknown.Name = "unknown"
	unknown.Permissions = []string{"root"}
	coreSender := embeddedManifest()
	coreSender.Name = "sender"
	coreSender.Mail.Senders = []string{"system:schedule"}
	for name, m := range map[string]Manifest{"protocol 1": v1, "bad name": bad, "unknown permission": unknown, "core sender": coreSender} {
		if _, err := h.AddEmbedded(m); err == nil {
			t.Fatalf("%s: AddEmbedded accepted %+v", name, m)
		}
	}
	env := addEmbedded(t, h)
	if _, err := h.AddEmbedded(embeddedManifest()); err == nil {
		t.Fatal("second AddEmbedded of demo succeeded")
	}
	if _, ok := h.cfg.Tokens.Resolve(env.Token); !ok {
		t.Fatal("a refused second AddEmbedded revoked the first token")
	}
}

// AddEmbedded leaves a stale socket file a crashed daemon left at the
// embedded socket path to modkit.Serve, which removes it once it holds the
// module lock and serves over it. A socket file of an operator module of
// the same name is left as it is.
func TestAddEmbeddedOverLeftoverFiles(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	if err := os.MkdirAll(h.cfg.EmbeddedSocketDir, 0o700); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(h.cfg.EmbeddedSocketDir, "demo.sock")
	if err := os.WriteFile(stale, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(h.dir("demo"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.SocketPath("demo"), []byte("operator"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := addEmbedded(t, h)
	if env.Socket != stale {
		t.Fatalf("socket = %s, want %s", env.Socket, stale)
	}
	if _, err := os.Stat(env.Socket); err != nil {
		t.Fatalf("AddEmbedded removed the socket file before the module lock is held: %v", err)
	}
	if got, err := os.ReadFile(h.SocketPath("demo")); err != nil || string(got) != "operator" {
		t.Fatalf("the operator module's socket = %q %v, want it unchanged", got, err)
	}
	defer serveModkit(t, env)()
	if fi, err := os.Stat(env.Socket); err != nil || fi.Mode()&os.ModeSocket == 0 {
		t.Fatalf("socket %v %v, want modkit.Serve to listen over the stale file", fi, err)
	}
	if err := h.ServeEmbedded("demo"); err != nil {
		t.Fatal(err)
	}
}

// AddEmbedded does not unlink a socket another daemon still serves at the
// embedded socket path (one that drains while a second daemon starts): only
// modkit.Serve removes the file, after it took the module lock the first
// daemon holds.
func TestAddEmbeddedLeavesALiveSocketAlone(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	if err := os.MkdirAll(h.cfg.EmbeddedSocketDir, 0o700); err != nil {
		t.Fatal(err)
	}
	live := filepath.Join(h.cfg.EmbeddedSocketDir, "demo.sock")
	serveHooks(t, live)
	env := addEmbedded(t, h)
	if env.Socket != live {
		t.Fatalf("socket = %s, want %s", env.Socket, live)
	}
	conn, err := net.Dial("unix", live)
	if err != nil {
		t.Fatalf("the live socket stopped answering after AddEmbedded: %v", err)
	}
	conn.Close()
}

// AddEmbedded without an embedded socket directory refuses: there is no
// second layout.
func TestAddEmbeddedNeedsASocketDirectory(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, func(c *HostConfig) { c.EmbeddedSocketDir = "" })
	if _, err := h.AddEmbedded(embeddedManifest()); err == nil || !strings.Contains(err.Error(), "socket directory") {
		t.Fatalf("AddEmbedded = %v, want an error about the socket directory", err)
	}
	if h.isEmbedded("demo") {
		t.Fatal("a refused AddEmbedded left the name embedded")
	}
}

// A socket path over the OS limit is refused with the actionable error of
// paths.BindableSocketPath instead of an opaque bind error later.
func TestAddEmbeddedRefusesAnUnbindableSocketPath(t *testing.T) {
	t.Parallel()
	long := filepath.Join(testutil.ShortDir(t), strings.Repeat("m", paths.MaxSockPath))
	h := moduleHost(t, func(c *HostConfig) { c.EmbeddedSocketDir = long })
	_, err := h.AddEmbedded(embeddedManifest())
	if err == nil || !strings.Contains(err.Error(), "over the OS limit") {
		t.Fatalf("AddEmbedded = %v, want the socket path limit error", err)
	}
	if h.isEmbedded("demo") {
		t.Fatal("a refused AddEmbedded left the name embedded")
	}
}

// The socket directory is the daemon's own: one wider than 0700 is
// tightened, so modkit.Serve's private directory check holds.
func TestAddEmbeddedTightensTheSocketDirectory(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	if err := os.MkdirAll(h.cfg.EmbeddedSocketDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(h.cfg.EmbeddedSocketDir, 0o755); err != nil {
		t.Fatal(err)
	}
	env := addEmbedded(t, h)
	if fi, err := os.Stat(h.cfg.EmbeddedSocketDir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("socket directory %v %v, want mode 0700", fi, err)
	}
	serveModkit(t, env)()
}

// StopAll stops the operator modules and leaves an embedded module to its own
// stop: the daemon stops it after the agents' tools sockets close, so an
// agent's task call is served until then. StopEmbedded then withdraws it and
// revokes its token.
func TestStopAllLeavesEmbeddedModulesToTheirOwnStop(t *testing.T) {
	t.Parallel()
	calls := &stateCalls{}
	h := moduleHost(t, calls.wire)
	env := addEmbedded(t, h)
	if err := h.ServeEmbedded("demo"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { // a reader during the stop, for the race detector
		defer wg.Done()
		for range 100 {
			h.RunningSocket("demo")
			_, _ = h.List()
		}
	}()
	h.StopAll()
	wg.Wait()
	if got := calls.get(); !slices.Equal(got, []string{"state demo true"}) {
		t.Fatalf("calls after StopAll = %v, want the embedded module still active", got)
	}
	if _, ok := h.cfg.Tokens.Resolve(env.Token); !ok {
		t.Fatal("StopAll revoked the embedded module's token")
	}
	if _, ok := h.RunningSocket("demo"); !ok {
		t.Fatal("the embedded module is not running after StopAll")
	}
	h.StopEmbedded("demo")
	if got := calls.get(); !slices.Equal(got, []string{"state demo true", "state demo false"}) {
		t.Fatalf("calls = %v", got)
	}
	if _, ok := h.cfg.Tokens.Resolve(env.Token); ok {
		t.Fatal("token resolves after StopEmbedded")
	}
	if _, err := h.AddEmbedded(Manifest{Name: "late", Version: "1.0.0", ProtocolVersion: modproto.ProtocolV2}); !errors.Is(err, ErrHostStopping) {
		t.Fatalf("AddEmbedded after StopAll = %v, want ErrHostStopping", err)
	}
}

// The embedded module leaves the record and the files of an operator module
// of the same name alone: it works in its own directory.
func TestEmbeddedModuleLeavesTheOperatorModuleAlone(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	rec := sampleRecord("demo")
	if err := h.cfg.Store.Upsert(rec); err != nil {
		t.Fatal(err)
	}
	before, _, err := h.cfg.Store.Get("demo")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(h.workdir("demo"), 0o750); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{h.dir("demo"), h.workdir("demo")} {
		if err := os.Chmod(dir, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	data := filepath.Join(h.workdir("demo"), "state.db")
	if err := os.WriteFile(data, []byte("operator data"), 0o640); err != nil {
		t.Fatal(err)
	}

	opSock := h.SocketPath("demo")
	if err := os.MkdirAll(filepath.Dir(opSock), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(opSock, []byte("operator socket"), 0o600); err != nil {
		t.Fatal(err)
	}

	env := addEmbedded(t, h)
	stopServe := serveModkit(t, env)
	if err := h.ServeEmbedded("demo"); err != nil {
		t.Fatal(err)
	}
	h.StopEmbedded("demo")
	stopServe()

	if env.Workdir != filepath.Join(h.dir("demo"), "embedded") {
		t.Fatalf("workdir = %s, want the embedded directory", env.Workdir)
	}
	if fi, err := os.Stat(env.Workdir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("embedded workdir %v %v", fi, err)
	}
	after, ok, err := h.cfg.Store.Get("demo")
	if err != nil || !ok || !reflect.DeepEqual(after, before) {
		t.Fatalf("record = %+v %v %v, want unchanged %+v", after, ok, err, before)
	}
	// The operator directories and socket retain their modes.
	for path, mode := range map[string]os.FileMode{h.dir("demo"): 0o750, h.workdir("demo"): 0o750, data: 0o640, opSock: 0o600} {
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != mode {
			t.Fatalf("%s: %v %v, want mode %v", path, fi, err, mode)
		}
	}
	if got, err := os.ReadFile(data); err != nil || string(got) != "operator data" {
		t.Fatalf("operator data = %q %v", got, err)
	}
	if got, err := os.ReadFile(opSock); err != nil || string(got) != "operator socket" {
		t.Fatalf("operator socket = %q %v, want it unchanged", got, err)
	}
	if entries, err := os.ReadDir(h.workdir("demo")); err != nil || len(entries) != 1 {
		t.Fatalf("operator workdir = %v %v, want only its file", entries, err)
	}
}

// serveModkit serves an empty module with modkit.Serve on env, as the daemon
// does, and waits until it listens. The returned function ends Serve and
// fails the test if Serve returned an error.
func serveModkit(t *testing.T, env EmbeddedEnv) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	listening := make(chan struct{})
	served := make(chan error, 1)
	m := &modkit.Module{Name: env.Name, Version: "1.0.0", Manifest: func() modproto.Manifest { return modproto.Manifest{} }}
	go func() {
		served <- modkit.Serve(ctx, m, nil, modkit.ServeConfig{Socket: env.Socket, Workdir: env.Workdir,
			DaemonSocket: env.DaemonSocket, Token: env.Token, OnListening: func() { close(listening) }})
	}()
	select {
	case <-listening:
	case err := <-served:
		cancel()
		t.Fatalf("modkit.Serve on the embedded socket: %v", err)
	}
	return func() {
		cancel()
		if err := <-served; err != nil {
			t.Fatalf("modkit.Serve: %v", err)
		}
	}
}

// An operator action of an embedded name is refused: the shadowed record's
// manifest does not describe the module that would answer it.
func TestEmbeddedModuleRefusesOperatorActions(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	addEmbedded(t, h)
	err := h.ValidateOperatorAction("demo", "status", map[string]any{})
	wantUserError(t, err, "module_embedded", http.StatusConflict)
}

// The listing shows no types for an embedded module, even when its manifest
// declares some.
func TestEmbeddedModuleListsNoTypes(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	m := embeddedManifest()
	m.Types = []string{"tool"}
	if _, err := h.AddEmbedded(m); err != nil {
		t.Fatal(err)
	}
	list, err := h.List()
	if err != nil || len(list) != 1 || !reflect.DeepEqual(list[0]["types"], []string{}) {
		t.Fatalf("List = %v %v", list, err)
	}
	view, err := h.Inspect("demo")
	if err != nil || !reflect.DeepEqual(view["types"], []string{}) {
		t.Fatalf("Inspect types = %v %v", view["types"], err)
	}
}

func TestRedeliveryAuditTokenOrigin(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	m := Manifest{Name: "tasks", Version: "1", ProtocolVersion: 2, Permissions: []string{"audit.redelivery"}}
	env, err := h.AddEmbedded(m)
	if err != nil {
		t.Fatal(err)
	}
	defer h.StopEmbedded("tasks")
	id := resolveLiveToken(t, h.cfg.Tokens, env.Token)
	if !id.CanAuditRedelivery() {
		t.Fatal("host-issued token denied")
	}
	for _, change := range []func(*Identity){
		func(id *Identity) { id.Name = "scripts" },
		func(id *Identity) { id.Bundled = false },
		func(id *Identity) { id.Protocol = 1 },
		func(id *Identity) { id.Permissions = nil },
	} {
		copyID := id
		change(&copyID)
		if copyID.CanAuditRedelivery() {
			t.Errorf("unexpected grant to %+v", copyID)
		}
	}

	// A disk launch re-reads module.json even for an installed bundled module.
	dir := t.TempDir()
	m.Exec = "bin/tasks"
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "module.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	disk, err := identityFor(Record{Name: "tasks", ProtocolVersion: 2, Bundled: true}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if !disk.Bundled || !slices.Equal(disk.Permissions, id.Permissions) || disk.CanAuditRedelivery() {
		t.Fatalf("unexpected disk-backed identity: %+v", disk)
	}
	for _, candidate := range []Identity{disk, id} {
		tok, err := h.cfg.Tokens.Mint(candidate)
		if err != nil {
			t.Fatal(err)
		}
		if resolveLiveToken(t, h.cfg.Tokens, tok).CanAuditRedelivery() {
			t.Error("ordinary mint retained embedded authority")
		}
	}
}
