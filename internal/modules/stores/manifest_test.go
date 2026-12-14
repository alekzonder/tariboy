package stores

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"testing"
)

var updateManifest = flag.Bool("update-stores-manifest", false, "refresh the daemon's trusted Stores declaration")

func TestStoresManifestHostContract(t *testing.T) {
	t.Parallel()
	// The host supplies its own release version before checking the sibling.
	live := New("1.2.3", "").FullManifest()
	live.Version = ""
	data, err := json.MarshalIndent(live, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, '\n')
	const path = "../../core/plugins/stores-manifest.json"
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
		t.Fatal("Stores declaration changed. Review it, then run go test ./internal/modules/stores -run TestStoresManifestHostContract -update-stores-manifest")
	}
}
