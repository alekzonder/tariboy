package tasksmodule

// The three progress tests of the Tasks boundary (design:
// docs/superpowers/specs/2026-12-08-tasks-module-design.md, "Как измеряется
// прогресс"). Each test computes the crossings between the Tasks family and
// core from the source tree and compares them with the committed list in
// testdata/boundary.json. A crossing that is not listed fails ("new
// crossing"); a listed crossing that no longer exists fails too ("stale
// entry"). So a list can only shrink and always tells the truth. The lists
// reach zero when the module becomes its own process.
//
// What the scans cannot see, so that nobody reads an empty list as proof of
// absence: imports are read from the non-test Go files only; SQL is found in
// string literals and migration *.sql files, so a table name built by
// concatenation or fmt.Sprintf ("FROM " + name), SQL assembled at run time,
// SQL read from an embedded file that is not a migration, and a table reached
// through a view, a trigger or a foreign key are invisible. A table name is
// found after FROM (also in a comma list), JOIN, INTO, UPDATE, TABLE and
// REFERENCES, bare, quoted ("x", `x`, [x]) or with a schema prefix. The sql
// list holds one entry per file and table, so a new file that names a table
// is a new crossing even in a package that already has one.
//
// To record a shrunk state after removing crossings, run
//
//	go test ./internal/modules/tasks -run 'Family|CoreImports|SQLAcross' -update-boundary
//
// which rewrites boundary.json and refuses to add an entry. Adding a crossing
// is a deliberate act that needs an explanation in the pull request: add
// -grow-boundary to the same command.

import (
	"bytes"
	"encoding/json"
	"flag"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
)

var (
	updateBoundary = flag.Bool("update-boundary", false, "rewrite testdata/boundary.json from the source tree; refuses to add entries without -grow-boundary")
	growBoundary   = flag.Bool("grow-boundary", false, "with -update-boundary, allow new entries (a deliberate act that needs an explanation in the pull request)")
)

const boundaryModulePath = "github.com/alekzonder/tariboy/"

const tasksDir = "internal/modules/tasks"

// allowedForFamily are the repository packages modules may import: the
// allow-list of internal/modkit/importguard_test.go. Any package under
// internal/modules is allowed as well, as in that guard.
var allowedForFamily = map[string]bool{
	"internal/modproto":    true,
	"internal/modkit":      true,
	"internal/scriptproto": true,
	"internal/taskproto":   true,
	"internal/apischema":   true,
	"internal/migrate":     true,
	"internal/version":     true,

	"internal/workflowproto/workflowfile":    true,
	"internal/workflowproto/workflowarchive": true,
}

// coreTables are the tables of core that family code must not name. This is
// the design's list plus the core metadata for agent lifetimes and references.
var coreTables = []string{
	"mail", "agents", "agent_identities", "groups", "iterations", "ai_requests", "daemon_config",
	"module_agent_references", "module_agent_reference_versions",
}

// taskMigrationMarker selects the migrations that define the tables of Tasks:
// the files of internal/store/migrations with "task" in their name. The tables
// are read from them, so a new task table is counted without editing the test.
// A task-family table created by a migration whose name lacks "task" is not
// found: add that file's base name to extraTaskMigrations below.
const taskMigrationMarker = "task"

// extraTaskMigrations are base names of migrations without the marker that
// still create or change a table of Tasks. Empty today.
var extraTaskMigrations = []string{}

// knownTaskTables must always be in the computed set, so that a renamed
// migration or table cannot silently shrink the set the SQL scan uses.
var knownTaskTables = []string{"tasks", "task_queues", "task_events"}

type boundaryLists struct {
	FamilyImports []string `json:"family_imports"`
	CoreImports   []string `json:"core_imports"`
	SQL           []string `json:"sql"`
}

func (b *boundaryLists) list(key string) *[]string {
	switch key {
	case "family_imports":
		return &b.FamilyImports
	case "core_imports":
		return &b.CoreImports
	case "sql":
		return &b.SQL
	}
	panic("unknown boundary list " + key)
}

var boundaryFileMu sync.Mutex

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above the test directory")
		}
		dir = parent
	}
}

func isFamily(rel string) bool {
	return rel == tasksDir || strings.HasPrefix(rel, tasksDir+"/")
}

func readBoundary(t *testing.T) boundaryLists {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "boundary.json"))
	if err != nil {
		t.Fatal(err)
	}
	var b boundaryLists
	if err := json.Unmarshal(raw, &b); err != nil {
		t.Fatalf("testdata/boundary.json: %v", err)
	}
	return b
}

