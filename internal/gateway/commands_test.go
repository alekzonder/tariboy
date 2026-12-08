package gateway

import (
	"errors"
	"reflect"
	"testing"

	"github.com/alekzonder/tariboy/internal/api"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/plugins"
	"github.com/alekzonder/tariboy/internal/registry"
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
	_, err = c.Handler(&registry.Ctx{}, registry.Request{})
	var ue api.UserError
	if !errors.As(err, &ue) || ue.Code != modproto.CodeModuleUnavailable || ue.Status != 503 {
		t.Fatalf("stub handler error = %v, want 503 module_unavailable", err)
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
	cmds, groups, err := RegistryCommands(plugins.Manifest{Name: "telegram", ProtocolVersion: 1})
	if err != nil || len(cmds) != 0 || len(groups) != 0 {
		t.Fatalf("protocol 1 = %v %v %v", cmds, groups, err)
	}
}
