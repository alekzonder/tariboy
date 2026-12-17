package modkit

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const modulePath = "github.com/alekzonder/tariboy/"

// allowedInternal are the repository packages a module (and modkit) may import.
var allowedInternal = map[string]bool{
	"sdk/protocol":           true,
	"sdk/modkit":             true,
	"internal/scriptproto":   true,
	"internal/storeproto":    true,
	"internal/taskproto":     true,
	"internal/telegramproto": true,
	"sdk/apischema":          true,
	"sdk/migrate":            true,
	"internal/version":       true,

	"internal/workflowproto/workflowfile":    true,
	"internal/workflowproto/workflowarchive": true,
}

// allowedThirdParty are the modules of go.mod a module may import.
var allowedThirdParty = []string{
	"modernc.org/sqlite",
	"github.com/coder/websocket",
}

// checkImports returns the forbidden imports of the non-test Go files below
// subtree in the repository, as "file imports path".
func checkImports(t *testing.T, repo, subtree string) []string {
	t.Helper()
	var bad []string
	fset := token.NewFileSet()
	err := fs.WalkDir(os.DirFS(repo), subtree, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return err
		}
		f, err := parser.ParseFile(fset, filepath.Join(repo, p), nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		dir := moduleDir(p)
		for _, imp := range f.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if !importAllowedIn(dir, path) {
				bad = append(bad, p+" imports "+path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return bad
}

// moduleDir returns the module containing a repository-relative file.
func moduleDir(file string) string {
	rel, ok := strings.CutPrefix(file, "internal/modules/")
	if !ok {
		return ""
	}
	dir, _, ok := strings.Cut(rel, "/")
	if !ok {
		return "" // directly in internal/modules
	}
	return dir
}

// Each module keeps its implementation private.
func importAllowedIn(dir, path string) bool {
	switch path {
	case modulePath + "internal/groupproto":
		return dir == "groups"
	case modulePath + "internal/schedulerproto", modulePath + "internal/recurrence":
		return dir == "scheduler"
	case modulePath + "internal/composefile", modulePath + "internal/teamportable", modulePath + "internal/imageref", "gopkg.in/yaml.v3":
		return dir == "compose"
	}
	if path == modulePath+"internal/stores" || path == modulePath+"internal/imageportable" {
		return dir == "stores"
	}
	if rel, ok := strings.CutPrefix(path, modulePath+"internal/modules/"); ok {
		owner, _, _ := strings.Cut(rel, "/")
		return dir != "" && dir == owner
	}
	return importAllowed(path)
}

func importAllowed(path string) bool {
	if rest, ok := strings.CutPrefix(path, modulePath); ok {
		return allowedInternal[rest]
	}
	first, _, _ := strings.Cut(path, "/")
	if !strings.Contains(first, ".") {
		return true // standard library
	}
	for _, a := range allowedThirdParty {
		if path == a || strings.HasPrefix(path, a+"/") {
			return true
		}
	}
	return false
}

func TestModuleImportsStayInTheAllowList(t *testing.T) {
	t.Parallel()
	for _, subtree := range []string{"sdk/modkit", "internal/modules"} {
		for _, b := range checkImports(t, "../..", subtree) {
			t.Error(b)
		}
	}
}

func TestImportGuardRejectsForbiddenImports(t *testing.T) {
	t.Parallel()
	for path, want := range map[string]bool{
		modulePath + "internal/workflowproto/workflowfile":        true,
		modulePath + "internal/workflowproto/workflowfile/sub":    false,
		modulePath + "internal/workflowfile":                      false,
		modulePath + "internal/workflowproto/workflowarchive":     true,
		modulePath + "internal/workflowproto/workflowarchive/sub": false,
		modulePath + "internal/workflowimage":                     false,

		"fmt":                                   true,
		"net/http":                              true,
		modulePath + "sdk/protocol":             true,
		modulePath + "sdk/modkit":               true,
		modulePath + "internal/taskproto":       true,
		modulePath + "internal/modules/foo":     false,
		modulePath + "internal/core/store":      false,
		modulePath + "internal/core/modulehost": false,
		modulePath + "internal/core/api":        false,
		modulePath + "internal/core/loop":       false,
		modulePath + "internal/core/daemon":     false,
		modulePath + "internal/core/commands":   false,
		modulePath + "internal/core/registry":   false,
		modulePath + "internal/core/dispatch":   false,
		"modernc.org/sqlite":                    true,
		"github.com/coder/websocket":            true,
		modulePath + "internal/tasks":           false,
		"github.com/invopop/jsonschema":         false,
		"github.com/spf13/cobra":                false,
		"golang.org/x/sys/unix":                 false,
		modulePath + "sdk/modkitx":              false,
		modulePath + "internal/modules":         false,
		modulePath + "tbox":                     false,
		modulePath + "internal/scriptproto/x":   false,
	} {
		if got := importAllowed(path); got != want {
			t.Errorf("importAllowed(%q) = %v, want %v", path, got, want)
		}
	}
	dir := t.TempDir()
	src := "package x\n\nimport _ \"" + modulePath + "internal/core/store\"\n"
	if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	if bad := checkImports(t, dir, "."); len(bad) != 1 {
		t.Fatalf("checkImports = %v, want one violation", bad)
	}
}

func TestImportGuardTasksBoundary(t *testing.T) {
	t.Parallel()
	for file, want := range map[string]string{
		"internal/modules/tasks/module.go":      "tasks",
		"internal/modules/tasks/tasks/sub/x.go": "tasks",
		"internal/modules/scripts/commands.go":  "scripts",
		"internal/modules/scripts/sub/x.go":     "scripts",
		"internal/modules/x.go":                 "",
		"sdk/modkit/module.go":                  "",
	} {
		if got := moduleDir(file); got != want {
			t.Errorf("moduleDir(%q) = %q, want %q", file, got, want)
		}
	}
	const tasks = modulePath + "internal/modules/tasks"
	for _, c := range []struct {
		dir, path string
		want      bool
	}{
		{"modules/tasks", modulePath + "internal/tasks", false},
		{"modules/compose", modulePath + "internal/composefile", true},
		{"modules/compose", modulePath + "internal/teamportable", true},
		{"modules/compose", modulePath + "internal/compose", false},
		{"modules/tasks", modulePath + "internal/modules/compose", false},
		{"modules/scheduler", modulePath + "internal/schedulerproto", true},
		{"modules/groups", modulePath + "internal/groupproto", true},
		{"modules/tasks", modulePath + "internal/groupproto", false},
		{"modules/tasks", modulePath + "internal/modules/groups", false},
		{"modules/scheduler", modulePath + "internal/recurrence", true},
		{"modules/tasks", modulePath + "internal/recurrence", false},
		{"modules/tasks", modulePath + "internal/schedulerproto", false},
		{"modules/tasks", modulePath + "internal/modules/scheduler", false},
		{"modules/tasks", modulePath + "internal/modules/scheduler/sub", false},
		{"modules/tasks", modulePath + "internal/tasks/x", false},
		{"modules/tasks", modulePath + "internal/taskcli", false},
		{"modules/tasks", modulePath + "internal/workflowimage", false},
		{"modules/tasks", modulePath + "internal/core/store", false},
		{"modules/tasks/tasks", "github.com/invopop/jsonschema", false},
		{"modules/tasks", modulePath + "sdk/modkit", true},
		{"modules/scripts", modulePath + "internal/tasks", false},
		{"modules/other", modulePath + "internal/tasks", false},
		{"modules/tasks/sub", modulePath + "internal/tasks", false},
		{"modules/tasksx", modulePath + "internal/tasks", false},
		{"modkit", modulePath + "internal/tasks", false},
		{"modules/scripts", tasks, false},
		{"modules/scripts", tasks + "/tasks", false},
		{"modules/scripts/sub", tasks, false},
		{"modules/scripts/internal/modules/tasks", tasks, false},
		{"modkit/internal/modules/tasks", tasks, false},
		{"modules/scripts/sub", tasks + "/tasks/sub", false},
		{"modkit", tasks, false},
		{"modkit", tasks + "/workflowimage", false},
		{"modules/tasksx", tasks, false},
		{"modules/tasks", tasks + "/tasks", true},
		{"modules/tasks/taskcli", tasks, true},
		{"modules/tasks/tasks/sub", tasks + "/workflowimage", true},
		{"modules/scripts", tasks + "x", false},
		{"modules/tasks", modulePath + "internal/modules/scripts", false},
		{"modules/tasks", modulePath + "internal/modules/assessments/sub", false},
		{"modules/new/sub", modulePath + "internal/modules/new", true},
		{"modules/new", modulePath + "internal/modules/other/sub", false},
		{"modkit", modulePath + "internal/modules/new", false},
	} {
		root := filepath.Join(t.TempDir(), "internal", "modules", "tasks", "checkout")
		dir := filepath.Join(root, "internal", filepath.FromSlash(c.dir))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		src := "package x\n\nimport _ " + strconv.Quote(c.path) + "\n"
		if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		if bad := checkImports(t, root, "."); (len(bad) == 0) != c.want {
			t.Errorf("%s imports %s: allowed = %v, want %v", c.dir, c.path, len(bad) == 0, c.want)
		}
	}
}

func TestImportGuardStoresBoundary(t *testing.T) {
	t.Parallel()
	for _, file := range []string{
		"internal/modules/stores/sources.go",
		"internal/modules/stores/sub/x.go",
		"internal/modules/storesx/x.go",
		"internal/imageportable/service.go",
		"internal/modules/scripts/internal/modules/stores/x.go",
		"internal/modules/tasks/module.go",
		"sdk/modkit/module.go",
	} {
		own := strings.HasPrefix(file, "internal/modules/stores/")
		for path, want := range map[string]bool{
			"internal/storeproto":         true,
			"internal/storeproto/sub":     false,
			"internal/storeprotox":        false,
			"internal/stores":             own,
			"internal/stores/sub":         false,
			"internal/storesx":            false,
			"internal/imageportable":      own,
			"internal/imageportable/sub":  false,
			"internal/imageportablex":     false,
			"internal/core/imageartifact": false,
			"internal/core/store":         false,
			"internal/modules/stores":     own,
			"internal/modules/stores/sub": own,
			"internal/modules/storesx":    moduleDir(file) == "storesx",
		} {
			if got := importAllowedIn(moduleDir(file), modulePath+path); got != want {
				t.Errorf("%s imports %s: allowed = %v, want %v", file, path, got, want)
			}
		}
	}
}
