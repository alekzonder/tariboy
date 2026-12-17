package modulemanifest

import (
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/sdk/modkit"
	"github.com/alekzonder/tariboy/sdk/protocol"
)

func TestUICompatibility(t *testing.T) {
	t.Parallel()
	m := Manifest{Name: "echo", Version: "1", ProtocolVersion: 2, Exec: "echo"}
	for _, raw := range []string{"", "null", "{ }", `{"version":2,"future":true}`} {
		m.UI = []byte(raw)
		ui, err := m.DecodeUI()
		if err != nil || len(ui.Screens) > 0 || (strings.Contains(raw, "future") && ui.Version != 2) {
			t.Errorf("unexpected UI %+v, %v", ui, err)
		}
		if err := m.Validate(); err != nil {
			t.Errorf("%q: %v", raw, err)
		}
	}
	for _, raw := range []string{`{"x":true}`, `{"version":1,"screens":[]}`, `{"version":0}`} {
		m.UI = []byte(raw)
		if err := m.Validate(); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
}

func TestUICommand(t *testing.T) {
	t.Parallel()
	screen := protocol.UIScreen{ID: "say", Slot: protocol.UISlotPage, Title: "Say",
		Actions: []protocol.UIAction{{ID: "run", Label: "Run", Command: "echo.say",
			Fields: []protocol.UIField{{Name: "text", Label: "Text", Required: true}}}}}
	c := modkit.WithResult[protocol.UIResult](modkit.Command{Command: protocol.Command{Path: "echo.say", Summary: "Say",
		HTTP: &protocol.HTTPRoute{Method: "POST", Path: "/api/echo"},
		Args: []protocol.Arg{{Name: "text", Type: "string", Required: true}}}}).Command
	m := Manifest{Name: "echo", Version: "1", ProtocolVersion: 2, Exec: "echo",
		API: protocol.API{Commands: []protocol.Command{c}}, UI: modkit.NewUI(screen)}
	if m.Validate() == nil {
		t.Fatal("missing permission")
	}
	m.Permissions = []string{protocol.PermUIDisplay}
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	valid := string(m.UI)
	for from, to := range map[string]string{
		`"page"`:          `"agent"`,
		`"slot"`:          `"url"`,
		`"say"`:           `"../say"`,
		`"run"`:           `"a/b"`,
		`"echo.say"`:      `"other.say"`,
		`"text"`:          `"agent"`,
		`"required":true`: `"required":false`,
		`"Text"`:          `"Text","html":""`,
		`"Run"`:           `"Run","label":"run"`,
		`"Say"`:           `"` + strings.Repeat("x", 257) + `"`,
	} {
		m.UI = []byte(strings.Replace(valid, from, to, 1))
		if m.Validate() == nil {
			t.Errorf("accepted %s", m.UI)
		}
	}
	screen.Slot = protocol.UISlotSettings
	m.UI = modkit.NewUI(screen)
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	m.UI = modkit.NewUI(screen, screen)
	if m.Validate() == nil {
		t.Fatal("duplicate screen")
	}
	screen.Slot = protocol.UISlotAgent
	m.UI = modkit.NewUI(screen)
	c.Args = append(c.Args, protocol.Arg{Name: "agent", Type: "string", Required: true})
	m.API.Commands[0] = c
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*protocol.Command){
		func(c *protocol.Command) { c.CLIHidden = true },
		func(c *protocol.Command) { c.Args[0].Type = protocol.ArgSecretFile },
		func(c *protocol.Command) { c.Args[1].Required = false },
		func(c *protocol.Command) { c.Args[1].Name = "text" },
		func(c *protocol.Command) { c.Args[0].Repeatable = true },
		func(c *protocol.Command) { c.ResultSchema = map[string]any{"$ref": "#/components/schemas/Other"} },
		func(c *protocol.Command) { c.Schemas["UIItem"] = nil },
	} {
		m.API.Commands[0] = c
		m.API.Commands[0].Args = append([]protocol.Arg{}, c.Args...)
		change(&m.API.Commands[0])
		if m.Validate() == nil {
			t.Errorf("accepted %#v", m.API.Commands[0])
		}
	}
}
