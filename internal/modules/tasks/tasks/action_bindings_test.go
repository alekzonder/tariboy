package tasks

import (
	"testing"

	"github.com/alekzonder/tariboy/internal/modules/tasks/taskwire"
)

func TestAgentActionsMatchSpecs(t *testing.T) {
	for _, spec := range taskwire.Specs() {
		if (agentActions[spec.Action] == nil) != spec.OperatorOnly {
			t.Errorf("%s: an agent action exactly when not operator-only", spec.Action)
		}
	}
}

func TestAgentActionRejectsWrongRequestType(t *testing.T) {
	if _, err := agentActions["show"](t.Context(), nil, Actor{}, &taskwire.ListRequest{}); err == nil {
		t.Fatal("accepted list request for show")
	}
}
