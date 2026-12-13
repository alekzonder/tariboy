package tasksmodule

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"testing"
)

var updateTasksManifest = flag.Bool("update-tasks-manifest", false, "refresh the daemon's trusted Tasks declaration")

func TestTasksManifestHostContract(t *testing.T) {
	t.Parallel()
	// Keep the release version out of this contract. The daemon requires its own version.
	data, err := json.MarshalIndent(ProcessManifest(""), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, '\n')
	const path = "../../plugins/tasks-manifest.json"
	if *updateTasksManifest {
		if err := os.WriteFile(path, data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	snapshot, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(snapshot, data) {
		t.Fatal("Tasks declarations changed. Review the change, then run go test ./internal/modules/tasks -run TasksManifestHostContract -update-tasks-manifest")
	}
}
