package modkit

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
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

// dirExceptions are the further repository packages the files of one
// directory under internal/modules (not its subdirectories) may import.
//
// Transitional: the tasks module runs inside the daemon in stage 2 and is
// handed the live task service; the list only shrinks and goes away when the
// module becomes a process (stage 2, PR 7).
var dirExceptions = map[string][]string{
	"tasks": {"internal/tasks"},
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

// moduleDir returns the directory directly below internal/modules that holds
// file, or "" for a file outside such a directory: a file directly in
// internal/modules or in a subdirectory of a module directory has no
// directory exception.
func moduleDir(file string) string {
	abs, err := filepath.Abs(file)
	if err != nil {
		return ""
	}
	const marker = "/internal/modules/"
	slashed := filepath.ToSlash(abs)
	i := strings.LastIndex(slashed, marker)
	if i < 0 {
		return ""
	}
	dir, rest, ok := strings.Cut(slashed[i+len(marker):], "/")
	if !ok || strings.Contains(rest, "/") {
		return "" // directly in internal/modules, or below a module directory
	}
	return dir
}

// importAllowedIn reports whether a file of the module directory dir (see
// moduleDir) may import path: the common allow-list or one of the
// directory's exceptions. A module directory that has exceptions may be
// imported from itself only, so no other module reaches the excepted
// packages through it.
func importAllowedIn(dir, path string) bool {
	rest, internal := strings.CutPrefix(path, modulePath)
	if internal && slices.Contains(dirExceptions[dir], rest) {
		return true
	}
	if internal {
		if target, ok := strings.CutPrefix(rest, "internal/modules/"); ok {
			target, _, _ = strings.Cut(target, "/")
			if _, excepted := dirExceptions[target]; excepted && target != dir {
				return false
			}
		}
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

// TestImportGuardExceptionsStayInTheirDirectory checks that a directory
// exception holds for that module directory only.
func TestImportGuardExceptionsStayInTheirDirectory(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		dir, path string
		want      bool
	}{
		{"tasks", modulePath + "internal/tasks", true},
		{"tasks", modulePath + "internal/store", false},
		{"tasks", modulePath + "internal/tasks/x", false},
		{"tasks", modulePath + "internal/modkit", true},
		{"scripts", modulePath + "internal/tasks", false},
		{"tasksx", modulePath + "internal/tasks", false},
		{"", modulePath + "internal/tasks", false},
		// A module directory with exceptions is no way around them: no other
		// module directory, and no file outside one, may import it.
		{"scripts", modulePath + "internal/modules/tasks", false},
		{"scripts", modulePath + "internal/modules/tasks/sub", false},
		{"", modulePath + "internal/modules/tasks", false},
		{"tasks", modulePath + "internal/modules/tasks/sub", true},
		{"scripts", modulePath + "internal/modules/tasksx", true},
		{"tasks", modulePath + "internal/modules/scripts", true},
	} {
		if got := importAllowedIn(c.dir, c.path); got != c.want {
			t.Errorf("importAllowedIn(%q, %q) = %v, want %v", c.dir, c.path, got, c.want)
		}
	}
	for file, want := range map[string]string{
		"/r/internal/modules/tasks/module.go":     "tasks",
		"/r/internal/modules/tasks/sub/x.go":      "",
		"/r/internal/modules/scripts/commands.go": "scripts",
		"/r/internal/modules/x.go":                "",
		"/r/internal/modkit/module.go":            "",
	} {
		if got := moduleDir(file); got != want {
			t.Errorf("moduleDir(%q) = %q, want %q", file, got, want)
		}
	}
	root := t.TempDir()
	src := "package x\n\nimport _ \"" + modulePath + "internal/tasks\"\n"
	for _, dir := range []string{"tasks", "scripts", "other", filepath.Join("tasks", "sub")} {
		d := filepath.Join(root, "internal", "modules", dir)
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "x.go"), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	bad := checkImports(t, filepath.Join(root, "internal", "modules"))
	if len(bad) != 3 || strings.Contains(strings.Join(bad, "\n"), "tasks"+string(filepath.Separator)+"x.go") {
		t.Fatalf("checkImports = %v, want the scripts, other and tasks/sub files only", bad)
	}
	// Another module reaching internal/tasks through the tasks module.
	via := t.TempDir()
	d := filepath.Join(via, "internal", "modules", "scripts")
	if err := os.MkdirAll(d, 0o700); err != nil {
		t.Fatal(err)
	}
	src = "package x\n\nimport _ \"" + modulePath + "internal/modules/tasks\"\n"
	if err := os.WriteFile(filepath.Join(d, "x.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	if bad := checkImports(t, filepath.Join(via, "internal", "modules")); len(bad) != 1 {
		t.Fatalf("checkImports = %v, want the scripts import of the tasks module", bad)
	}
}
