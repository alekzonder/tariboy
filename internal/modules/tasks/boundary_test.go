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

// familyDirs are the packages of the Tasks family, relative to the module
// (the list of the design and of the task brief). A subdirectory of one of
// them belongs to the family too.
var familyDirs = []string{
	"internal/tasks",
	"internal/taskgoal",
	"internal/tasknotify",
	"internal/workflowrun",
	"internal/workflowfile",
	"internal/workflowimage",
	"internal/taskcli",
	"internal/modules/tasks",
}

// allowedForFamily are the repository packages modules may import: the
// allow-list of internal/modkit/importguard_test.go. Any package under
// internal/modules is allowed as well, as in that guard.
var allowedForFamily = map[string]bool{
	"internal/modproto":    true,
	"internal/modkit":      true,
	"internal/scriptproto": true,
	"internal/apischema":   true,
	"internal/migrate":     true,
	"internal/version":     true,
}

// coreTables are the tables of core that family code must not name: the list
// of the design. Other tables that core owns (plugins, secrets, chats, the
// module tables) are not in the design's list and are not counted.
var coreTables = []string{"mail", "agents", "groups", "iterations", "ai_requests", "daemon_config"}

// taskMigrationMarker selects the migrations that define the tables of Tasks:
// the files of internal/store/migrations with "task" in their name. The tables
// are read from them, so a new task table is counted without editing the test.
const taskMigrationMarker = "task"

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
	for _, f := range familyDirs {
		if rel == f || strings.HasPrefix(rel, f+"/") {
			return true
		}
	}
	return false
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
	cmd := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}}", "./cmd/tariboyd")
	cmd.Dir = root
	raw, err := cmd.Output()
	if err != nil {
		var stderr []byte
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = ee.Stderr
		}
		t.Fatalf("go list -deps ./cmd/tariboyd: %v\n%s", err, stderr)
	}
	var out []string
	for _, line := range strings.Fields(string(raw)) {
		if rel, ok := strings.CutPrefix(line, boundaryModulePath); ok {
			out = append(out, rel)
		}
	}
	return sortedUnique(out)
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
		if !strings.Contains(filepath.Base(f), taskMigrationMarker) {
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
// UPDATE or TABLE (so DELETE FROM, INSERT INTO, CREATE/ALTER/DROP TABLE count).
// Prose that merely mentions a table ("the agents stay") is not SQL and is not
// counted.
func tablesNamed(text string, tables []string) []string {
	if !sqlKeyword.MatchString(text) {
		return nil
	}
	quoted := make([]string, len(tables))
	for i, tb := range tables {
		quoted[i] = regexp.QuoteMeta(tb)
	}
	re := regexp.MustCompile(`(?i)\b(?:FROM|JOIN|INTO|UPDATE|TABLE)\s+(?:IF\s+(?:NOT\s+)?EXISTS\s+)?(` + strings.Join(quoted, "|") + `)\b`)
	seen := map[string]bool{}
	var out []string
	for _, m := range re.FindAllStringSubmatch(text, -1) {
		if name := strings.ToLower(m[1]); !seen[name] {
			seen[name] = true
			out = append(out, name)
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

// sqlTextOf returns the SQL source pieces of the package in dir: the string
// literals of its non-test Go files, and the *.sql files of its migrations
// directory with comments removed.
func sqlTextOf(t *testing.T, dir string) []string {
	t.Helper()
	fset := token.NewFileSet()
	var out []string
	for _, file := range goFiles(dir) {
		out = append(out, literalsOf(t, fset, file)...)
	}
	sqls, _ := filepath.Glob(filepath.Join(dir, "migrations", "*.sql"))
	for _, f := range sqls {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, sqlComment.ReplaceAllString(string(raw), ""))
	}
	return out
}

// sqlEntries returns the package/table pairs across the boundary: core tables
// named by family code, and task tables named by other packages of internal/.
// The daemon's own migrations (internal/store/migrations) define the task
// tables and are not scanned.
func sqlEntries(t *testing.T, root string) []string {
	t.Helper()
	tasks := taskTables(t, root)
	dirs := sourceDirs(t, root, "internal")
	// A package may keep SQL in a migrations directory next to Go files; the
	// scan of sqlTextOf covers it. internal/store is the exception above.
	var out []string
	for _, pkg := range dirs {
		tables := tasks
		if isFamily(pkg) {
			tables = coreTables
		}
		for _, piece := range sqlTextOfPackage(t, root, pkg) {
			for _, tb := range tablesNamed(piece, tables) {
				out = append(out, pkg+" : "+tb)
			}
		}
	}
	return sortedUnique(out)
}

func sqlTextOfPackage(t *testing.T, root, pkg string) []string {
	t.Helper()
	dir := filepath.Join(root, filepath.FromSlash(pkg))
	if pkg == "internal/store" {
		// Go files only: the migrations directory defines the task tables.
		fset := token.NewFileSet()
		var out []string
		for _, file := range goFiles(dir) {
			out = append(out, literalsOf(t, fset, file)...)
		}
		return out
	}
	return sqlTextOf(t, dir)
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
	dir := t.TempDir()
	src := "package x\n\nimport (\n\t_ \"fmt\"\n\t_ \"" + boundaryModulePath + "internal/tasks\"\n)\n\n" +
		"const q = `SELECT id FROM tasks WHERE x = 1` + \" JOIN mail\"\nconst prose = \"the tasks are done\"\n"
	if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := repoImports(t, dir); !slices.Equal(got, []string{"internal/tasks"}) {
		t.Fatalf("repoImports = %v", got)
	}
	var named []string
	for _, piece := range sqlTextOf(t, dir) {
		named = append(named, tablesNamed(piece, []string{"tasks", "mail", "task_events"})...)
	}
	if want := []string{"tasks", "mail"}; !slices.Equal(named, want) {
		t.Fatalf("tables named = %v, want %v", named, want)
	}
	live := map[string]bool{}
	applyTableChanges(live, "CREATE TABLE tasks (a);CREATE TABLE tasks_new (a);DROP TABLE tasks;ALTER TABLE tasks_new RENAME TO tasks;CREATE TABLE gone (a);DROP TABLE gone;")
	if len(live) != 1 || !live["tasks"] {
		t.Fatalf("live tables = %v, want only tasks", live)
	}
}
