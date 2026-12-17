package scripts

import (
	"bytes"
	"go/parser"
	"go/token"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Inspect imports in fixtures and files behind build tags as well as native packages.
func TestParallelTrees(t *testing.T) {
	root := repositoryRoot(t)
	files, err := exec.Command("git", "-C", root, "ls-files", "-z", "--cached", "--others", "--exclude-standard", "--", "*.go").Output()
	if err != nil {
		t.Fatal(err)
	}
	for name := range bytes.SplitSeq(files, []byte{0}) {
		if len(name) == 0 {
			continue
		}
		file := string(name)
		f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(root, file), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range f.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			const repo = "github.com/alekzonder/tariboy/"
			if strings.HasPrefix(path+"/", repo) && strings.HasPrefix(path+"/", repo+"next/") != strings.HasPrefix(file, "next/") {
				t.Errorf("%s imports %s across the next boundary", file, path)
			}
		}
	}
}
