package tasksmodule

import (
	"encoding/json"
	"testing"

	"github.com/alekzonder/tariboy/internal/plugins"
)

// parsedManifest reads the module's manifest the way an installation reads
// plugin.json: through JSON, the daemon's manifest parser and Validate.
func parsedManifest(t *testing.T) plugins.Manifest {
	t.Helper()
	raw, err := json.Marshal(Manifest("0.200.0"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := plugins.ParseManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	if m.Exec != "" {
		t.Fatalf("exec = %q, want empty: the embedded module has no executable", m.Exec)
	}
	// Validate requires an executable, which an embedded module does not
	// have (the host checks it with AddEmbedded). A placeholder on the parsed
	// copy lets every other rule run.
	checked := m
	checked.Exec = "embedded-placeholder"
	if err := checked.Validate(); err != nil {
		t.Fatalf("manifest rejected: %v", err)
	}
	return m
}

// The groups are the ones the daemon registered for the task commands before
// they moved to this module; tariboy help lists the tasks group from here.
func TestManifestGroupsKeepTheDaemonSummaries(t *testing.T) {
	t.Parallel()
	want := map[string]string{
		"tasks":                   "Manage native Tariboy tasks",
		"tasks.queue":             "Manage native task queues",
		"tasks.queue.pool":        "Manage task queue agent pools",
		"tasks.queue.trigger":     "Manage task queue workflow triggers",
		"tasks.queue.workflow":    "Bind a workflow image to a task queue",
		"tasks.queue.secret":      "Manage the secrets workflow scripts of a task queue receive",
		"tasks.queue.env":         "Manage the plain env vars workflow scripts of a task queue receive",
		"tasks.queue.source":      "Inspect the workflow sources that create tasks in a task queue",
		"tasks.artifacts":         "Manage workflow task artifacts",
		"tasks.workflow":          "Inspect and move workflow tasks",
		"tasks.workflow.requests": "Read transition requests of workflow tasks",
		"tasks.workflow.runs":     "Read script runs of workflow tasks",
		"tasks.comments":          "Manage native task comments",
		"tasks.waits":             "Manage the open questions of native tasks",
		"tasks.relations":         "Manage native task relations",
	}
	groups := parsedManifest(t).API.Groups
	if len(groups) != len(want) {
		t.Fatalf("groups = %+v", groups)
	}
	for _, g := range groups {
		if want[g.Path] != g.Summary {
			t.Errorf("group %s = %q, want %q", g.Path, g.Summary, want[g.Path])
		}
	}
	if n := len(Commands("0.200.0")); n != 58 {
		t.Errorf("commands = %d, want 58", n)
	}
}
