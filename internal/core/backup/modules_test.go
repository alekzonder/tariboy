package backup

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/agentdir"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// fakeModules is a ModuleExporter and ModuleImporter over fixed answers.
type fakeModules struct {
	export    map[string]json.RawMessage
	exportErr error
	onExport  func()
	available map[string]bool
	importErr map[string]error
	imports   map[string]modproto.ImportRequest
	// onImport runs inside Import, to observe what is on disk and in the
	// database when the module is called.
	onImport func(module string, req modproto.ImportRequest)
}

func (f *fakeModules) Export(string) (map[string]json.RawMessage, error) {
	if f.onExport != nil {
		f.onExport()
	}
	return f.export, f.exportErr
}

func (f *fakeModules) Available(module string) bool { return f.available[module] }

func (f *fakeModules) Import(module string, req modproto.ImportRequest) error {
	if f.imports == nil {
		f.imports = map[string]modproto.ImportRequest{}
	}
	f.imports[module] = req
	if f.onImport != nil {
		f.onImport(module, req)
	}
	return f.importErr[module]
}

var scriptTables = []string{"scripts", "script_runs", "script_result_outbox"}

// preModuleTables is the backup table list of a daemon before the scripts
// module: the core dumped and restored the script tables itself, between
// schedules and mail.
func preModuleTables() []tableSpec {
	var core, scripts []tableSpec
	for _, ts := range backupTables {
		if ts.legacy {
			ts.legacy = false
			scripts = append(scripts, ts)
		} else {
			core = append(core, ts)
		}
	}
	slices.SortStableFunc(scripts, func(a, b tableSpec) int {
		return slices.Index(scriptTables, a.name) - slices.Index(scriptTables, b.name)
	})
	mail := len(core) - 1
	return slices.Concat(core[:mail], scripts, core[mail:])
}

// oldArchiveMeta is the archive of bot that a daemon before the scripts
// module wrote: its tables hold the script rows.
func oldArchiveMeta(t *testing.T, src *store.Store, agentsDir string) (Meta, map[string][]byte) {
	t.Helper()
	meta, files := builtMeta(t, src, agentsDir)
	tables, err := dumpTables(src.DB, "bot", Options{}, preModuleTables())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range scriptTables {
		if len(tables[name]) == 0 {
			t.Fatalf("old archive has no %s rows", name)
		}
	}
	meta.Tables = tables
	return meta, files
}

