package backup

import (
	"archive/tar"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/alekzonder/tariboy/internal/agent"
	"github.com/alekzonder/tariboy/internal/migrate"
	"github.com/alekzonder/tariboy/internal/modproto"
	tasksmodule "github.com/alekzonder/tariboy/internal/modules/tasks"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/store/storetest"
)

func storetestOpenForGoal(t *testing.T) *store.Store {
	t.Helper()
	return storetest.Open(t)
}

func assertGoalStateRow(t *testing.T, s *store.Store, agentName, wantKey, wantDelivery string) {
	t.Helper()
	var key, delivery string
	if err := s.DB.QueryRow(`SELECT current_task_key, last_delivery_at FROM task_agent_goals WHERE agent = ?`, agentName).
		Scan(&key, &delivery); err != nil {
		t.Fatal(err)
	}
	if key != wantKey || delivery != wantDelivery {
		t.Fatalf("Goal state of %s = (%q, %q); want (%q, %q)", agentName, key, delivery, wantKey, wantDelivery)
	}
}

const (
	coreGoalDelivery  = "2026-12-11T09:00:00.000000001Z"
	ownedGoalDelivery = "2026-12-11T10:00:00.000000002Z"
)

// TestGoalStateArchiveRoundTrip proves that the normal embedded-stage archive
// carries the Tasks-owned pair, rather than reconstructing it from the core's
// eventually consistent projection. A rename changes only the owner.
func TestGoalStateArchiveRoundTrip(t *testing.T) {
	t.Parallel()
	src, agentsDir := seed(t)
	if _, err := src.DB.Exec(`UPDATE agents SET current_goal_task_key = 'TASK-core', last_goal_delivery_at = ? WHERE name = 'bot'`, coreGoalDelivery); err != nil {
		t.Fatal(err)
	}
	if _, err := src.DB.Exec(`INSERT INTO task_agent_goals(agent, current_task_key, last_delivery_at) VALUES ('bot', 'TASK-owned', ?)`, ownedGoalDelivery); err != nil {
		t.Fatal(err)
	}
	if _, err := src.DB.Exec(`
		INSERT INTO module_agent_references(module, agent) VALUES ('owner','bot');
		INSERT INTO module_agent_reference_versions(module, version) VALUES ('owner', lower(hex(randomblob(16))))`); err != nil {
		t.Fatal(err)
	}
	var built bytes.Buffer
	if _, err := Build(&built, src, agentsDir, "bot", Options{}, clk); err != nil {
		t.Fatal(err)
	}
	meta := readMeta(t, built.Bytes())
	if meta.Manifest.FormatVersion != 1 || meta.Modules != nil {
		t.Fatalf("unexpected archive manifest or modules: %+v, %v", meta.Manifest, meta.Modules)
	}
	for _, table := range []string{"agent_identities", "module_agent_references", "module_agent_reference_versions"} {
		if _, ok := meta.Tables[table]; ok {
			t.Fatalf("local table %s was exported", table)
		}
	}
	for _, column := range []string{"incarnation", "event_after"} {
		if _, ok := meta.Tables["agents"][0][column]; ok {
			t.Fatalf("agents row exported %s", column)
		}
	}
	if !slices.ContainsFunc(store.AgentTables, func(at store.AgentTable) bool {
		return at.Name == "task_agent_goals" && at.BackupOrder == 5
	}) {
		t.Fatal("task_agent_goals must retain backup order 5")
	}
	rows := meta.Tables["task_agent_goals"]
	if len(rows) != 1 || rows[0]["current_task_key"] != "TASK-owned" || rows[0]["last_delivery_at"] != ownedGoalDelivery {
		t.Fatalf("archived Goal state = %+v", rows)
	}

	dst := storetestOpenForGoal(t)
	seen := map[string]bool{readLocalIdentity(t, src, "bot").id: true}
	dir := t.TempDir()
	for i, other := range []string{"a", "b", "c"} {
		if err := agent.NewStore(dst).Create(agent.Agent{Name: other, ImageRef: "i:1"}); err != nil {
			t.Fatal(err)
		}
		if _, err := Restore(bytes.NewReader(built.Bytes()), dst, dir, RestoreOptions{NewName: "clone", Force: i > 0}); err != nil {
			t.Fatal(err)
		}
		got := readLocalIdentity(t, dst, "clone")
		if seen[got.id] || got.after != int64(i+1) {
			t.Fatalf("restore %d identity = %+v, want fresh local id after event %d", i, got, i+1)
		}
		seen[got.id] = true
		assertGoalStateRow(t, dst, "clone", "TASK-owned", ownedGoalDelivery)
	}
}

