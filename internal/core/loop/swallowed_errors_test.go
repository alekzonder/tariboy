package loop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/agentdir"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
)

func TestSwapReprovisionedTreeJoinsIdentityRollbackFailure(t *testing.T) {
	t.Parallel()
	m, as, agentsDir, raw := newManager(t, &fakeRunner{})
	defer m.Shutdown()
	name, err := m.Run(dispatch.RunSpec{ImageRef: "basic:latest", Name: "rollback", Harness: "stub"})
	if err != nil {
		t.Fatal(err)
	}
	ag, err := as.Get(name)
	if err != nil {
		t.Fatal(err)
	}
	candidate := ag
	candidate.ImageRef = "basic2:latest"
	candidate.GoalWaitCustomerTimeoutS = 0 // Store.Update rejects it after the identity moved.
	// Restoring the original identity must fail too.
	if _, err := raw.DB.Exec(`CREATE TRIGGER block_identity_rollback BEFORE UPDATE OF image_ref ON agents
		WHEN NEW.image_ref = 'basic:latest' BEGIN SELECT RAISE(ABORT, 'rollback blocked'); END`); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(t.TempDir(), "stage")
	l := agentdir.New(agentsDir, name)
	if err := os.CopyFS(stage, os.DirFS(l.ImageDir())); err != nil {
		t.Fatal(err)
	}

	err = m.swapReprovisionedTree(ag, candidate, l, stage)
	if err == nil {
		t.Fatal("swap succeeded, want an error")
	}
	for _, want := range []string{agent.ErrInvalidGoalWaitCustomerTimeout.Error(), "rollback blocked"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not contain %q", err, want)
		}
	}
}