func TestBuildWritesModuleSections(t *testing.T) {
	t.Parallel()
	s, agentsDir := seed(t)
	section := json.RawMessage(`{"tables":{"scripts":[{"id":"bot-scr-1"}]}}`)
	var arc bytes.Buffer
	opts := Options{Modules: &fakeModules{export: map[string]json.RawMessage{"scripts": section}}}
	if _, err := Build(&arc, s, agentsDir, "bot", opts, clk); err != nil {
		t.Fatal(err)
	}
	m := readMeta(t, arc.Bytes())
	var got, want any
	if err := json.Unmarshal(m.Modules["scripts"], &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(section, &want); err != nil {
		t.Fatal(err)
	}
	if len(m.Modules) != 1 || !jsonEqual(got, want) {
		t.Fatalf("modules section = %s, want %s", m.Modules["scripts"], section)
	}

	// No module data: no modules key at all, as an archive of today.
	arc.Reset()
	if _, err := Build(&arc, s, agentsDir, "bot", Options{Modules: &fakeModules{}}, clk); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(metaJSON(t, arc.Bytes()), `"modules"`) {
		t.Fatal("an archive without module data has a modules key")
	}
}

func TestBuildFailsWhenAModuleCannotExport(t *testing.T) {
	t.Parallel()
	s, agentsDir := seed(t)
	cause := errors.New("module scripts is not running")
	var arc bytes.Buffer
	_, err := Build(&arc, s, agentsDir, "bot", Options{Modules: &fakeModules{exportErr: cause}}, clk)
	if !errors.Is(err, cause) {
		t.Fatalf("Build = %v, want the export error", err)
	}
	if arc.Len() != 0 {
		t.Fatalf("a failed export wrote %d archive bytes", arc.Len())
	}
}

// TestDumpSkipsLegacyTables: the script tables are Legacy, so their rows
// belong to the scripts module and the core no longer puts them into an
// archive, even while rows remain in the core tables.
func TestDumpSkipsLegacyTables(t *testing.T) {
	t.Parallel()
	s, _ := seed(t)
	tables, err := dumpTables(s.DB, "bot", Options{}, backupTables)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range scriptTables {
		if _, ok := tables[name]; ok {
			t.Errorf("legacy table %s dumped", name)
		}
	}
	if len(tables["schedules"]) != 2 {
		t.Fatalf("schedules = %v", tables["schedules"])
	}
}

// TestRestoreImportsModuleSections: after the core rows commit and the files
// are unpacked, each module section goes to its module with the new name,
// the archive's name and the absolute agent directory.
func TestRestoreImportsModuleSections(t *testing.T) {
	t.Parallel()
	src, agentsDir := seed(t)
	section := json.RawMessage(`{"tables":{}}`)
	var arc bytes.Buffer
	if _, err := Build(&arc, src, agentsDir, "bot", Options{Modules: &fakeModules{export: map[string]json.RawMessage{"scripts": section}}}, clk); err != nil {
		t.Fatal(err)
	}
	dst := storetest.Open(t)
	dstAgents := filepath.Join(t.TempDir(), "agents")
	root := agentdir.New(dstAgents, "clone").Root
	mods := &fakeModules{available: map[string]bool{"scripts": true}}
	mods.onImport = func(string, modproto.ImportRequest) {
		if _, err := os.Stat(filepath.Join(root, "meta.txt")); err != nil {
			t.Errorf("files not unpacked before the import: %v", err)
		}
		if _, err := agent.NewStore(dst).Get("clone"); err != nil {
			t.Errorf("core rows not committed before the import: %v", err)
		}
	}
	res, err := Restore(bytes.NewReader(arc.Bytes()), dst, dstAgents, RestoreOptions{NewName: "clone", Modules: mods})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Skipped) != 0 {
		t.Fatalf("skipped = %v", res.Skipped)
	}
	req, ok := mods.imports["scripts"]
	if !ok || req.Agent != "clone" || req.OldName != "bot" || req.AgentDir != root || !filepath.IsAbs(req.AgentDir) ||
		!bytes.Equal(compactJSON(t, req.Data), compactJSON(t, section)) || req.LegacyTables != nil {
		t.Fatalf("import = %+v (ok=%v)", req, ok)
	}
}

// TestRestoreRoutesLegacyTablesToTheirModule: rows of a Legacy table in an
// old archive are not written by the core; they go to the module that owns
// the table (store.LegacyModuleTables) as legacy_tables, untouched.
func TestRestoreRoutesLegacyTablesToTheirModule(t *testing.T) {
	t.Parallel()
	src, agentsDir := seed(t)
	meta, files := oldArchiveMeta(t, src, agentsDir)
	arc := archiveWithFiles(t, meta, files)
	dst := storetest.Open(t)
	dstAgents := filepath.Join(t.TempDir(), "agents")
	mods := &fakeModules{available: map[string]bool{"scripts": true}}
	res, err := Restore(bytes.NewReader(arc), dst, dstAgents, RestoreOptions{NewName: "clone", Modules: mods})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Skipped) != 0 {
		t.Fatalf("skipped = %v", res.Skipped)
	}
	for _, table := range scriptTables {
		if n := countRows(t, dst, `SELECT COUNT(*) FROM `+table); n != 0 {
			t.Errorf("core restored %d rows of legacy table %s", n, table)
		}
	}
	if n := countRows(t, dst, `SELECT COUNT(*) FROM schedules WHERE agent='clone'`); n != 2 {
		t.Fatalf("core tables not restored: %d schedules", n)
	}
	req := mods.imports["scripts"]
	if req.Agent != "clone" || req.OldName != "bot" || len(req.Data) != 0 || len(req.LegacyTables) != len(scriptTables) {
		t.Fatalf("import = %+v", req)
	}
	for _, table := range scriptTables {
		if !jsonEqual(req.LegacyTables[table], meta.Tables[table]) {
			t.Errorf("legacy %s = %v, want the archive's %v", table, req.LegacyTables[table], meta.Tables[table])
		}
	}
}