// TestOldArchiveGoalStateLazySeedAndExistingRowWins covers an archive written
// before task_agent_goals existed. The first read seeds both values from the
// restored AgentView; an existing row, even an intentionally empty one, is
// authoritative and must not be overwritten by a stale projection.
func TestOldArchiveGoalStateLazySeedAndExistingRowWins(t *testing.T) {
	t.Parallel()
	src, agentsDir := seed(t)
	if _, err := src.DB.Exec(`UPDATE agents SET current_goal_task_key = 'TASK-old', last_goal_delivery_at = ? WHERE name = 'bot'`, coreGoalDelivery); err != nil {
		t.Fatal(err)
	}
	var built bytes.Buffer
	if _, err := Build(&built, src, agentsDir, "bot", Options{}, clk); err != nil {
		t.Fatal(err)
	}
	meta, files, err := readArchive(bytes.NewReader(built.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	delete(meta.Tables, "task_agent_goals")
	var extra []tarEntry
	for name, data := range files {
		extra = append(extra, tarEntry{name: "files/" + name, data: data, typ: tar.TypeReg})
	}
	oldArchive := archiveWith(t, meta, extra)

	dst := storetestOpenForGoal(t)
	if _, err := Restore(bytes.NewReader(oldArchive), dst, filepath.Join(t.TempDir(), "agents"), RestoreOptions{NewName: "clone"}); err != nil {
		t.Fatal(err)
	}
	goals := tasksmodule.NewGoalStore(dst.DB, dst.Reader())
	view, err := agent.NewStore(dst).Get("clone")
	if err != nil {
		t.Fatal(err)
	}
	if err := goals.EnsureGoalState(context.Background(), view.ModuleView()); err != nil {
		t.Fatal(err)
	}
	assertGoalStateRow(t, dst, "clone", "TASK-old", coreGoalDelivery)

	if _, err := dst.DB.Exec(`UPDATE task_agent_goals SET current_task_key = '', last_delivery_at = '' WHERE agent = 'clone'`); err != nil {
		t.Fatal(err)
	}
	if _, err := dst.DB.Exec(`UPDATE agents SET current_goal_task_key = 'TASK-stale', last_goal_delivery_at = ? WHERE name = 'clone'`, ownedGoalDelivery); err != nil {
		t.Fatal(err)
	}
	view, err = agent.NewStore(dst).Get("clone")
	if err != nil {
		t.Fatal(err)
	}
	if err := goals.EnsureGoalState(context.Background(), view.ModuleView()); err != nil {
		t.Fatal(err)
	}
	assertGoalStateRow(t, dst, "clone", "", "")
}

type localIdentity struct {
	id    string
	after int64
}

func readLocalIdentity(t *testing.T, s *store.Store, name string) localIdentity {
	t.Helper()
	var got localIdentity
	if err := s.DB.QueryRow(`SELECT incarnation,event_after FROM agent_identities WHERE name=?`, name).Scan(&got.id, &got.after); err != nil {
		t.Fatal(err)
	}
	return got
}

// Open a fresh pre-0091 database. Running an older program on a database
// already upgraded would still see the newer applied migration count.
func beforeIdentities(t *testing.T) *store.Store {
	t.Helper()
	old := fstest.MapFS{}
	files, err := os.ReadDir("../store/migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if file.Name() >= "0091_agent_identities.sql" || !strings.HasSuffix(file.Name(), ".sql") {
			continue
		}
		data, err := os.ReadFile(filepath.Join("../store/migrations", file.Name()))
		if err != nil {
			t.Fatal(err)
		}
		old[file.Name()] = &fstest.MapFile{Data: data}
	}
	db, err := sql.Open("sqlite", ":memory:?_pragma=foreign_keys(ON)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	// The empty fixture has no agent timestamps to convert.
	if err := migrate.Run(db, old, ".", map[string]migrate.Step{"canonical_timestamps": func(*sql.Tx) error { return nil }}); err != nil {
		t.Fatal(err)
	}
	return &store.Store{DB: db}
}

func TestIncarnationArchiveSchemaCompatibility(t *testing.T) {
	t.Parallel()
	old := beforeIdentities(t)
	current, dir := seed(t)
	var arc bytes.Buffer
	man, err := Build(&arc, current, dir, "bot", Options{}, clk)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(bytes.NewReader(arc.Bytes()), old, t.TempDir(), RestoreOptions{}); err == nil || !strings.Contains(err.Error(), "is newer than daemon") {
		t.Fatalf("restore new archive on old database: %v", err)
	}
	if _, err := old.DB.Exec(`INSERT INTO agents(name,image_ref) VALUES ('old','i:1');
		INSERT INTO task_agent_goals(agent,current_task_key) VALUES ('old','TASK-old')`); err != nil {
		t.Fatal(err)
	}
	// Construct the pre-identity fixture directly. Build requires a current source.
	version, err := old.SchemaVersion()
	if err != nil || version >= man.SchemaVersion {
		t.Fatalf("prior schema = %d, %v", version, err)
	}
	tables, err := dumpTables(old.DB, "old", Options{}, backupTables)
	if err != nil {
		t.Fatal(err)
	}
	prior := Meta{Manifest: Manifest{FormatVersion: man.FormatVersion, SchemaVersion: version, Agent: "old", CreatedAt: store.FormatTime(clk())}, Tables: tables}
	if _, err := Restore(bytes.NewReader(archiveWith(t, prior, nil)), current, dir, RestoreOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := readLocalIdentity(t, current, "old"); got.after != 1 || got.id == "" {
		t.Fatalf("old archive identity = %+v", got)
	}
	assertGoalStateRow(t, current, "old", "TASK-old", "")
}

func TestIncarnationRestoreRollback(t *testing.T) {
	t.Parallel()
	s, dir := seed(t)
	meta, _ := builtMeta(t, s, dir)
	before := readLocalIdentity(t, s, "bot")
	if _, err := s.DB.Exec(`INSERT INTO task_agent_goals(agent,current_task_key) VALUES ('bot','TASK-live')`); err != nil {
		t.Fatal(err)
	}
	reject := func(want string) {
		t.Helper()
		_, err := Restore(bytes.NewReader(archiveWith(t, meta, nil)), s, dir, RestoreOptions{Force: true})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("restore error = %v, want %q", err, want)
		}
		if got := readLocalIdentity(t, s, "bot"); got != before {
			t.Fatalf("rollback changed identity from %+v to %+v", before, got)
		}
		assertGoalStateRow(t, s, "bot", "TASK-live", "")
	}
	for _, col := range []string{"incarnation", "event_after"} {
		meta.Tables["agents"][0][col] = "forged"
		reject(`archive column "` + col + `" is not in table agents`)
		delete(meta.Tables["agents"][0], col)
	}
	// Schedules follow the agent insert and its trigger.
	meta.Tables["schedules"][0]["invalid"] = true
	reject(`archive column "invalid" is not in table schedules`)
	delete(meta.Tables["schedules"][0], "invalid")
	if _, err := s.DB.Exec(`
		INSERT INTO task_queues(prefix,name,created_at,updated_at) VALUES ('OPS','Ops','t','t');
		INSERT INTO task_agent_pools(id,queue_prefix,name,created_at,updated_at) VALUES (1,'OPS','workers','t','t');
		INSERT INTO task_agent_pool_members(pool_id,agent,position) VALUES (1,'bot',0)`); err != nil {
		t.Fatal(err)
	}
	reject("FOREIGN KEY")
}

func TestIncarnationRestoreCommittedBeforeFilesAndModules(t *testing.T) {
	t.Parallel()
	s, dir := seed(t)
	meta, _ := builtMeta(t, s, dir)
	const fake = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	meta.Tables["agent_identities"] = []map[string]any{{"name": "bot", "incarnation": fake, "event_after": 999}}
	meta.Modules = map[string]json.RawMessage{"tasks": json.RawMessage(`{"incarnation":"` + fake + `","event_after":999}`)}
	arc := archiveWith(t, meta, nil)
	bad := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(bad, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("import failed")
	mods := &fakeModules{available: map[string]bool{"tasks": true}, importErr: map[string]error{"tasks": failure}}
	for _, target := range []string{bad, dir} {
		before := readLocalIdentity(t, s, "bot")
		_, err := Restore(bytes.NewReader(arc), s, target, RestoreOptions{Force: true, Modules: mods})
		var pathErr *os.PathError
		if target == bad && !errors.As(err, &pathErr) {
			t.Fatalf("expected unpack error, got %v", err)
		}
		if target == dir && !errors.Is(err, failure) {
			t.Fatalf("expected import error, got %v", err)
		}
		if got := readLocalIdentity(t, s, "bot"); got.id == before.id || got.id == fake || got.after != 1 {
			t.Fatalf("identity after %v = %+v, previous %+v", err, got, before)
		}
	}
}

func TestAgentReferenceForcedRestore(t *testing.T) {
	t.Parallel()
	src, dir := seed(t)
	modules := &fakeModules{
		export:    map[string]json.RawMessage{"demo": json.RawMessage(`{}`)},
		available: map[string]bool{"demo": true},
	}
	var archive bytes.Buffer
	if _, err := Build(&archive, src, dir, "bot", Options{Modules: modules}, clk); err != nil {
		t.Fatal(err)
	}
	s := storetest.Open(t)
	dst := t.TempDir()
	refs := store.NewAgentReferences(s)
	opts := RestoreOptions{References: refs, NewName: "clone", Modules: modules}
	restore := func() error {
		_, err := Restore(bytes.NewReader(archive.Bytes()), s, dst, opts)
		return err
	}
	path := filepath.Join(dst, "clone", "meta.txt")
	modules.onImport = func(_ string, req modproto.ImportRequest) {
		if req.Agent != "clone" || req.OldName != "bot" || !refs.Removing("clone") || refs.Removing("bot") {
			t.Error("restore must mark only the destination through import")
		}
		if b, err := os.ReadFile(path); err != nil || string(b) != "meta" {
			t.Errorf("unpack: %q, %v", b, err)
		}
	}
	if err := restore(); err != nil || refs.Removing("clone") {
		t.Fatalf("initial restore: %v", err)
	}
	if err := os.WriteFile(path, []byte("existing"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`INSERT INTO task_agent_goals(agent,current_task_key,last_delivery_at) VALUES ('clone','kept','')`); err != nil {
		t.Fatal(err)
	}
	before := readLocalIdentity(t, s, "clone")
	pairs := []modproto.AgentReference{{Name: "clone", Incarnation: before.id}}
	hold := modproto.AgentReferencePatch{Version: "0", Hold: pairs, Release: []modproto.AgentReference{}}
	v, err := refs.Patch(t.Context(), "owner", hold, nil)
	if err != nil {
		t.Fatal(err)
	}
	opts.Force = true
	modules.imports = nil
	if _, err := s.DB.Exec("DELETE FROM agents WHERE name='clone'"); err == nil || !strings.Contains(err.Error(), "FOREIGN KEY") {
		t.Fatalf("missing reference FK: %v", err)
	}
	if err := restore(); err == nil || !strings.Contains(err.Error(), "agent clone is referenced by module owner") || refs.Removing("clone") {
		t.Fatalf("referenced restore: %v", err)
	}
	assertGoalStateRow(t, s, "clone", "kept", "")
	if b, err := os.ReadFile(path); err != nil || string(b) != "existing" || len(modules.imports) != 0 || readLocalIdentity(t, s, "clone") != before {
		t.Fatalf("rejected restore changed files, modules or identity: %q,%v", b, err)
	}
	release := modproto.AgentReferencePatch{Version: v.Version, Hold: []modproto.AgentReference{}, Release: pairs}
	next, err := refs.Patch(t.Context(), "owner", release, nil)
	if err != nil {
		t.Fatal(err)
	}
	hold.Version = next.Version
	opts.BeginRestore = func(ctx context.Context, name string) (RestoreGuard, error) {
		if _, err := refs.Patch(ctx, "owner", hold, nil); !errors.Is(err, store.ErrAgentRemoving) {
			t.Errorf("hold during forced replacement of %s: %v", name, err)
		}
		return RestoreGuard{}, nil
	}
	if err := restore(); err != nil || refs.Removing("clone") || len(modules.imports) != 1 {
		t.Fatalf("replacement: %v", err)
	}
	if _, err := refs.Patch(t.Context(), "owner", hold, nil); !errors.Is(err, store.ErrAgentChanged) {
		t.Fatalf("hold captured before replacement: %v", err)
	}
	modules.importErr = map[string]error{"demo": errors.New("import failed")}
	if err := restore(); err == nil || !strings.Contains(err.Error(), "import failed") || refs.Removing("clone") {
		t.Fatalf("failed import: %v", err)
	}
}

func TestRestoreRunningIterationIncarnation(t *testing.T) {
	t.Parallel()
	for _, order := range []string{"restore first", "finish first"} {
		t.Run(order, func(t *testing.T) {
			t.Parallel()
			s, dir := seed(t)
			as := agent.NewStore(s)
			ag, err := as.Get("bot")
			if err != nil {
				t.Fatal(err)
			}
			if err := as.CreateIteration(agent.Iteration{ID: "bot-1", Agent: ag.Name, Trigger: "manual",
				Status: agent.IterationRunning, StartedAt: store.FormatTime(clk())}); err != nil {
				t.Fatal(err)
			}
			running, err := as.GetIteration(ag.Name, "bot-1")
			if err != nil {
				t.Fatal(err)
			}
			result := running
			result.Status, result.EndedAt = agent.IterationDone, store.FormatTime(clk().Add(time.Minute))
			var archive bytes.Buffer
			if _, err := Build(&archive, s, dir, ag.Name, Options{}, clk); err != nil {
				t.Fatal(err)
			}
			wakes := 0
			as.SetEventHook(func() { wakes++ })
			finish := func(want bool) {
				t.Helper()
				committed, err := as.FinalizeRunningIteration(result, agent.IterationEnd{FocusKey: "K", PreparedAt: clk()}, ag.ModuleView().Incarnation)
				if err != nil || committed != want {
					t.Errorf("finish committed = %v, %v, want %v", committed, err, want)
				}
			}
			want := 0
			if order == "finish first" {
				finish(true)
				want = 1
			}
			if _, err := Restore(&archive, s, dir, RestoreOptions{Force: true}); err != nil {
				t.Fatal(err)
			}
			id := readLocalIdentity(t, s, ag.Name)
			if id.id == "" || id.id == ag.ModuleView().Incarnation {
				t.Fatalf("restore did not assign a fresh identity: %+v", id)
			}
			checkRunning := func() {
				t.Helper()
				if got, err := as.GetIteration(ag.Name, running.ID); err != nil || !reflect.DeepEqual(got, running) {
					t.Fatalf("restored iteration = %+v, %v, want %+v", got, err, running)
				}
			}
			checkRunning()
			finish(false)
			var count int
			var last int64
			if err := s.DB.QueryRow(`SELECT count(*), coalesce(max(seq), 0) FROM module_events WHERE type=?`,
				modproto.EventIterationFinished).Scan(&count, &last); err != nil {
				t.Fatal(err)
			}
			if count != want || wakes != want || last > id.after {
				t.Errorf("events = %d, wakes = %d, last = %d, want %d before boundary %d", count, wakes, last, want, id.after)
			}
			checkRunning()
		})
	}
}
