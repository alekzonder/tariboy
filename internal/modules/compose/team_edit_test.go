package compose

import (
	"testing"

	compose "github.com/alekzonder/tariboy/internal/composefile"
)

func TestRewriteTeamComposeImageRefsForConflictResolution(t *testing.T) {
	t.Parallel()
	input := []byte("version: 1\nagents:\n  worker:\n    image: demo:v1\n    group: team\n")
	output, err := rewriteTeamComposeRefs(input, map[string]string{"demo:v1": "demo:imported"})
	if err != nil {
		t.Fatal(err)
	}
	file, err := compose.Parse(output)
	if err != nil {
		t.Fatal(err)
	}
	if file.Agents["worker"].Image != "demo:imported" {
		t.Fatalf("compose = %s", output)
	}
}

func TestYAMLPreviewReportsMissingAgentImageBeforeApply(t *testing.T) {
	t.Parallel()
	c := teamFixture(t)
	id := stageTeamImport(t, c, importFreshGhost)
	value, err := c.teamPlan(t.Context(), map[string]any{"id": id})
	if err != nil {
		t.Fatal(err)
	}
	agents := value.(TeamImportPlan).Agents
	if len(agents) != 1 || agents[0].Action != "blocked" || !agents[0].Conflict {
		t.Fatalf("agent plans = %#v", agents)
	}
}

func TestTeamComposeMissingGroup(t *testing.T) {
	t.Parallel()
	c := teamFixture(t)
	_, err := c.teamCompose(t.Context(), map[string]any{"name": "missing"})
	if err == nil {
		t.Fatal("missing group returned success")
	}
	if e := callbackError(err); e.Code != "not_found" || e.Status != 0 && e.Status != 400 {
		t.Fatalf("expected operator error 400 not_found, got %d %v", e.Status, e)
	}
}
