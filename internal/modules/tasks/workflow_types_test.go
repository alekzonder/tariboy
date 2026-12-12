package tasksmodule

import (
	"testing"

	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/workflowproto/workflowfile"
)

func TestWorkflowManifestFromKeepsStickyHolder(t *testing.T) {
	t.Parallel()
	no := false
	view, err := workflowManifestFrom(tasks.WorkflowImageManifest{Definition: workflowfile.File{
		StickyHolder: true,
		Statuses: []workflowfile.Status{
			{ID: "plan", Owner: workflowfile.Owner{Kind: workflowfile.OwnerPool, Pool: "developers"}, StickyHolder: &no},
			{ID: "implement", Owner: workflowfile.Owner{Kind: workflowfile.OwnerPool, Pool: "developers"}},
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if !view.Definition.StickyHolder {
		t.Fatal("definition sticky_holder lost")
	}
	if s := view.Definition.Statuses[0].StickyHolder; s == nil || *s {
		t.Fatalf("plan sticky_holder = %v, want false", s)
	}
	if s := view.Definition.Statuses[1].StickyHolder; s != nil {
		t.Fatalf("implement sticky_holder = %v, want unset", *s)
	}
}