// diffLists returns the entries of got that are not in want and the entries
// of want that are not in got.
func diffLists(got, want []string) (added, stale []string) {
	for _, g := range got {
		if !slices.Contains(want, g) {
			added = append(added, g)
		}
	}
	for _, w := range want {
		if !slices.Contains(got, w) {
			stale = append(stale, w)
		}
	}
	return added, stale
}

func boundaryProblems(got, want []string) []string {
	added, stale := diffLists(got, want)
	var out []string
	for _, a := range added {
		out = append(out, "new crossing: "+a)
	}
	for _, s := range stale {
		out = append(out, "stale entry: "+s+" — remove it from boundary.json")
	}
	return out
}

// checkBoundary compares got with the committed list key, or rewrites that
// list when -update-boundary is set.
func checkBoundary(t *testing.T, key string, got []string) {
	t.Helper()
	if *updateBoundary {
		updateBoundaryList(t, key, got)
		return
	}
	b := readBoundary(t)
	for _, p := range boundaryProblems(got, *b.list(key)) {
		t.Error(p)
	}
}

func updateBoundaryList(t *testing.T, key string, got []string) {
	t.Helper()
	boundaryFileMu.Lock()
	defer boundaryFileMu.Unlock()
	b := readBoundary(t)
	cur := b.list(key)
	if added, _ := diffLists(got, *cur); len(added) > 0 && !*growBoundary {
		t.Fatalf("refusing to add %d entries to %s without -grow-boundary (growing the list needs an explanation in the pull request): %v", len(added), key, added)
	}
	*cur = got
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false) // keep "->" readable
	enc.SetIndent("", "  ")
	if err := enc.Encode(b); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("testdata", "boundary.json"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// sortedUnique returns a sorted copy without duplicates; never nil, so the
// JSON file holds [] and not null.
func sortedUnique(in []string) []string {
	out := slices.Clone(in)
	sort.Strings(out)
	out = slices.Compact(out)
	if out == nil {
		out = []string{}
	}
	return out
}

// goFiles returns the non-test Go files directly in dir.
func goFiles(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		n := e.Name()
		if !e.IsDir() && strings.HasSuffix(n, ".go") && !strings.HasSuffix(n, "_test.go") {
			out = append(out, filepath.Join(dir, n))
		}
	}
	return out
}

// repoImports returns the repository packages (relative to the module) that
// the non-test files of the package in dir import.
func repoImports(t *testing.T, dir string) []string {
	t.Helper()
	fset := token.NewFileSet()
	var out []string
	for _, file := range goFiles(dir) {
		f, err := parser.ParseFile(fset, file, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if rel, ok := strings.CutPrefix(p, boundaryModulePath); ok {
				out = append(out, rel)
			}
		}
	}
	return sortedUnique(out)
}

