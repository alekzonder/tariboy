package daemon

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
)

// TestDaemonWiresModuleDataHooks: the daemon's backup calls agent.export of
// a serving module, the nightly maintenance calls data.snapshot with a
// directory under <base>/backups/db/modules, and once the module is disabled
// a backup fails with module_unavailable naming it.
func TestDaemonWiresModuleDataHooks(t *testing.T) {
	t.Parallel()
	base := testutil.ShortDir(t)
	p := paths.New(base)
	storetest.Seed(t, p.DB())
	mod := writeFakeModule(t)
	manifest := strings.Replace(fakeModuleManifest, `"hooks": ["module.stop"]`,
		`"hooks": ["module.stop", "agent.export", "agent.import", "data.snapshot"],
  "agent_data": [{"name": "fake rows", "on_remove": "delete", "backup": true}]`, 1)
	if manifest == fakeModuleManifest {
		t.Fatal("fake manifest has no hooks line to extend")
	}
	if err := os.WriteFile(filepath.Join(mod.dir, "plugin.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	cl, _ := startIsolatedDaemon(t, base)
	if _, err := cl.Call("POST", "/api/plugins", map[string]any{"path": mod.dir}); err != nil {
		t.Fatal(err)
	}
	waitAnswer(t, p.Socket(), "GET", "/api/fake/ping", 200, `"caller":"operator"`)

	archive := filepath.Join(t.TempDir(), "bot.tar.gz")
	if _, err := cl.Call("POST", "/api/backup", map[string]any{"target": "bot", "output": archive}); err != nil {
		t.Fatal(err)
	}
	if _, err := cl.Call("POST", "/api/maintenance/run", nil); err != nil {
		t.Fatal(err)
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

	if _, err := cl.Call("POST", "/api/plugins/fake/disable", nil); err != nil {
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
