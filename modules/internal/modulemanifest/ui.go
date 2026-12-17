package modulemanifest

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"unicode/utf8"

	"github.com/alekzonder/tariboy/sdk/apischema"
	"github.com/alekzonder/tariboy/sdk/protocol"
)

func (m Declaration[S]) validateUI() error {
	_, err := m.DecodeUI()
	return err
}

// DecodeUI returns zero for absent UI and only the version for unsupported UI.
// A declared permission still needs a separate host grant.
func (m Declaration[S]) DecodeUI() (protocol.UI, error) {
	if len(m.UI) == 0 {
		return protocol.UI{}, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(m.UI, &fields); err != nil {
		return protocol.UI{}, err
	}
	if len(fields) == 0 {
		return protocol.UI{}, nil
	}
	var ui protocol.UI
	if json.Unmarshal(fields["version"], &ui.Version) != nil || ui.Version < 1 {
		return protocol.UI{}, errors.New("invalid UI version")
	}
	if ui.Version != protocol.UIVersion {
		return ui, nil
	}
	if !m.HasPermission(protocol.PermUIDisplay) {
		return protocol.UI{}, errors.New("module UI requires ui.display")
	}
	if len(m.UI) > 64<<10 || !utf8.Valid(m.UI) || protocol.ExactJSONFields(m.UI, "version", "screens") == nil ||
		json.Unmarshal(m.UI, &ui) != nil || len(ui.Screens) == 0 || len(ui.Screens) > 16 {
		return protocol.UI{}, errors.New("invalid UI declaration")
	}
	seen := map[string]bool{}
	for _, screen := range ui.Screens {
		if !addUIName(seen, screen.ID) {
			return protocol.UI{}, fmt.Errorf("invalid or duplicate UI screen %q", screen.ID)
		}
		if err := m.validateScreen(screen); err != nil {
			return protocol.UI{}, fmt.Errorf("UI screen %s: %w", screen.ID, err)
		}
	}
	return ui, nil
}

func addUIName(seen map[string]bool, name string) bool {
	if seen[name] || len(name) > 64 || !protocol.ValidModuleName(name) {
		return false
	}
	seen[name] = true
	return true
}

func (m Declaration[S]) validateScreen(s protocol.UIScreen) error {
	switch s.Slot {
	case protocol.UISlotPage, protocol.UISlotSettings, protocol.UISlotAgent:
	default:
		return errors.New("invalid slot")
	}
	if !protocol.ValidUIText(s.Title, 128) || s.Description != "" && !protocol.ValidUIText(s.Description, 1024) ||
		len(s.Actions) == 0 || len(s.Actions) > 16 {
		return errors.New("invalid title, description or action count")
	}
	seen := map[string]bool{}
	for _, a := range s.Actions {
		if !addUIName(seen, a.ID) || !protocol.ValidUIText(a.Label, 128) || len(a.Fields) > 16 ||
			len(a.Command) > 128 || !protocol.ValidDottedName(a.Command) {
			return errors.New("invalid UI action")
		}
		if err := m.validateUICommand(a, s.Slot == protocol.UISlotAgent); err != nil {
			return fmt.Errorf("action %s: %w", a.ID, err)
		}
	}
	return nil
}

var uiResultSchema, uiSchemas = apischema.ResultSchemas(reflect.TypeFor[protocol.UIResult]())

func (m Declaration[S]) validateUICommand(a protocol.UIAction, agent bool) error {
	var c protocol.Command
	for _, candidate := range m.API.Commands {
		if candidate.Path == a.Command {
			c = candidate
			break
		}
	}
	if c.HTTP == nil || c.CLIHidden || !reflect.DeepEqual(c.ResultSchema, uiResultSchema) || !reflect.DeepEqual(c.Schemas, uiSchemas) {
		return errors.New("expected a visible module command returning UIResult")
	}
	required := map[string]bool{}
	for _, arg := range c.Args {
		if _, duplicate := required[arg.Name]; duplicate || arg.Type != protocol.ArgString ||
			arg.Rest || arg.Repeatable || arg.Default != nil || len(arg.Schema) != 0 {
			return errors.New("expected plain string arguments")
		}
		required[arg.Name] = arg.Required
	}
	if agent {
		if !required["agent"] {
			return errors.New("missing required agent argument")
		}
		delete(required, "agent")
	}
	for _, f := range a.Fields {
		r, ok := required[f.Name]
		if !ok || r != f.Required || f.Name == "agent" || len(f.Name) > 64 ||
			!protocol.ValidModuleName(f.Name) || !protocol.ValidUIText(f.Label, 128) {
			return errors.New("invalid UI field or argument mismatch")
		}
		delete(required, f.Name)
	}
	if len(required) != 0 {
		return errors.New("missing UI fields")
	}
	return nil
}

// UIRegistration identifies one serving process and its available screens.
type UIRegistration struct {
	Module   string      `json:"module"`
	Revision string      `json:"revision"`
	UI       protocol.UI `json:"ui"`
}

// UIRequest selects a declared action. The host resolves its command.
type UIRequest struct {
	Module, Revision, Screen, Action, Agent string
	Fields                                  map[string]string
}
