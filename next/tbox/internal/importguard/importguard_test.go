package importguard

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const (
	repo = "github.com/alekzonder/tariboy/next"
	tbox = repo + "/tbox"
	kit  = repo + "/libs/imagekit"
)

func inTree(path, root string) bool {
	return path == root || strings.HasPrefix(path, root+"/")
}

func TestNoTariboyImports(t *testing.T) {
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") {
			return err
		}
		f, err := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range f.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if inTree(path, repo) && !inTree(path, tbox) && !inTree(path, kit) && path != repo+"/libs/diagnostickit" {
				t.Errorf("%s imports %s", p, path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
