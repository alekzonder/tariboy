package commands

import (
	"encoding/base64"
	"flag"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/harness"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/testutil"
)

var updateModulesGolden = flag.Bool("update-modules-golden", false, "rewrite testdata/module_responses.golden.json")

// silentModuleRunner starts a module process that never sends its handshake,
// so a started module stays in the starting state for the test's duration.
type silentModuleRunner struct{}

func (silentModuleRunner) Start(modulehost.SpawnSpec, io.Writer) (modulehost.ProcHandle, error) {
	return &silentModuleHandle{done: make(chan struct{})}, nil
}

type silentModuleHandle struct{ done chan struct{} }

func (h *silentModuleHandle) Handshake() <-chan modulehost.HandshakeResult { return nil }
func (h *silentModuleHandle) Done() <-chan struct{}                        { return h.done }
func (h *silentModuleHandle) Pid() int                                     { return 4242 }
func (h *silentModuleHandle) Stop(time.Duration) error {
	select {
	case <-h.done:
	default:
		close(h.done)
	}
	return nil
}

// modulesMiscFixture is the state the module, harness, secret, fs.list and
// files.upload responses cover. A real module host serves two stored
// capabilities: echo, enabled with channels, a provided channel, operator commands,
// settings and a log, and quiet, disabled with no types or channels and an
// empty log. widgetSrc is an installable module directory. Agent smoke holds
// one secret; agent bare holds none. fsRoot is the TARIBOY_FS_ROOT the
// caller sets, holding directories proj/sub and docs and one file.
type modulesMiscFixture struct {
	c         *dispatch.Ctx
	widgetSrc string
	fsRoot    string
}

