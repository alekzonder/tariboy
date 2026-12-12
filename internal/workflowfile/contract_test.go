package workflowfile_test

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/workflowfile"
	shared "github.com/alekzonder/tariboy/internal/workflowproto/workflowfile"
)

func TestWorkflowFileParity(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]bool{"development": true, "../escape": false} {
		if workflowfile.ValidName(name) != want || shared.ValidName(name) != want {
			t.Errorf("ValidName(%q) should be %t in both packages", name, want)
		}
	}
	const manifest = `schema_version: 1
name: development
workflow_version: 1.0.0
initial_status: plan
sticky_holder: true
statuses:
  - id: plan
    owner: {pool: developers}
    transitions: [{on: ready, to: review}]
  - id: review
    owner: {pool: reviewers}
    sticky_holder: false
    transitions: [{on: approved, to: done}]
  - id: done
    terminal: true
`
	for _, tc := range []struct{ name, body, parseError, validationCode string }{
		{"valid", manifest, "", ""},
		{"unknown field", manifest + "extra: true\n", "field extra not found in type workflowfile.File", ""},
		{"second document", manifest + "---\nname: extra\n", "multiple YAML documents", ""},
		{"invalid owner", strings.Replace(manifest, "{pool: developers}", "nobody", 1), `owner "nobody"`, ""},
		{"unsafe script", manifest + "sources: [{name: queue, script: ./../escape, every: 1m}]\n", "", "path_invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			file := filepath.Join(dir, workflowfile.DefaultFilename)
			if err := os.WriteFile(file, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{file, dir} {
				old, oldErr := workflowfile.Parse(path)
				got, err := shared.Parse(path)
				if tc.parseError != "" {
					if err == nil || oldErr == nil || err.Error() != oldErr.Error() || !strings.Contains(err.Error(), tc.parseError) {
						t.Fatalf("Parse(%q) errors = %v / %v, want %q", path, oldErr, err, tc.parseError)
					}
					continue
				}
				if err != nil || oldErr != nil || got == nil || !reflect.DeepEqual(old, got) || got.Dir != dir {
					t.Fatalf("Parse(%q) = %+v, %v / %+v, %v", path, old, oldErr, got, err)
				}
				problems := shared.Validate(old)
				if prev := workflowfile.Validate(got); !slices.Equal(problems, prev) {
					t.Fatalf("Validate = %v / %v", prev, problems)
				}
				if tc.validationCode == "" && len(problems) != 0 ||
					tc.validationCode != "" && (len(problems) != 1 || problems[0].Code != tc.validationCode) {
					t.Fatalf("Validate = %v, want code %q", problems, tc.validationCode)
				}
				want := workflowfile.EffectiveLimits{IdleIterations: 3, RejectedRequests: 5, ScriptFailures: 3, UnavailableGrace: 5 * time.Minute}
				if limits := got.StatusLimits("plan"); limits != want || old.EffectiveWatchSpacing() != 5*time.Second {
					t.Fatalf("default limits = %+v, watch spacing = %v", limits, old.EffectiveWatchSpacing())
				}
				if !old.StatusStickyHolder("plan") || got.StatusStickyHolder("review") {
					t.Fatal("expected inherited sticky_holder for plan and an explicit false for review")
				}
			}
		})
	}
}
