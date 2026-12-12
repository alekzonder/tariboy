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

// allowedThirdParty are the modules of go.mod a module may import.
var allowedThirdParty = []string{
	"modernc.org/sqlite",
	"github.com/coder/websocket",
}

// checkImports returns the forbidden imports of the non-test Go files below
// root, as "file imports path".
func checkImports(t *testing.T, root string) []string {
	t.Helper()
	var bad []string
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return err
		}
		f, err := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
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

// moduleDir returns the module containing file, including its subpackages.
func moduleDir(file string) string {
	abs, err := filepath.Abs(file)
	if err != nil {
		return ""
	}
	_, rel, ok := strings.Cut(filepath.ToSlash(abs), "/internal/modules/")
	if !ok {
		return ""
	}
	dir, _, ok := strings.Cut(rel, "/")
	if !ok {
		return "" // directly in internal/modules
	}
	return dir
}

// Only Tasks itself may import Tasks packages from module or SDK code.
func importAllowedIn(dir, path string) bool {
	const tasks = modulePath + "internal/modules/tasks"
	if path == tasks || strings.HasPrefix(path, tasks+"/") {
		return dir == "tasks"
	}
	return importAllowed(path)
}

func importAllowed(path string) bool {
	if rest, ok := strings.CutPrefix(path, modulePath); ok {
		return allowedInternal[rest] || strings.HasPrefix(rest, "internal/modules/")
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
	for _, root := range []string{".", filepath.Join("..", "modules")} {
		if _, err := os.Stat(root); os.IsNotExist(err) {
			continue // internal/modules does not exist yet
		}
		for _, b := range checkImports(t, root) {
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

		"fmt":                                 true,
		"net/http":                            true,
		modulePath + "internal/modproto":      true,
		modulePath + "internal/modkit":        true,
		modulePath + "internal/taskproto":     true,
		modulePath + "internal/modules/foo":   true,
		modulePath + "internal/store":         false,
		modulePath + "internal/plugins":       false,
		modulePath + "internal/api":           false,
		modulePath + "internal/loop":          false,
		modulePath + "internal/daemon":        false,
		modulePath + "internal/commands":      false,
		modulePath + "internal/registry":      false,
		"modernc.org/sqlite":                  true,
		"github.com/coder/websocket":          true,
		modulePath + "internal/tasks":         false,
		"github.com/invopop/jsonschema":       false,
		"github.com/spf13/cobra":              false,
		"golang.org/x/sys/unix":               false,
		modulePath + "internal/modkitx":       false,
		modulePath + "internal/modules":       false,
		modulePath + "tbox":                   false,
		modulePath + "internal/scriptproto/x": false,
	} {
		if got := importAllowed(path); got != want {
			t.Errorf("importAllowed(%q) = %v, want %v", path, got, want)
		}
	}
	dir := t.TempDir()
	src := "package x\n\nimport _ \"" + modulePath + "internal/store\"\n"
	if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	if bad := checkImports(t, dir); len(bad) != 1 {
		t.Fatalf("checkImports = %v, want one violation", bad)
	}
}

func TestImportGuardTasksBoundary(t *testing.T) {
	t.Parallel()
	for file, want := range map[string]string{
		"/r/internal/modules/tasks/module.go":      "tasks",
		"/r/internal/modules/tasks/tasks/sub/x.go": "tasks",
		"/r/internal/modules/scripts/commands.go":  "scripts",
		"/r/internal/modules/scripts/sub/x.go":     "scripts",
		"/r/internal/modules/x.go":                 "",
		"/r/internal/modkit/module.go":             "",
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
		{"modules/tasks", modulePath + "internal/tasks/x", false},
		{"modules/tasks", modulePath + "internal/taskcli", false},
		{"modules/tasks", modulePath + "internal/workflowimage", false},
		{"modules/tasks", modulePath + "internal/store", false},
		{"modules/tasks/tasks", "github.com/invopop/jsonschema", false},
		{"modules/tasks", modulePath + "internal/modkit", true},
		{"modules/scripts", modulePath + "internal/tasks", false},
		{"modules/other", modulePath + "internal/tasks", false},
		{"modules/tasks/sub", modulePath + "internal/tasks", false},
		{"modules/tasksx", modulePath + "internal/tasks", false},
		{"modkit", modulePath + "internal/tasks", false},
		{"modules/scripts", tasks, false},
		{"modules/scripts", tasks + "/tasks", false},
		{"modules/scripts/sub", tasks, false},
		{"modules/scripts/sub", tasks + "/tasks/sub", false},
		{"modkit", tasks, false},
		{"modkit", tasks + "/workflowimage", false},
		{"modules/tasksx", tasks, false},
		{"modules/tasks", tasks + "/tasks", true},
		{"modules/tasks/taskcli", tasks, true},
		{"modules/tasks/tasks/sub", tasks + "/workflowimage", true},
		{"modules/scripts", tasks + "x", true},
		{"modules/tasks", modulePath + "internal/modules/scripts", true},
	} {
		root := t.TempDir()
		dir := filepath.Join(root, "internal", filepath.FromSlash(c.dir))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		src := "package x\n\nimport _ " + strconv.Quote(c.path) + "\n"
		if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		if bad := checkImports(t, root); (len(bad) == 0) != c.want {
			t.Errorf("%s imports %s: allowed = %v, want %v", c.dir, c.path, len(bad) == 0, c.want)
		}
	}
}
