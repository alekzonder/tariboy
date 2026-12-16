package commands

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/core/store"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestBackupRestoreCommands(t *testing.T) {
	t.Parallel()
	c, as, _ := ctxWithStore(t)
	as.Create(agent.Agent{Name: "bot", ImageRef: "img:1"})
	// c.BaseDir is a temp dir from the helper; ensure the agents dir exists.
	os.MkdirAll(filepath.Join(c.BaseDir, "agents", "bot"), 0o700)
	os.WriteFile(filepath.Join(c.BaseDir, "agents", "bot", "config.json"), []byte(`{"Name":"bot"}`), 0o600)

	out := filepath.Join(t.TempDir(), "bot.tar.gz")
	res, err := h(t, "backup")(c, registry.Params{"target": "bot", "output": out})
	if err != nil {
		t.Fatal(err)
	}
	if res.(BackupResult).Path != out {
		t.Fatalf("backup result = %+v", res)
	}
	if fi, err := os.Stat(out); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("archive perms: %v %v", fi, err)
	}
	// Restore under a new name.
	rr, err := h(t, "restore")(c, registry.Params{"file": out, "name": "clone"})
	if err != nil {
		t.Fatal(err)
	}
	if rr.(RestoreResult).Agent != "clone" {
		t.Fatalf("restore result = %+v", rr)
	}
	if _, err := as.Get("clone"); err != nil {
		t.Fatalf("restored agent missing: %v", err)
	}
}

func TestBackupIncludeSecretsWarns(t *testing.T) {
	t.Parallel()
	c, as, _ := ctxWithStore(t)
	as.Create(agent.Agent{Name: "bot", ImageRef: "img:1"})
	os.MkdirAll(filepath.Join(c.BaseDir, "agents", "bot"), 0o700)

	out := filepath.Join(t.TempDir(), "bot.tar.gz")
	res, err := h(t, "backup")(c, registry.Params{"target": "bot", "output": out, "include-secrets": true})
	if err != nil {
		t.Fatal(err)
	}
	if w := res.(BackupResult).Warning; w == "" {
		t.Fatalf("expected a warning in backup result when --include-secrets is set, got %+v", res)
	}

	// Without --include-secrets, no warning is present.
	out2 := filepath.Join(t.TempDir(), "bot2.tar.gz")
	res2, err := h(t, "backup")(c, registry.Params{"target": "bot", "output": out2})
	if err != nil {
		t.Fatal(err)
	}
	if data, err := json.Marshal(res2); err != nil || strings.Contains(string(data), `"warning"`) {
		t.Fatalf("did not expect a warning without --include-secrets, got %+v", res2)
	}
}

// fakeModuleData is the daemon's module data access over fixed answers.
type fakeModuleData struct {
	exportErr error
	sections  map[string]json.RawMessage
	available map[string]bool
	imported  []string
	agentData []store.ModuleData
}

func (f *fakeModuleData) Export(string) (map[string]json.RawMessage, error) {
	return f.sections, f.exportErr
}
func (f *fakeModuleData) Available(m string) bool { return f.available[m] }
func (f *fakeModuleData) Import(m string, _ modproto.ImportRequest) error {
	f.imported = append(f.imported, m)
	return nil
}
func (f *fakeModuleData) AgentData() []store.ModuleData { return f.agentData }

// TestBackupFailsForAnUnavailableModule: the module's error reaches the
// caller with its code, and no partial archive is left behind.
func TestBackupFailsForAnUnavailableModule(t *testing.T) {
	t.Parallel()
	c, as, _ := ctxWithStore(t)
	as.Create(agent.Agent{Name: "bot", ImageRef: "img:1"})
	c.Modules = &fakeModuleData{exportErr: api.UserError{Code: "module_unavailable", Status: 409,
		Msg: "module scripts keeps data of agents but is not running; enable it or remove it"}}
	out := filepath.Join(t.TempDir(), "bot.tar.gz")
	_, err := h(t, "backup")(c, registry.Params{"target": "bot", "output": out})
	var ue api.UserError
	if !errors.As(err, &ue) || ue.Code != "module_unavailable" || ue.Status != 409 || !strings.Contains(ue.Msg, "module scripts") {
		t.Fatalf("backup = %#v, want module_unavailable naming the module", err)
	}
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial archive left behind: %v", err)
	}
}

