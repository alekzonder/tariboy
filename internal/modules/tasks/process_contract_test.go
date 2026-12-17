package tasksmodule

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"slices"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/modulehost"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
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
	const path = "../../bundled/tasks-manifest.json"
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

func TestModuleCallableServices(t *testing.T) {
	t.Parallel()
	host, err := modulehost.TasksManifest("1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	for source, routes := range map[string][]modproto.ServiceRoute{
		"process": ProcessManifest("1.0.0").API.ServiceRoutes,
		"host":    host.API.ServiceRoutes,
	} {
		var shared []string
		for _, route := range routes {
			if route.ModuleCallable {
				shared = append(shared, route.Name)
			}
		}
		slices.Sort(shared)
		if !slices.Equal(shared, []string{"assessment.subject", "metrics.snapshot"}) {
			t.Errorf("%s manifest shares %v", source, shared)
		}
	}
}
