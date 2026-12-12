package tasksmodule

import (
	"slices"
	"testing"
)

// The CLI-only facets of the manifest's commands that the ttasks golden
// (internal/modules/tasks/taskcli/testdata/operator-tree.json) cannot show: every task
// command is hidden from the tariboy command line, where ttasks is its CLI,
// and only the queue secret and env writes take a body above the default bound.
func TestManifestVisibleCommandsAndBodyBounds(t *testing.T) {
	t.Parallel()
	var visible, bounded []string
	for _, cmd := range Commands("0.200.0") {
		if !cmd.CLIHidden {
			visible = append(visible, cmd.Path)
		}
		if cmd.HTTP != nil && cmd.HTTP.MaxBodyBytes != 0 {
			if cmd.HTTP.MaxBodyBytes != 524288 {
				t.Errorf("%s max_body_bytes = %d, want 524288", cmd.Path, cmd.HTTP.MaxBodyBytes)
			}
			bounded = append(bounded, cmd.Path)
		}
	}
	slices.Sort(visible)
	if !slices.Equal(visible, []string{"workflow.build", "workflow.inspect", "workflow.ls", "workflow.rm", "workflow.validate"}) {
		t.Errorf("commands shown on the tariboy command line: %v", visible)
	}
	slices.Sort(bounded)
	if want := []string{"tasks.queue.env.set", "tasks.queue.secret.set"}; !slices.Equal(bounded, want) {
		t.Errorf("commands with a body bound = %v, want %v", bounded, want)
	}
}
