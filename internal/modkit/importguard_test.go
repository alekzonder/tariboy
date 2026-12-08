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
	"internal/apischema":   true,
	"internal/migrate":     true,
	"internal/version":     true,
}

// allowedThirdParty are the modules of go.mod a module may import.
var allowedThirdParty = []string{
	"modernc.org/sqlite",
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
		for _, imp := range f.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if !importAllowed(path) {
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
		"fmt":                                 true,
		"net/http":                            true,
		modulePath + "internal/modproto":      true,
		modulePath + "internal/modkit":        true,
		modulePath + "internal/modules/foo":   true,
		modulePath + "internal/store":         false,
		modulePath + "internal/plugins":       false,
		modulePath + "internal/api":           false,
		modulePath + "internal/loop":          false,
		modulePath + "internal/daemon":        false,
		modulePath + "internal/commands":      false,
		modulePath + "internal/registry":      false,
		"modernc.org/sqlite":                  true,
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
