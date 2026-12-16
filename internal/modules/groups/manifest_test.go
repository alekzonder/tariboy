package groups

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"testing"
)

var updateManifest = flag.Bool("update-groups-manifest", false, "refresh the daemon's trusted Groups declaration")

func TestGroupsManifestHostContract(t *testing.T) {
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
	const path = "../../core/daemon/groups-manifest.json"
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
		t.Fatal("Groups declaration changed. Review it, then run go test ./internal/modules/groups -run TestGroupsManifestHostContract -update-groups-manifest")
	}
}