// sourceDirs returns every directory below root/sub that holds non-test Go
// files or a migrations directory with SQL, relative to root.
func sourceDirs(t *testing.T, root, sub string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(filepath.Join(root, sub), func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		if d.Name() == "testdata" || d.Name() == "node_modules" {
			return filepath.SkipDir
		}
		if len(goFiles(p)) > 0 {
			rel, _ := filepath.Rel(root, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func familyImportEntries(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	for _, pkg := range sourceDirs(t, root, "internal") {
		if !isFamily(pkg) {
			continue
		}
		for _, imp := range repoImports(t, filepath.Join(root, filepath.FromSlash(pkg))) {
			if isFamily(imp) || allowedForFamily[imp] || strings.HasPrefix(imp, "internal/modules/") {
				continue
			}
			out = append(out, pkg+" -> "+imp)
		}
	}
	return sortedUnique(out)
}

// reachablePackages returns the repository packages (relative) that
// cmd/tariboyd depends on, itself included.
func reachablePackages(t *testing.T, root string) []string {
	t.Helper()
	out := productionDeps(t, root, "cmd/tariboyd")
	if !slices.Contains(out, "internal/daemon") {
		t.Fatalf("go list -deps ./cmd/tariboyd found %d repository packages but missed internal/daemon", len(out))
	}
	return out
}

func productionDeps(t *testing.T, root, pkg string) []string {
	t.Helper()
	cmd := exec.Command(goBinary(), "list", "-deps", "-f", "{{.ImportPath}}", "./"+pkg)
	cmd.Dir = root
	raw, err := cmd.Output()
	if err != nil {
		var stderr []byte
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = ee.Stderr
		}
		t.Fatalf("go list -deps ./%s: %v\n%s", pkg, err, stderr)
	}
	var out []string
	for _, line := range strings.Fields(string(raw)) {
		if rel, ok := strings.CutPrefix(line, boundaryModulePath); ok {
			out = append(out, rel)
		}
	}
	if !slices.Contains(out, pkg) {
		t.Fatalf("go list -deps ./%s missed the requested package", pkg)
	}
	return sortedUnique(out)
}

func forbiddenContractDependency(dep string) bool {
	return isFamily(dep) || coreDependency(dep)
}

func coreDependency(dep string) bool {
	for _, dir := range []string{
		"internal/daemon", "internal/commands", "internal/registry", "internal/store",
		"internal/cli", "internal/client", "internal/gateway", "internal/paths",
	} {
		if dep == dir || strings.HasPrefix(dep, dir+"/") {
			return true
		}
	}
	return false
}

func TestTasksFamilyProductionDependencies(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	for _, pkg := range sourceDirs(t, root, tasksDir) {
		for _, dep := range productionDeps(t, root, pkg) {
			if coreDependency(dep) {
				t.Errorf("%s depends on %s", pkg, dep)
			}
		}
	}
}

func TestContractDependencies(t *testing.T) {
	t.Parallel()
	for _, dep := range []string{"internal/modules/tasks", "internal/modules/tasks/tasks", "internal/modules/tasks/tasks/sub", "internal/store"} {
		if !forbiddenContractDependency(dep) {
			t.Errorf("guard missed synthetic dependency %s", dep)
		}
	}
	root := repoRoot(t)
	for _, dep := range productionDeps(t, root, "internal/compose") {
		if isFamily(dep) {
			t.Errorf("internal/compose depends on %s", dep)
		}
	}
	for _, pkg := range []string{"internal/taskproto", "internal/workflowproto/workflowfile", "internal/workflowproto/workflowarchive"} {
		for _, dep := range productionDeps(t, root, pkg) {
			if forbiddenContractDependency(dep) {
				t.Errorf("%s depends on %s", pkg, dep)
			}
		}
	}
}

// goBinary returns the go tool of the GOROOT that "go test" exports (the
// toolchain that runs the test; runtime.GOROOT is deprecated), and falls
// back to the one on PATH.
func goBinary() string {
	if root := os.Getenv("GOROOT"); root != "" && fileExists(filepath.Join(root, "bin", "go")) {
		return filepath.Join(root, "bin", "go")
	}
	return "go"
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func coreImportEntries(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	for _, pkg := range reachablePackages(t, root) {
		if isFamily(pkg) {
			continue
		}
		for _, imp := range repoImports(t, filepath.Join(root, filepath.FromSlash(pkg))) {
			if isFamily(imp) {
				out = append(out, pkg+" -> "+imp)
			}
		}
	}
	return sortedUnique(out)
}

var (
	sqlKeyword  = regexp.MustCompile(`(?i)\b(SELECT|INSERT|UPDATE|DELETE|FROM|JOIN|CREATE|ALTER|DROP)\b`)
	tableChange = regexp.MustCompile(`(?i)(CREATE\s+TABLE(?:\s+IF\s+NOT\s+EXISTS)?|DROP\s+TABLE(?:\s+IF\s+EXISTS)?|RENAME\s+TO)\s+(\w+)`)
	sqlComment  = regexp.MustCompile(`(?m)--.*$`)
	// fromClause captures what follows a FROM up to a semicolon or a
	// parenthesis; fromEnd cuts it at the first keyword that ends the list.
	fromClause = regexp.MustCompile(`(?is)\bFROM\s+([^;()]*)`)
	fromEnd    = regexp.MustCompile(`(?i)\b(?:WHERE|GROUP|ORDER|LIMIT|HAVING|UNION|JOIN|ON|SET|VALUES)\b`)
)

// taskTables returns the tables that exist after the task migrations ran, in
// file order: a table created and not dropped, plus the target of a rename
// (migration 0025 rebuilds "tasks" through "tasks_new").
func taskTables(t *testing.T, root string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(root, "internal", "store", "migrations", "*.sql"))
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(files)
	live := map[string]bool{}
	for _, f := range files {
		base := filepath.Base(f)
		if !strings.Contains(base, taskMigrationMarker) && !slices.Contains(extraTaskMigrations, base) {
			continue
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		applyTableChanges(live, sqlComment.ReplaceAllString(string(raw), ""))
	}
	var out []string
	for name := range live {
		out = append(out, name)
	}
	sort.Strings(out)
	if len(out) == 0 {
		t.Fatal("no task tables found in internal/store/migrations")
	}
	for _, known := range knownTaskTables {
		if !slices.Contains(out, known) {
			t.Fatalf("task table %q is missing from the tables computed from internal/store/migrations (%v): a migration or table was renamed, or taskMigrationMarker no longer selects it", known, out)
		}
	}
	return out
}

// applyTableChanges applies the CREATE TABLE, DROP TABLE and RENAME TO
// statements of sql to the set of live tables. Scratch tables named *_new are
// not counted when created; a rename makes its target live.
func applyTableChanges(live map[string]bool, sql string) {
	for _, m := range tableChange.FindAllStringSubmatch(sql, -1) {
		verb, name := strings.ToUpper(m[1]), strings.ToLower(m[2])
		switch {
		case strings.HasPrefix(verb, "DROP"):
			delete(live, name)
		case strings.HasPrefix(verb, "RENAME"):
			live[name] = true
		case !strings.HasSuffix(name, "_new"):
			live[name] = true
		}
	}
}

// tablesNamed returns the tables that text names after FROM, JOIN, INTO,
// UPDATE, TABLE or REFERENCES (so DELETE FROM, INSERT INTO, CREATE/ALTER/DROP
// TABLE and a foreign key count), bare, quoted or behind a schema prefix, and
// the later items of a comma list after FROM. Prose that merely mentions a
// table ("the agents stay") is not SQL and is not counted.
func tablesNamed(text string, tables []string) []string {
	if !sqlKeyword.MatchString(text) {
		return nil
	}
	quoted := make([]string, len(tables))
	for i, tb := range tables {
		quoted[i] = regexp.QuoteMeta(tb)
	}
	// A table reference: optional quote, optional schema prefix, the name.
	ref := "[\"`\\[]?(?:\\w+[\"`\\]]?\\.[\"`\\[]?)?(" + strings.Join(quoted, "|") + ")\\b"
	re := regexp.MustCompile(`(?i)\b(?:FROM|JOIN|INTO|UPDATE|TABLE|REFERENCES)\s+(?:IF\s+(?:NOT\s+)?EXISTS\s+)?` + ref)
	item := regexp.MustCompile(`(?i)^\s*` + ref)
	seen := map[string]bool{}
	var out []string
	add := func(name string) {
		if name = strings.ToLower(name); !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	for _, m := range re.FindAllStringSubmatch(text, -1) {
		add(m[1])
	}
	for _, m := range fromClause.FindAllStringSubmatch(text, -1) {
		items := strings.Split(fromEnd.Split(m[1], 2)[0], ",")
		for _, it := range items[1:] {
			if mm := item.FindStringSubmatch(it); mm != nil {
				add(mm[1])
			}
		}
	}
	return out
}

// literalsOf returns the string literals of one Go file, each piece of a
// concatenation on its own.
func literalsOf(t *testing.T, fset *token.FileSet, file string) []string {
	t.Helper()
	f, err := parser.ParseFile(fset, file, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	ast.Inspect(f, func(n ast.Node) bool {
		if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
			if s, err := strconv.Unquote(lit.Value); err == nil {
				out = append(out, s)
			}
		}
		return true
	})
	return out
}

// sqlPiece is one piece of SQL source and the file it comes from.
type sqlPiece struct{ file, text string }

// sqlTextOf returns the SQL source pieces of the package in dir: the string
// literals of its non-test Go files, and, when migrations is set, the *.sql
// files of its migrations directory with comments removed.
func sqlTextOf(t *testing.T, dir string, migrations bool) []sqlPiece {
	t.Helper()
	fset := token.NewFileSet()
	var out []sqlPiece
	for _, file := range goFiles(dir) {
		for _, lit := range literalsOf(t, fset, file) {
			out = append(out, sqlPiece{file, lit})
		}
	}
	if !migrations {
		return out
	}
	sqls, _ := filepath.Glob(filepath.Join(dir, "migrations", "*.sql"))
	for _, f := range sqls {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, sqlPiece{f, sqlComment.ReplaceAllString(string(raw), "")})
	}
	return out
}

// sqlEntries returns the file/table pairs across the boundary (the file path
// is relative to the repository root): core tables named by family code, and
// task tables named by other packages of internal/. The daemon's own
// migrations (internal/store/migrations) define the task tables and are not
// scanned; the Go files of internal/store are.
func sqlEntries(t *testing.T, root string) []string {
	t.Helper()
	tasks := taskTables(t, root)
	var out []string
	for _, pkg := range sourceDirs(t, root, "internal") {
		tables := tasks
		if isFamily(pkg) {
			tables = coreTables
		}
		dir := filepath.Join(root, filepath.FromSlash(pkg))
		for _, piece := range sqlTextOf(t, dir, pkg != "internal/store") {
			rel, err := filepath.Rel(root, piece.file)
			if err != nil {
				t.Fatal(err)
			}
			for _, tb := range tablesNamed(piece.text, tables) {
				out = append(out, filepath.ToSlash(rel)+" : "+tb)
			}
		}
	}
	return sortedUnique(out)
}

func TestTasksFamilyImports(t *testing.T) {
	t.Parallel()
	checkBoundary(t, "family_imports", familyImportEntries(t, repoRoot(t)))
}

func TestCoreImportsOfTasksFamily(t *testing.T) {
	t.Parallel()
	checkBoundary(t, "core_imports", coreImportEntries(t, repoRoot(t)))
}

func TestSQLAcrossTheTasksBoundary(t *testing.T) {
	t.Parallel()
	checkBoundary(t, "sql", sqlEntries(t, repoRoot(t)))
}

func TestBoundaryDiffReportsBothDirections(t *testing.T) {
	t.Parallel()
	got := []string{"a -> b", "c -> d"}
	want := []string{"a -> b", "e -> f"}
	wantProblems := []string{
		"new crossing: c -> d",
		"stale entry: e -> f — remove it from boundary.json",
	}
	if problems := boundaryProblems(got, want); !slices.Equal(problems, wantProblems) {
		t.Fatalf("problems = %q, want %q", problems, wantProblems)
	}
	if p := boundaryProblems(got, got); len(p) != 0 {
		t.Fatalf("equal lists reported %q", p)
	}
}

func TestBoundaryScannersOnAFixture(t *testing.T) {
	t.Parallel()
	for pkg, want := range map[string]bool{
		"internal/modules/tasks":           true,
		"internal/modules/tasks/tasks":     true,
		"internal/modules/tasks/tasks/sub": true,
		"internal/modules/tasksx":          false,
		"internal/modules/tasksx/tasks":    false,
		"internal/tasks":                   false,
		"internal/taskcli":                 false,
		"internal/workflowimage":           false,
	} {
		if got := isFamily(pkg); got != want {
			t.Errorf("isFamily(%q) = %v, want %v", pkg, got, want)
		}
	}
	dir := t.TempDir()
	src := "package x\n\nimport (\n\t_ \"fmt\"\n\t_ \"" + boundaryModulePath + "internal/modules/tasks/tasks\"\n)\n\n" +
		"const q = `SELECT id FROM tasks WHERE x = 1` + \" JOIN mail\"\nconst prose = \"the tasks are done\"\n"
	if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := repoImports(t, dir); !slices.Equal(got, []string{"internal/modules/tasks/tasks"}) {
		t.Fatalf("repoImports = %v", got)
	}
	var named []string
	for _, piece := range sqlTextOf(t, dir, false) {
		named = append(named, tablesNamed(piece.text, []string{"tasks", "mail", "task_events"})...)
	}
	if want := []string{"tasks", "mail"}; !slices.Equal(named, want) {
		t.Fatalf("tables named = %v, want %v", named, want)
	}
	for _, c := range []struct{ name, sql, want string }{
		{"references", "CREATE TABLE x (a INTEGER REFERENCES agents(id))", "agents"},
		{"double quoted", `SELECT 1 FROM "agents"`, "agents"},
		{"backtick quoted", "SELECT 1 FROM `agents`", "agents"},
		{"bracket quoted", "SELECT 1 FROM [agents]", "agents"},
		{"schema prefix", "SELECT 1 FROM main.agents", "agents"},
		{"quoted schema prefix", `SELECT 1 FROM "main"."agents"`, "agents"},
		{"comma list", "SELECT 1 FROM tasks t, agents a WHERE a.id = t.id", "agents"},
		{"comma list with quote", `SELECT 1 FROM tasks t, "agents" a`, "agents"},
		{"comma list after join", "SELECT 1 FROM x JOIN y ON 1, agents", ""},
		{"prose", "select the agents from the list", ""},
	} {
		got := tablesNamed(c.sql, []string{"agents"})
		var want []string
		if c.want != "" {
			want = []string{c.want}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: tablesNamed(%q) = %v, want %v", c.name, c.sql, got, want)
		}
	}
	live := map[string]bool{}
	applyTableChanges(live, "CREATE TABLE tasks (a);CREATE TABLE tasks_new (a);DROP TABLE tasks;ALTER TABLE tasks_new RENAME TO tasks;CREATE TABLE gone (a);DROP TABLE gone;")
	if len(live) != 1 || !live["tasks"] {
		t.Fatalf("live tables = %v, want only tasks", live)
	}
}
