package daemon

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/commands"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/maintenance"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/testutil"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// TestDaemonWiresModuleDataHooks: the daemon's backup calls agent.export of
// a serving module. Maintenance takes its snapshot and reports its partial
// cleanup. Once the module is disabled a backup fails with module_unavailable
// naming it.
func TestDaemonWiresModuleDataHooks(t *testing.T) {
	t.Parallel()
	base := testutil.ShortDir(t)
	p := paths.New(base)
	st := storetest.OpenAt(t, p.DB())
	if _, err := st.DB.Exec("INSERT INTO agents(name,image_ref) VALUES ('bot','basic:latest')"); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	mod := writeFakeModule(t)
	manifest := strings.Replace(fakeModuleManifest, `"hooks": ["module.stop"]`,
		`"hooks": ["module.stop", "agent.export", "agent.import", "data.snapshot", "maintenance.nightly"],
  "agent_data": [{"name": "fake rows", "on_remove": "delete", "backup": true}]`, 1)
	if manifest == fakeModuleManifest {
		t.Fatal("fake manifest has no hooks line to extend")
	}
	if err := os.WriteFile(filepath.Join(mod.dir, "module.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	cl, _ := startIsolatedDaemon(t, base)
	if _, err := cl.Call("POST", "/api/modules", map[string]any{"path": mod.dir}); err != nil {
		t.Fatal(err)
	}
	waitAnswer(t, p.Socket(), "GET", "/api/fake/ping", 200, `"caller":"operator"`)

	archive := filepath.Join(t.TempDir(), "bot.tar.gz")
	if _, err := cl.Call("POST", "/api/backup", map[string]any{"target": "bot", "output": archive}); err != nil {
		t.Fatal(err)
	}
	res := runMaintenance(t, p.Socket())
	if res.Deleted["module:fake:rows"] != 4 || !strings.Contains(res.Error, "module fake: partial cleanup") {
		t.Fatalf("partial module cleanup: %+v", res)
	}
	if !testutil.WaitFor(5*time.Second, func() bool {
		r := mod.records(t)
		return slices.Contains(r, "hook agent.export") && slices.Contains(r, "hook data.snapshot")
	}) {
		t.Fatalf("module records = %v", mod.records(t))
	}
	snaps, err := filepath.Glob(filepath.Join(base, "backups", "db", "modules", "fake-*"))
	if err != nil || len(snaps) != 1 {
		t.Fatalf("module snapshot directories = %v (%v)", snaps, err)
	}

	if _, err := cl.Call("POST", "/api/modules/fake/disable", nil); err != nil {
		t.Fatal(err)
	}
	_, err = cl.Call("POST", "/api/backup", map[string]any{"target": "bot", "output": archive})
	if err == nil || !strings.Contains(err.Error(), "module_unavailable") || !strings.Contains(err.Error(), "module fake") {
		t.Fatalf("backup with the module disabled = %v, want module_unavailable naming fake", err)
	}
	if _, err := os.Stat(archive); !os.IsNotExist(err) {
		t.Fatalf("archive after a failed backup: %v", err)
	}
}

func runMaintenance(t *testing.T, sock string) maintenance.Result {
	t.Helper()
	code, body := unixCall(t, sock, "POST", "/api/maintenance/run", "")
	var env struct {
		OK     bool               `json:"ok"`
		Result maintenance.Result `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &env); err != nil || code != http.StatusOK || !env.OK {
		t.Fatalf("maintenance.run = %d %s: %v", code, body, err)
	}
	return env.Result
}

func TestModuleDataGoalArchiveStatus(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	if _, err := st.DB.Exec("INSERT INTO agents(name,image_ref) VALUES ('bot','basic:latest')"); err != nil {
		t.Fatal(err)
	}
	goal := moduleInfo("tasks", true, true, modproto.HookAgentExport, modproto.HookAgentImport)
	goal.Manifest.AgentFields = []string{modproto.AgentFieldCurrentGoalTaskKey}
	host := &fakeModuleHost{modules: []modulehost.ModuleInfo{goal}, answers: map[string]json.RawMessage{"tasks": json.RawMessage(`{}`)}}
	handler := api.NewServer(commands.BuildRegistry(), &dispatch.Ctx{
		Store:           st,
		BaseDir:         t.TempDir(),
		AgentReferences: store.NewAgentReferences(st),
		Modules:         newModuleData(host),
		Log:             slog.New(slog.NewTextHandler(io.Discard, nil)),
	}).Handler()
	call := func(t *testing.T, route string, args map[string]any, code int, want string) {
		t.Helper()
		data, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("POST", "/api/"+route, bytes.NewReader(data)))
		if w.Code != code || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("%s: want %d %q, got %d %s", route, code, want, w.Code, w.Body)
		}
	}
	path := filepath.Join(t.TempDir(), "archive")
	save := map[string]any{"target": "bot", "output": path}
	load := map[string]any{"file": path, "name": "clone", "force": true}
	call(t, "backup", save, 200, "archive")
	host.errs = map[string]error{"tasks": errors.New("hook failed")}
	call(t, "restore", load, 400, "restore_failed")
	save["output"] = filepath.Join(t.TempDir(), "retry")
	call(t, "backup", save, 400, "backup_failed")
	host.errs = nil
	call(t, "restore", load, 200, "clone")
	for _, state := range []string{"disabled", "down", "off", "missing"} {
		t.Run(state, func(t *testing.T) {
			host.modules = []modulehost.ModuleInfo{goal}
			host.modules[0].Running = false
			host.modules[0].Enabled = state != "disabled"
			host.off = state == "off"
			if state == "missing" {
				host.modules = nil
				call(t, "backup", save, 200, "retry")
				// A provider installed later sees no section from this backup.
				host.modules = []modulehost.ModuleInfo{goal}
				host.calls = nil
				call(t, "restore", map[string]any{"file": save["output"], "name": "another"}, 200, "another")
				if len(host.calls) != 0 {
					t.Fatalf("imported absent section: %v", host.calls)
				}
				host.modules = nil
			} else {
				call(t, "backup", save, 409, "module_unavailable")
			}
			call(t, "restore", load, 200, `"skipped_modules":["tasks"]`)
		})
	}
}
