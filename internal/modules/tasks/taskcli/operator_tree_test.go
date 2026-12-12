package taskcli

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"
)

var updateOperatorTree = flag.Bool("update-operator-tree", false, "rewrite testdata/operator-tree.json")

// TestOperatorTreeGolden pins the CLI surface of ttasks in operator mode: the
// help text, flags, short names, positionals and routes of every command the
// tasks module's manifest gives it. A change shows up as a diff of
// testdata/operator-tree.json; rewrite it with -update-operator-tree.
func TestOperatorTreeGolden(t *testing.T) {
	t.Parallel()
	reg, err := taskOperatorRegistry()
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.MarshalIndent(reg.Tree(), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	path := filepath.Join("testdata", "operator-tree.json")
	if *updateOperatorTree {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update-operator-tree to create it)", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("the ttasks operator tree differs from %s; run go test ./internal/modules/tasks/taskcli -run TestOperatorTreeGolden -update-operator-tree and review the diff", path)
	}
}
