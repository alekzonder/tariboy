package compose

import (
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func TestComposeDoesNotLinkStores(t *testing.T) {
	t.Parallel()
	out, err := exec.Command("go", "list", "-deps", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps: %v\n%s", err, out)
	}
	const internal = "github.com/alekzonder/tariboy/internal/"
	deps := strings.Fields(string(out))
	if !slices.Contains(deps, internal+"compose") {
		t.Fatal("go list -deps missed internal/compose")
	}
	for _, dep := range deps {
		if dep == internal+"stores" || strings.HasPrefix(dep, internal+"stores/") {
			t.Errorf("internal/compose depends on %s", dep)
		}
	}
}

func TestStoreNames(t *testing.T) {
	t.Parallel()
	file := func(name string) File {
		return File{Version: 2, Stores: map[string]StoreSpec{name: {Path: "./src"}}}
	}
	for _, name := range []string{"team-2.a_b", ".local", "...", "_", "-"} {
		if err := file(name).Validate(); err != nil {
			t.Errorf("store %q: %v", name, err)
		}
		ref, err := ParseWorkflowRef(name + "/dev:1.2.3-RC+build.7")
		want := WorkflowRef{Store: name, Name: "dev", Tag: "1.2.3-RC+build.7"}
		if err != nil || ref != want {
			t.Errorf("workflow with store %q = %+v, %v", name, ref, err)
		}
	}
	for _, name := range []string{"", ".", "..", "Bad", "a b", "a/b", "a\\b", "a:tag", "1.2.3+meta", "a\x00b"} {
		want := fmt.Sprintf("invalid store name %q", name)
		if err := file(name).Validate(); err == nil || err.Error() != want {
			t.Errorf("store %q: got %v, want %s", name, err, want)
		}
		want = fmt.Sprintf("invalid Store name %q", name)
		if name == "a/b" {
			want = "want [STORE/]NAME[:TAG] with at most one '/' and one ':'"
		}
		if _, err := ParseWorkflowRef(name + "/dev"); err == nil || err.Error() != want {
			t.Errorf("workflow with store %q: got %v, want %s", name, err, want)
		}
	}
}
