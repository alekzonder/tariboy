package tasksmodule

import (
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/commands"
	"github.com/alekzonder/tariboy/internal/gateway"
	"github.com/alekzonder/tariboy/internal/plugins"
	"github.com/alekzonder/tariboy/internal/registry"
)

// This file holds the module's command definitions equal to the core's own in
// internal/commands until the core copy is deleted (Task 6 of the first pull
// request of stage 2); it goes with them.

// parsedManifest reads the module's manifest the way an installation reads
// plugin.json: through JSON, the daemon's manifest parser and Validate.
func parsedManifest(t *testing.T) plugins.Manifest {
	t.Helper()
	raw, err := json.Marshal(Manifest("0.200.0"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := plugins.ParseManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	if m.Exec != "" {
		t.Fatalf("exec = %q, want empty: the embedded module has no executable", m.Exec)
	}
	// Validate requires an executable, which an embedded module does not
	// have; the check of an embedded module's manifest is built separately
	// (Task 3). A placeholder on the parsed copy lets every other rule run.
	checked := m
	checked.Exec = "embedded-placeholder"
	if err := checked.Validate(); err != nil {
		t.Fatalf("manifest rejected: %v", err)
	}
	return m
}

// commandContract is what a registry command declares, without the handler
// and the module name the gateway sets.
type commandContract struct {
	Summary, Help string
	Args          []registry.Arg
	Method, Route string
	MaxBodyBytes  int64
	CLIHidden     bool
	ResultSchema  any
	Schemas       any
}

// jsonForm returns v as it reads back from JSON, so that a []string and the
// []any the manifest parser yields compare equal.
func jsonForm(t *testing.T, v any) any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func contractOf(t *testing.T, c registry.Command, core bool) commandContract {
	t.Helper()
	out := commandContract{Summary: c.Summary, Help: c.Help, CLIHidden: c.CLIHidden,
		ResultSchema: jsonForm(t, c.ResultSchema), Schemas: jsonForm(t, c.Schemas)}
	if c.HTTP != nil {
		out.Method, out.Route, out.MaxBodyBytes = c.HTTP.Method, c.HTTP.Path, c.HTTP.MaxBodyBytes
	}
	for _, a := range c.Args {
		if core && a.Type == "" {
			// The registry reads an untyped argument as a string; a manifest
			// must name the type, so the module declares "string". The
			// difference shows in args[].type of registry.Tree(). The
			// daemon's help skips these CLI-hidden commands, but
			// "ttasks --help-json" (which un-hides the operator subset in
			// internal/taskcli/routes.go) will print "type":"string"
			// instead of "" once ttasks builds its registry from the
			// module's commands.
			a.Type = registry.String
		}
		if a.Schema != nil {
			a.Schema, _ = jsonForm(t, a.Schema).(map[string]any)
		}
		out.Args = append(out.Args, a)
	}
	return out
}

func TestManifestCommandsEqualTheCoreDefinitions(t *testing.T) {
	t.Parallel()
	got, _, err := gateway.RegistryCommands(parsedManifest(t))
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]registry.Command{}
	for _, c := range got {
		byPath[c.Path] = c
	}
	core := commands.TaskOperatorCommands()
	if len(core) != 58 {
		t.Fatalf("core has %d task commands, want 58", len(core))
	}
	for _, want := range core {
		c, ok := byPath[want.Path]
		if !ok {
			t.Errorf("manifest lacks %s", want.Path)
			continue
		}
		delete(byPath, want.Path)
		if g, w := contractOf(t, c, false), contractOf(t, want, true); !reflect.DeepEqual(g, w) {
			gj, _ := json.MarshalIndent(g, "", " ")
			wj, _ := json.MarshalIndent(w, "", " ")
			t.Errorf("%s differs:\nmodule %s\ncore   %s", want.Path, gj, wj)
		}
	}
	for path := range byPath {
		t.Errorf("manifest declares %s, which the core does not", path)
	}
}

func TestManifestGroupsEqualTheCoreGroups(t *testing.T) {
	t.Parallel()
	var want []string
	for _, g := range commands.BuildRegistry().Groups() {
		if g.Path == "tasks" || strings.HasPrefix(g.Path, "tasks.") {
			want = append(want, g.Path+" "+g.Summary)
		}
	}
	var got []string
	for _, g := range parsedManifest(t).API.Groups {
		got = append(got, g.Path+" "+g.Summary)
	}
	sort.Strings(want)
	sort.Strings(got)
	if len(want) == 0 || !reflect.DeepEqual(got, want) {
		t.Fatalf("groups = %q\nwant %q", got, want)
	}
}
