package modulehost

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/bundled"
	tasksmodule "github.com/alekzonder/tariboy/internal/modules/tasks"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestSupervisedTasksOperatorDeadlines(t *testing.T) {
	t.Parallel()
	m, err := ManifestOf(tasksmodule.ProcessManifest("1.0.0"))
	if err != nil {
		t.Fatal(err)
	}
	if m.State.OperatorDeadlines != nil {
		t.Fatal("deadline rules came from the module")
	}
	want := map[string]modproto.OperatorDeadline{
		"POST /api/workflow-images/validate":           modproto.DeadlineCaller,
		"POST /api/workflow-images/build":              modproto.DeadlineWait,
		"GET /api/workflow-images":                     modproto.DeadlineCaller,
		"GET /api/workflow-images/{name}/{tag}":        modproto.DeadlineCaller,
		"DELETE /api/workflow-images/{name}/{tag}":     modproto.DeadlineCaller,
		"GET /api/workflow-images/{name}/{tag}/export": modproto.DeadlineCaller,
		"POST /api/workflow-image-imports":             modproto.DeadlineCaller,
	}
	checkWorkflowImageRoutes(t, m, want)
	var announced map[string]modproto.OperatorDeadline
	h := moduleHost(t, func(cfg *HostConfig) {
		cfg.OnModuleState = func(m Manifest, running bool) error {
			if running {
				announced = m.State.OperatorDeadlines
			}
			return nil
		}
	})
	h.supervised["tasks"] = &supervisedModule{source: BundledModule{Manifest: m}, provider: bundled.Tasks(bundled.TaskConfig{})}
	for i := range 2 {
		if i == 1 {
			h.supervised["tasks"].source.Manifest.State.OperatorDeadlines = map[string]modproto.OperatorDeadline{"GET /api/tasks": modproto.DeadlineCaller}
		}
		_, activated, _, err := h.launchManifest(Record{Name: m.Name}, "")
		if err != nil {
			t.Fatal(err)
		}
		if !maps.Equal(announced, want) || !maps.Equal(activated.State.OperatorDeadlines, want) {
			t.Fatalf("activation %d: announced %v, launched %v, want %v", i+1, announced, activated.State.OperatorDeadlines, want)
		}
		clear(activated.State.OperatorDeadlines) // A subsequent activation must have its own rules.
	}
}

func checkWorkflowImageRoutes(t *testing.T, m Manifest, want map[string]modproto.OperatorDeadline) {
	t.Helper()
	routes := map[string]modproto.OperatorDeadline{}
	for _, cmd := range m.API.Commands {
		if !strings.HasPrefix(cmd.Path, "workflow.") {
			continue
		}
		pattern := cmd.HTTP.Method + " " + cmd.HTTP.Path
		routes[pattern] = modproto.DeadlineCaller
		if cmd.Path == "workflow.build" {
			if !m.HasPermission(modproto.PermOperationsWrite) || !slices.ContainsFunc(cmd.Args, func(arg modproto.Arg) bool {
				return arg.Name == "wait" && arg.Type == modproto.ArgBool && arg.Schema == nil
			}) {
				t.Fatal("workflow.build needs operations.write and a schema-free boolean wait")
			}
			routes[pattern] = modproto.DeadlineWait
		}
	}
	if len(routes) != 5 {
		t.Fatalf("workflow commands = %v", routes)
	}
	for _, route := range m.API.RawRoutes {
		if !route.Stream {
			routes[route.Method+" "+route.Path] = modproto.DeadlineCaller
		}
	}
	if !maps.Equal(routes, want) {
		t.Fatalf("workflow routes = %v, want %v", routes, want)
	}
}
