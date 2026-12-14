package compose

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/teamportable"
)

func TestSaveImportOperationStopsWithImportStateUnsaved(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	service := teamportable.Service{StagingRoot: root}
	// A directory where the operation file belongs makes the final rename fail.
	if err := os.MkdirAll(filepath.Join(root, "imp1", ".operation.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	err := saveImportOperation(service, teamportable.Operation{ImportID: "imp1", Status: "running"}, "running")
	var userErr modkit.Error
	if !errors.As(err, &userErr) || userErr.Code != "import_state_unsaved" {
		t.Fatalf("err = %#v", err)
	}
	if !strings.Contains(userErr.Msg, "imp1") || !strings.Contains(userErr.Msg, "running") {
		t.Fatalf("message must name operation and step: %q", userErr.Msg)
	}
}

func TestSaveImportOperationOK(t *testing.T) {
	t.Parallel()
	service := teamportable.Service{StagingRoot: t.TempDir()}
	if err := saveImportOperation(service, teamportable.Operation{ImportID: "imp2", Status: "running"}, "running"); err != nil {
		t.Fatal(err)
	}
}

func TestTeamImportRecoversAfterRestart(t *testing.T) {
	t.Parallel()
	c := teamFixture(t)
	id := stageTeamImport(t, c, importFreshWorker)
	op := importOperation(t, c, id)
	old := time.Now().Add(-6 * time.Minute)
	op.Status, op.Updated = "running", old.UTC().Format(time.RFC3339Nano)
	raw, err := json.Marshal(op)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(c.imports.StagingRoot, id, ".operation.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := c.imports.TouchLease(id); err != nil {
		t.Fatal(err)
	}
	next := &state{imports: c.imports}
	check := func(want string) {
		t.Helper()
		value, err := next.teamStatus(t.Context(), modkit.Params{"id": id})
		if err != nil || value.(TeamImportOperation).Status != want {
			t.Fatalf("got %+v %v, want %s", value, err, want)
		}
	}
	check("running")
	if err := os.Chtimes(importLeasePath(c, id), old, old); err != nil {
		t.Fatal(err)
	}
	check("failed")
}