// TestForcedRestoreDeletesLegacyRows: an overwrite deletes the agent's rows
// that remain in the legacy tables, as removing the agent does, and writes
// none; the module imports the archive's data.
func TestForcedRestoreDeletesLegacyRows(t *testing.T) {
	t.Parallel()
	src, agentsDir := seed(t)
	meta, files := builtMeta(t, src, agentsDir)
	arc := archiveWithFiles(t, meta, files)
	if _, err := Restore(bytes.NewReader(arc), src, agentsDir, RestoreOptions{Force: true}); err != nil {
		t.Fatal(err)
	}
	for _, table := range scriptTables {
		if n := countRows(t, src, `SELECT COUNT(*) FROM `+table+` WHERE agent='bot'`); n != 0 {
			t.Errorf("%d rows of %s survived the overwrite", n, table)
		}
	}
	if n := countRows(t, src, `SELECT COUNT(*) FROM schedules WHERE agent='bot'`); n != 2 {
		t.Fatalf("core rows not restored: %d schedules", n)
	}
}

// TestRestoreSkipsUnavailableModules: a section or legacy tables of a module
// that is missing, disabled or not running are skipped and named, sorted and
// once each; the restore succeeds. No importer at all skips every module.
func TestRestoreSkipsUnavailableModules(t *testing.T) {
	t.Parallel()
	src, agentsDir := seed(t)
	meta, files := oldArchiveMeta(t, src, agentsDir)
	meta.Modules = map[string]json.RawMessage{"zeta": json.RawMessage(`{}`), "scripts": json.RawMessage(`{}`)}
	arc := archiveWithFiles(t, meta, files)
	for name, mods := range map[string]ModuleImporter{"unavailable": &fakeModules{}, "no modules": nil} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dst := storetest.Open(t)
			res, err := Restore(bytes.NewReader(arc), dst, filepath.Join(t.TempDir(), "agents"), RestoreOptions{Modules: mods})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(res.Skipped, []string{"scripts", "zeta"}) {
				t.Fatalf("skipped = %v", res.Skipped)
			}
			if fm, ok := mods.(*fakeModules); ok && len(fm.imports) != 0 {
				t.Fatalf("unavailable module imported: %v", fm.imports)
			}
			if _, err := agent.NewStore(dst).Get("bot"); err != nil {
				t.Fatalf("agent not restored: %v", err)
			}
		})
	}
}

// TestRestoreModuleImportFailureNamesTheModule: the core rows are committed
// when a module import fails, so the error says the agent itself was
// restored and names the module whose data was not.
func TestRestoreModuleImportFailureNamesTheModule(t *testing.T) {
	t.Parallel()
	src, agentsDir := seed(t)
	meta, files := builtMeta(t, src, agentsDir)
	meta.Modules = map[string]json.RawMessage{"scripts": json.RawMessage(`{}`), "other": json.RawMessage(`{}`)}
	arc := archiveWithFiles(t, meta, files)
	dst := storetest.Open(t)
	mods := &fakeModules{available: map[string]bool{"scripts": true, "other": true},
		importErr: map[string]error{"scripts": errors.New("import scripts: conflict")}}
	_, err := Restore(bytes.NewReader(arc), dst, filepath.Join(t.TempDir(), "agents"), RestoreOptions{Modules: mods})
	if err == nil {
		t.Fatal("restore with a failed module import succeeded")
	}
	for _, want := range []string{`agent "bot" was restored`, "module scripts", "import scripts: conflict"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "module other") {
		t.Errorf("error %q names a module whose import succeeded", err)
	}
	if _, ok := mods.imports["other"]; !ok {
		t.Error("a failed import stopped the imports of the other modules")
	}
	if _, err := agent.NewStore(dst).Get("bot"); err != nil {
		t.Fatalf("agent not restored: %v", err)
	}
}

// TestEveryLegacyTableHasAModule: the restore routes a Legacy table's rows to
// the module that store.LegacyModuleTables names; one without a module would
// lose its rows.
func TestEveryLegacyTableHasAModule(t *testing.T) {
	t.Parallel()
	for _, at := range store.AgentTables {
		if at.Legacy && legacyModule(at.Name) == "" {
			t.Errorf("legacy table %s has no module in store.LegacyModuleTables", at.Name)
		}
	}
	if legacyModule("script_runs") != "scripts" || legacyModule("schedules") != "" {
		t.Fatal("legacyModule does not follow store.LegacyModuleTables")
	}
}

