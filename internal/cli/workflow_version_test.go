package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/workflowproto/workflowfile"
)

func writeVersionSource(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, workflowfile.DefaultFilename), []byte(body), 0o640); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestWorkflowVersionUpdate(t *testing.T) {
	r := testRegistry()
	update, _ := r.Get("workflow.version.update")
	get, _ := r.Get("workflow.version.get")
	t.Parallel()
	for _, tc := range []struct{ part, want string }{{"major", "2.0.0"}, {"minor", "1.3.0"}, {"patch", "1.2.4"}} {
		t.Run(tc.part, func(t *testing.T) {
			t.Parallel()
			dir := writeVersionSource(t, "# workflow\nschema_version: 1\nname: dev\nworkflow_version: '1.2.3-rc.1+build.7' # release\ninitial_status: todo\n")
			path := filepath.Join(dir, workflowfile.DefaultFilename)
			got, err := registry.Call(&Ctx{}, t.Context(), update, registry.Params{"path": path, "part": tc.part})
			if err != nil || got != tc.want {
				t.Fatalf("update = %q, %v", got, err)
			}
			got, err = registry.Call(&Ctx{}, t.Context(), get, registry.Params{"path": dir})
			if err != nil || got != tc.want {
				t.Fatalf("get = %q, %v", got, err)
			}
			body, _ := os.ReadFile(path)
			for _, keep := range []string{"# workflow", "# release", "initial_status: todo"} {
				if !strings.Contains(string(body), keep) {
					t.Fatalf("lost %q: %s", keep, body)
				}
			}
			info, err := os.Stat(path)
			if err != nil || info.Mode().Perm() != 0o640 {
				t.Fatalf("permissions changed: %v, %v", info, err)
			}
		})
	}
}

func TestWorkflowVersionErrorsLeaveSourceUnchanged(t *testing.T) {
	update, _ := testRegistry().Get("workflow.version.update")
	t.Parallel()
	for _, tc := range []struct{ body, part string }{
		{"schema_version: 1\n", "patch"},
		{"workflow_version: garbage\n", "patch"},
		{"workflow_version: 1.2.3\nworkflow_version: 2.3.4\n", "patch"},
		{"workflow_version: 1.2.3\n---\nother: document\n", "patch"},
		{"image_version: 1.2.3\n", "patch"},
		{"workflow_version: 1.2.3\n", "bogus"},
	} {
		dir := writeVersionSource(t, tc.body)
		_, err := registry.Call(&Ctx{}, t.Context(), update, registry.Params{"path": dir, "part": tc.part})
		if err == nil {
			t.Errorf("accepted %q for %q", tc.body, tc.part)
		} else if strings.Contains(err.Error(), "image_version") || strings.Contains(err.Error(), "Tariboyfile") {
			t.Errorf("error names the image file: %v", err)
		}
		got, _ := os.ReadFile(filepath.Join(dir, workflowfile.DefaultFilename))
		if string(got) != tc.body {
			t.Fatalf("changed invalid source: %s", got)
		}
	}
}
