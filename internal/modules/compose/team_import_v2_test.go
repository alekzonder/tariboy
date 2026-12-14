package compose

import (
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/modkit"
)

// Catches a team import applying part of a version 2 file: sections that
// compose up does not apply yet are refused before anything is created.
func TestTeamImportRefusesUnappliedVersion2Sections(t *testing.T) {
	t.Parallel()
	const doc = "version: 2\nstores:\n  team: {path: ./store}\nimages:\n  worker: {path: ./worker}\ngroups:\n  fresh: {lead: newbie}\nagents:\n  newbie:\n    image: worker:latest\n    group: fresh\n"
	c := teamFixture(t)
	_, previewErr := c.teamPreviewYAML(t.Context(), modkit.Params{"yaml": doc})
	id := stageTeamImport(t, c, importFreshWorker)
	_, applyErr := c.teamApply(t.Context(), modkit.Params{"id": id, "yaml": doc})
	for name, err := range map[string]error{"preview": previewErr, "apply": applyErr} {
		if !isCode(err, "bad_compose") || !strings.Contains(err.Error(), "section stores is not applied") {
			t.Fatalf("%s err = %#v, want bad_compose naming stores", name, err)
		}
	}
}