// TestRestoreReportsSkippedModules: a module section whose module is not
// available is skipped and named in skipped_modules; an available one is
// imported.
func TestRestoreReportsSkippedModules(t *testing.T) {
	t.Parallel()
	c, as, _ := ctxWithStore(t)
	as.Create(agent.Agent{Name: "bot", ImageRef: "img:1"})
	mods := &fakeModuleData{sections: map[string]json.RawMessage{"scripts": json.RawMessage(`{"x":1}`), "notes": json.RawMessage(`{}`)},
		available: map[string]bool{"scripts": true}}
	c.Modules = mods
	out := filepath.Join(t.TempDir(), "bot.tar.gz")
	if _, err := h(t, "backup")(c, registry.Params{"target": "bot", "output": out}); err != nil {
		t.Fatal(err)
	}
	rr, err := h(t, "restore")(c, registry.Params{"file": out, "name": "clone"})
	if err != nil {
		t.Fatal(err)
	}
	if got := rr.(RestoreResult).SkippedModules; !slices.Equal(got, []string{"notes"}) {
		t.Fatalf("skipped_modules = %v", got)
	}
	if !slices.Equal(mods.imported, []string{"scripts"}) {
		t.Fatalf("imported = %v", mods.imported)
	}
}

// TestAgentRmReportsModuleData: the removal report names the agent_data of
// the modules the daemon passes, after the core names.
func TestAgentRmReportsModuleData(t *testing.T) {
	t.Parallel()
	c, _, _ := ctxWithStore(t)
	runAgent(t, c, "smoke", "basic:latest")
	modules := []store.ModuleData{{Module: "scripts", Names: []string{"scripts", "script runs"}}}
	c.Modules = &fakeModuleData{agentData: modules}
	out, err := h(t, "agent.rm")(c, registry.Params{"name": "smoke"})
	if err != nil {
		t.Fatal(err)
	}
	deleted, kept := store.RemovalReport(store.RemoveModeRemove, modules)
	if res := out.(AgentRemoveResult); !slices.Equal(res.Deleted, deleted) || !slices.Equal(res.Kept, kept) {
		t.Fatalf("report = %v / %v, want %v / %v", res.Deleted, res.Kept, deleted, kept)
	}
}

func TestBackupRejectsBadAgentName(t *testing.T) {
	t.Parallel()
	c, _, _ := ctxWithStore(t)
	out := filepath.Join(t.TempDir(), "bad.tar.gz")
	if _, err := h(t, "backup")(c, registry.Params{"target": "../etc", "output": out}); err == nil {
		t.Fatal("expected an error for an invalid agent name")
	}
}

type changedBackupSource struct {
	*fakeModuleData
	change func()
}

func (f changedBackupSource) Export(name string) (map[string]json.RawMessage, error) {
	f.change()
	return f.fakeModuleData.Export(name)
}

func TestBackupRemovesMixedArchive(t *testing.T) {
	t.Parallel()
	c, as, _ := ctxWithStore(t)
	if err := as.Create(agent.Agent{Name: "bot", ImageRef: "img:1"}); err != nil {
		t.Fatal(err)
	}
	c.Modules = changedBackupSource{&fakeModuleData{}, func() {
		if _, err := c.Store.DB.Exec("UPDATE agents SET goal_config_revision=goal_config_revision+1 WHERE name='bot'"); err != nil {
			t.Fatal(err)
		}
	}}
	out := filepath.Join(t.TempDir(), "mixed.tar.gz")
	_, err := h(t, "backup")(c, registry.Params{"target": "bot", "output": out})
	var ue api.UserError
	if !errors.As(err, &ue) || ue.Code != "backup_failed" {
		t.Errorf("backup error: %v", err)
	}
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("partial archive left behind: %v", err)
	}
}

func TestBackupMissingSource(t *testing.T) {
	t.Parallel()
	c, _, _ := ctxWithStore(t)
	out := filepath.Join(t.TempDir(), "missing.tar.gz")
	_, err := h(t, "backup")(c, registry.Params{"target": "missing", "output": out})
	var ue api.UserError
	if !errors.As(err, &ue) || ue.Code != "backup_failed" {
		t.Errorf("missing agent: %v", err)
	}
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("partial archive left behind: %v", err)
	}
}
