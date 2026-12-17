package gateway

import (
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/modulemanifest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestRegistryCommandsConvertsManifest(t *testing.T) {
	t.Parallel()
	m := testManifest("mod")
	m.API.Commands[0].Args = []modproto.Arg{
		{Name: "s", Flag: "str", Short: "s", Type: modproto.ArgString, Required: true, Help: "h", Default: "d"},
		{Name: "b", Type: modproto.ArgBool},
		{Name: "i", Type: modproto.ArgInt},
		{Name: "l", Type: modproto.ArgIntegerList, Repeatable: true},
		{Name: "f", Type: modproto.ArgSecretFile},
		{Name: "o", Type: modproto.ArgJSONObject, Schema: map[string]any{"type": "object"}},
		{Name: "r", Type: modproto.ArgString, Rest: true},
	}
	m.API.Commands[0].Help = "long help"
	m.API.Commands[0].CLIHidden = true
	cmds, groups, err := RegistryCommands(m)
	if err != nil {
		t.Fatal(err)
	}
	if len(cmds) != len(m.API.Commands) {
		t.Fatalf("commands = %d, want %d", len(cmds), len(m.API.Commands))
	}
	c := cmds[0]
	src := m.API.Commands[0]
	if c.Path != src.Path || c.Summary != src.Summary || c.Help != "long help" || !c.CLIHidden || c.Module != "mod" {
		t.Fatalf("command fields = %+v", c)
	}
	if c.HTTP == nil || c.HTTP.Method != src.HTTP.Method || c.HTTP.Path != src.HTTP.Path {
		t.Fatalf("http = %+v", c.HTTP)
	}
	if !reflect.DeepEqual(c.ResultSchema, src.ResultSchema) || !reflect.DeepEqual(c.Schemas, src.Schemas) {
		t.Fatalf("schemas = %#v %#v", c.ResultSchema, c.Schemas)
	}
	wantTypes := []registry.ArgType{registry.String, registry.Bool, registry.Int, registry.IntegerList, registry.SecretFile, registry.JSONObject, registry.String}
	for i, a := range c.Args {
		if a.Type != wantTypes[i] {
			t.Errorf("arg %s type = %q, want %q", a.Name, a.Type, wantTypes[i])
		}
	}
	first := c.Args[0]
	if first.Flag != "str" || first.Short != "s" || !first.Required || first.Help != "h" || first.Default != "d" {
		t.Fatalf("arg fields = %+v", first)
	}
	if !c.Args[3].Repeatable || !c.Args[6].Rest || c.Args[5].Schema == nil {
		t.Fatalf("arg flags lost: %+v", c.Args)
	}
	if !reflect.DeepEqual(groups, []registry.Group{{Path: "mod", Summary: "Module commands"}}) {
		t.Fatalf("groups = %+v", groups)
	}

	// The handler is a stub: the HTTP path goes through the gateway.
	_, err = c.Handler(&dispatch.Ctx{}, registry.Request{})
	var ue api.UserError
	if !errors.As(err, &ue) || ue.Code != modproto.CodeModuleUnavailable || ue.Status != 503 {
		t.Fatalf("stub handler error = %v, want 503 module_unavailable", err)
	}
}

// CommandsOf converts a bare command list as RegistryCommands converts the
// commands of a manifest.
func TestCommandsOfConvertsABareCommandList(t *testing.T) {
	t.Parallel()
	m := testManifest("mod")
	m.API.Commands[1].HTTP.MaxBodyBytes = 16
	want, _, err := RegistryCommands(m)
	if err != nil {
		t.Fatal(err)
	}
	got, err := modulemanifest.CommandsOf("mod", m.API.Commands, unavailableHandler("mod"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("commands = %d, want %d", len(got), len(want))
	}
	for i := range got {
		g, w := got[i], want[i]
		g.Handler, w.Handler = nil, nil
		if !reflect.DeepEqual(g, w) {
			t.Fatalf("command %d = %+v, want %+v", i, g, w)
		}
	}
	if got[1].HTTP.MaxBodyBytes != 16 || got[0].Module != "mod" {
		t.Fatalf("converted = %+v %+v", got[0], got[1].HTTP)
	}
	if _, err := modulemanifest.CommandsOf("mod", []modproto.Command{{Path: "x", Args: []modproto.Arg{{Name: "x", Type: "float"}}}}, unavailableHandler("mod")); err == nil {
		t.Fatal("unknown argument type accepted")
	}
}

func TestRegistryCommandsRejectsUnknownArgType(t *testing.T) {
	t.Parallel()
	m := testManifest("mod")
	m.API.Commands[0].Args = []modproto.Arg{{Name: "x", Type: "float"}}
	if _, _, err := RegistryCommands(m); err == nil {
		t.Fatal("unknown argument type accepted")
	}
}

func TestRegistryCommandsEmptyForProtocol1(t *testing.T) {
	t.Parallel()
	cmds, groups, err := RegistryCommands(modulehost.Manifest{Name: "telegram", ProtocolVersion: 1})
	if err != nil || len(cmds) != 0 || len(groups) != 0 {
		t.Fatalf("protocol 1 = %v %v %v", cmds, groups, err)
	}
}

// A command's http.max_body_bytes bounds its JSON body as a core command's
// route limit does: a larger body is 413 too_large before the module is called.
func TestCommandBodyLimitComesFromTheManifest(t *testing.T) {
	t.Parallel()
	body := `{"count":1}` + strings.Repeat(" ", 64-len(`{"count":1}`))
	limited := testManifest("mod")
	limited.API.Commands[1].HTTP.MaxBodyBytes = 16
	hs := newHarness(t)
	mod := hs.activate(t, limited)
	rr := hs.do("POST", "/api/mod/items", body, nil)
	if rr.Code != http.StatusRequestEntityTooLarge || errorCode(t, rr.Body.Bytes()) != "too_large" {
		t.Fatalf("64-byte body with a 16-byte limit = %d %s, want 413 too_large", rr.Code, rr.Body)
	}
	if calls := mod.Calls(); len(calls) != 0 {
		t.Fatalf("the module was called: %+v", calls)
	}

	plain := newHarness(t)
	mod = plain.activate(t, testManifest("mod"))
	if rr := plain.do("POST", "/api/mod/items", body, nil); rr.Code != http.StatusOK {
		t.Fatalf("64-byte body without a limit = %d %s, want 200", rr.Code, rr.Body)
	}
	if calls := mod.Calls(); len(calls) != 1 {
		t.Fatalf("module calls = %d, want 1", len(calls))
	}
}

func TestCommandSetsTrackActiveModules(t *testing.T) {
	t.Parallel()
	g := New(dispatch.New(), nil, nil, nil, nil)
	m := testManifest("weather")
	must(t, g.Activate(m))
	must(t, g.Activate(testManifest("tasks")))
	sets := g.CommandSets()
	if len(sets) != 1 || sets[0].Name != "weather" || !reflect.DeepEqual(sets[0].Groups, m.API.Groups) || !reflect.DeepEqual(sets[0].Commands, m.API.Commands) {
		t.Fatalf("unexpected command sets: %+v", sets)
	}
	g.Deactivate("weather")
	if len(g.CommandSets()) != 0 {
		t.Fatal("deactivated command still present")
	}
}