func newModulesMiscFixture(t *testing.T) modulesMiscFixture {
	t.Helper()
	c, as, _ := ctxWithStore(t)
	c.BaseDir = testutil.ShortDir(t)
	c.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	clock := func() time.Time { return time.Date(2026, 7, 14, 10, 0, 0, 0, time.UTC) }
	ps := modulehost.NewStore(c.Store, clock)
	modulesDir := filepath.Join(c.BaseDir, "modules")
	host := modulehost.NewHost(modulehost.HostConfig{
		Store: ps, Mail: c.Mail, Tokens: modulehost.NewTokenRegistry(nil),
		ModulesDir: modulesDir, EmbeddedSocketDir: filepath.Join(c.BaseDir, "module-sockets"), DaemonSocket: filepath.Join(c.BaseDir, "d.sock"),
		Runner: silentModuleRunner{}, Clock: clock, Log: c.Log,
	})
	t.Cleanup(host.StopAll)
	c.ModuleHost = host

	echoManifest := `{"name":"echo","version":"1.0.0","protocol_version":1,"types":["mail-source","mail-sink"],"exec":"run.sh",` +
		`"description":"Echo bridge",` +
		`"operator_commands":[{"path":"status","summary":"Show status","action":"status"},` +
		`{"path":"bind","summary":"Bind a chat","action":"bind","args":[{"name":"chat","flag":"chat","type":"string","required":true,"help":"chat id"}]}],` +
		`"settings":{"title":"Echo","status":[{"name":"connected","label":"Connected"}],` +
		`"sections":[{"title":"Token","fields":[{"name":"token","label":"Token","type":"password","required":true,"help":"bot token"}],` +
		`"actions":[{"label":"Save","action":"configure","fields":["token"]}]}]},` +
		`"mail":{"send":true,"receive":true}}`
	writeModulePackage(t, filepath.Join(modulesDir, "echo", "1.0.0"), echoManifest)
	if err := ps.Upsert(modulehost.Record{
		Name: "echo", Version: "1.0.0", Types: []string{"mail-source", "mail-sink"}, ProtocolVersion: 1,
		Exec: "run.sh", SourcePath: "/src/echo", Enabled: true,
		Mail: modulehost.MailCaps{Send: true, Receive: true},
	}); err != nil {
		t.Fatal(err)
	}
	if err := ps.SetActiveVersion("echo", "1.0.0"); err != nil {
		t.Fatal(err)
	}
	writeModuleFile(t, filepath.Join(modulesDir, "echo", "logs", "module.log"), "first line\nsecond line\nthird line\n")
	if err := ps.Upsert(modulehost.Record{Name: "quiet", Version: "0.1.0", ProtocolVersion: 1, Exec: "run.sh", SourcePath: "/src/quiet"}); err != nil {
		t.Fatal(err)
	}
	writeModuleFile(t, filepath.Join(modulesDir, "quiet", "logs", "module.log"), "")

	widgetSrc := filepath.Join(t.TempDir(), "widget")
	writeModulePackage(t, widgetSrc, `{"name":"widget","version":"2.0.0","protocol_version":1,"types":["mail-sink"],"exec":"run.sh","mail":{"receive":true}}`)

	for _, name := range []string{"smoke", "bare"} {
		if err := as.Create(agent.Agent{Name: name, OnTimeout: "restart", OnError: "restart"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := as.SecretSet("smoke", "API_KEY", "s3cr3t"); err != nil {
		t.Fatal(err)
	}

	fsRoot := t.TempDir()
	for _, dir := range []string{"proj/sub", "docs"} {
		if err := os.MkdirAll(filepath.Join(fsRoot, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeModuleFile(t, filepath.Join(fsRoot, "notes.txt"), "x")
	return modulesMiscFixture{c: c, widgetSrc: widgetSrc, fsRoot: fsRoot}
}

func writeModulePackage(t *testing.T, dir, manifest string) {
	t.Helper()
	writeModuleFile(t, filepath.Join(dir, "module.json"), manifest)
	writeModuleFile(t, filepath.Join(dir, "run.sh"), "#!/bin/sh\n")
}

func writeModuleFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// uploadDir returns the random directory name the single upload created
// under baseDir/files.
func uploadDir(t *testing.T, baseDir string) string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(baseDir, "files"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("upload directories = %v, %v", entries, err)
	}
	return entries[0].Name()
}

// Catches a typed module, harness, secret, fs.list or files.upload response
// changing the JSON a client sees: the set of keys, their JSON types, and
// their values must match the recorded responses.
func TestModulesMiscResponsesMatchGolden(t *testing.T) {
	// Sequential: sets TARIBOY_FS_ROOT with t.Setenv.
	f := newModulesMiscFixture(t)
	t.Setenv("TARIBOY_FS_ROOT", f.fsRoot)
	type call struct {
		label, path string
		params      registry.Params
	}
	upload := call{"files.upload", "files.upload", registry.Params{"name": "notes.txt", "content": base64.StdEncoding.EncodeToString([]byte("hello"))}}
	calls := []call{
		{"module.ls", "module.ls", registry.Params{}},
		{"module.inspect echo", "module.inspect", registry.Params{"name": "echo"}},
		{"module.inspect quiet", "module.inspect", registry.Params{"name": "quiet"}},
		{"module.contributions", "module.contributions", registry.Params{}},
		{"module.logs echo", "module.logs", registry.Params{"name": "echo", "tail": 2}},
		{"module.logs quiet empty", "module.logs", registry.Params{"name": "quiet"}},
		{"module.logs ghost missing", "module.logs", registry.Params{"name": "ghost"}},
		{"module.restart echo", "module.restart", registry.Params{"name": "echo"}},
		{"module.disable echo", "module.disable", registry.Params{"name": "echo"}},
		{"module.enable echo", "module.enable", registry.Params{"name": "echo"}},
		{"module.rm quiet", "module.rm", registry.Params{"name": "quiet"}},
		{"module.install widget", "module.install", registry.Params{"path": f.widgetSrc}},
		{"harness.models claude", "harness.models", registry.Params{"type": "claude"}},
		{"harness.models stub", "harness.models", registry.Params{"type": "stub"}},
		{"harness.codex-approval.get default", "harness.codex-approval.get", registry.Params{}},
		{"harness.codex-approval.set", "harness.codex-approval.set", registry.Params{"mode": harness.CodexApprovalApproveForMe}},
		{"harness.codex-approval.get stored", "harness.codex-approval.get", registry.Params{}},
		{"secret.store", "secret.store", registry.Params{"name": "smoke", "key": "TOKEN", "value": "v"}},
		{"secret.ls smoke", "secret.ls", registry.Params{"name": "smoke"}},
		{"secret.ls bare", "secret.ls", registry.Params{"name": "bare"}},
		{"secret.rm", "secret.rm", registry.Params{"name": "smoke", "key": "TOKEN"}},
		{"fs.list root", "fs.list", registry.Params{}},
		{"fs.list proj", "fs.list", registry.Params{"path": "proj"}},
		upload,
	}
	values := map[string]any{}
	for _, call := range calls {
		value, err := h(t, call.path)(f.c, call.params)
		if err != nil {
			t.Fatalf("%s: %v", call.label, err)
		}
		values[call.label] = value
	}
	// module.routes and module.action need a running module; a fake host
	// returns the module-defined bodies they forward.
	running := &fakeModules{
		routesFn: func(string) (map[string]any, error) {
			return map[string]any{"routes": map[string]any{"c1": "chat:orders"}, "has_token": true}, nil
		},
		actionFn: func(_ string, body map[string]any) (map[string]any, error) {
			if body["action"] == "status" {
				return map[string]any{"result": map[string]any{"connected": true}}, nil
			}
			return map[string]any{"ok": true, "subscriptions": []any{"chat:in"}}, nil
		},
	}
	fakeCtx := *f.c
	fakeCtx.ModuleHost = running
	fakeCalls := []call{
		{"module.routes echo", "module.routes", registry.Params{"name": "echo"}},
		{"module.action result", "module.action", registry.Params{"name": "echo", "action": "status"}},
		{"module.action public", "module.action", registry.Params{"name": "echo", "action": "bind", "data": `{"chat":"c1"}`}},
	}
	for _, call := range fakeCalls {
		value, err := h(t, call.path)(&fakeCtx, call.params)
		if err != nil {
			t.Fatalf("%s: %v", call.label, err)
		}
		values[call.label] = value
	}
	calls = append(calls, fakeCalls...)
	recorder := newGoldenRecorder(t, map[string]bool{},
		f.c.BaseDir, "$BASE", f.fsRoot, "$FSROOT", f.widgetSrc, "$WIDGET",
		uploadDir(t, f.c.BaseDir), "$UPLOAD")
	for _, call := range calls {
		recorder.record(call.label, values[call.label])
	}
	recorder.check("module_responses.golden.json", *updateModulesGolden)
}