func metaJSON(t *testing.T, archive []byte) string {
	t.Helper()
	meta, _, err := readArchive(bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func compactJSON(t *testing.T, raw json.RawMessage) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// jsonEqual compares two values by their JSON encoding.
func jsonEqual(a, b any) bool {
	ra, errA := json.Marshal(a)
	rb, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(ra, rb)
}

type changeOnWrite struct {
	bytes.Buffer
	change func()
}

func (w *changeOnWrite) Write(data []byte) (int, error) {
	if w.change != nil {
		w.change()
		w.change = nil
	}
	return w.Buffer.Write(data)
}

func TestGoalExportReplaced(t *testing.T) {
	t.Parallel()
	for name, query := range map[string]string{
		"new incarnation": "UPDATE agent_identities SET incarnation=lower(hex(randomblob(16))) WHERE name='bot'",
		"new revision":    "UPDATE agents SET goal_config_revision=goal_config_revision+1 WHERE name='bot'",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, dir := seed(t)
			w := &changeOnWrite{change: func() {
				if _, err := s.DB.Exec(query); err != nil {
					t.Fatal(err)
				}
			}}
			if _, err := Build(w, s, dir, "bot", Options{}, clk); err == nil || w.change != nil {
				t.Errorf("source changed during write, Build returned %v", err)
			}
		})
	}
}

func TestGoalArchivePrivateTables(t *testing.T) {
	t.Parallel()
	s, dir := seed(t)
	dst := storetest.Open(t)
	refs := store.NewAgentReferences(dst)
	dstDir := t.TempDir()
	for _, section := range []string{`{}`, `{"current_task_key":"","last_delivery_at":""}`, `{"current_task_key":"T-1","last_delivery_at":"` + ownedGoalDelivery + `"}`} {
		modules := &fakeModules{export: map[string]json.RawMessage{"tasks": json.RawMessage(section)}, available: map[string]bool{"tasks": true}}
		for _, secrets := range []bool{false, true} {
			var arc bytes.Buffer
			if _, err := Build(&arc, s, dir, "bot", Options{Modules: modules, IncludeSecrets: secrets}, clk); err != nil {
				t.Fatal(err)
			}
			m := readMeta(t, arc.Bytes())
			if _, ok := m.Tables["task_agent_goals"]; ok || string(compactJSON(t, m.Modules["tasks"])) != section {
				t.Fatalf("shared table=%v, data=%s", ok, m.Modules["tasks"])
			}
			modules.imports = nil
			opts := RestoreOptions{NewName: "clone", Force: true, References: refs, Modules: modules}
			if _, err := Restore(&arc, dst, dstDir, opts); err != nil {
				t.Fatal(err)
			}
			req := modules.imports["tasks"]
			if req.Agent != "clone" || req.Incarnation != readLocalIdentity(t, dst, "clone").id || string(compactJSON(t, req.Data)) != section {
				t.Fatalf("private restore: %+v", req)
			}
		}
	}
}

func TestGroupMembershipOnlyInModuleSection(t *testing.T) {
	t.Parallel()
	src, dir := seed(t)
	meta, files := builtMeta(t, src, dir)
	row := meta.Tables["agents"][0]
	if _, ok := row["group"]; ok {
		t.Error("core exported group membership")
	}
	row["group"] = "obsolete"
	section := json.RawMessage(`{"group":"crew"}`)
	meta.Modules = map[string]json.RawMessage{"groups": section}
	dst := storetest.Open(t)
	mods := &fakeModules{available: map[string]bool{"groups": true}}
	_, err := Restore(bytes.NewReader(archiveWithFiles(t, meta, files)), dst, t.TempDir(), RestoreOptions{NewName: "clone", Modules: mods})
	if err != nil {
		t.Fatal(err)
	}
	if countRows(t, dst, `SELECT COUNT(*) FROM agents WHERE name='clone' AND "group"=''`) != 1 {
		t.Error("core restored obsolete membership")
	}
	req := mods.imports["groups"]
	if req.Agent != "clone" || req.Incarnation != readLocalIdentity(t, dst, "clone").id || !bytes.Equal(compactJSON(t, req.Data), section) {
		t.Fatalf("group import = %+v", req)
	}
}
