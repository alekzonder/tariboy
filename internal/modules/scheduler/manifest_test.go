package scheduler

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"testing"
)

var updateManifest = flag.Bool("update-scheduler-manifest", false, "refresh the daemon's trusted Scheduler declaration")

func TestSchedulerManifestHostContract(t *testing.T) {
	t.Parallel()
	// The host supplies its own release version before checking the sibling.
	live := New("1.2.3").FullManifest()
	if live.Requires.Core != ">="+live.Version {
		t.Fatal(live.Requires.Core)
	}
	live.Version = ""
	live.Requires.Core = ""
	data, err := json.MarshalIndent(live, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, '\n')
	const path = "../../core/daemon/scheduler-manifest.json"
	if *updateManifest {
		if err := os.WriteFile(path, data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	snapshot, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(snapshot, data) {
		t.Fatal("Scheduler declaration changed. Review it, then run go test ./internal/modules/scheduler -run TestSchedulerManifestHostContract -update-scheduler-manifest")
	}
}
