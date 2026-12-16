// Command greeter contributes a page, an agent tab and a settings form.
package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/alekzonder/tariboy/sdk/modkit"
	"github.com/alekzonder/tariboy/sdk/protocol"
)

func main() {
	// The command socket can receive requests before startup completes.
	ready := make(chan struct{})
	var path string
	start := func(_ context.Context, env modkit.Env) error {
		path = filepath.Join(env.Workdir, "greeting")
		close(ready)
		return nil
	}
	read := func() (protocol.UIResult, error) {
		<-ready
		text, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			return protocol.UIResult{Message: "Hello"}, nil
		}
		return protocol.UIResult{Message: string(text)}, err
	}
	show := func(_ context.Context, _ modkit.Request) (any, error) { return read() }
	greet := func(_ context.Context, r modkit.Request) (any, error) {
		agent, err := r.String("agent")
		if err != nil {
			return nil, err
		}
		greeting, err := read()
		greeting.Items = []protocol.UIItem{{Label: "Agent", Value: agent}}
		return greeting, err
	}
	save := func(_ context.Context, r modkit.Request) (any, error) {
		text, err := r.String("text")
		if err != nil {
			return nil, err
		}
		if !protocol.ValidUIText(text, 4096) {
			return nil, modkit.Error{Status: 400, Code: "invalid_param", Msg: "Invalid greeting text"}
		}
		<-ready
		return protocol.UIResult{Message: "Greeting saved"}, saveGreeting(path, text)
	}
	modkit.Main(&modkit.Module{
		Name: "greeter", Version: "0.1.0", Manifest: manifest,
		Commands: []modkit.Command{
			modkit.WithResult[protocol.UIResult](modkit.Command{
				Command: protocol.Command{Path: "greeter.show", Summary: "Show greeting",
					HTTP: &protocol.HTTPRoute{Method: "GET", Path: "/api/greeter"}},
				Handler: show}),
			modkit.WithResult[protocol.UIResult](modkit.Command{
				Command: protocol.Command{Path: "greeter.greet", Summary: "Greet agent",
					HTTP: &protocol.HTTPRoute{Method: "POST", Path: "/api/greeter/greet"},
					Args: []protocol.Arg{{Name: "agent", Type: protocol.ArgString, Required: true}}},
				Handler: greet}),
			modkit.WithResult[protocol.UIResult](modkit.Command{
				Command: protocol.Command{Path: "greeter.save", Summary: "Save greeting",
					HTTP: &protocol.HTTPRoute{Method: "POST", Path: "/api/greeter"},
					Args: []protocol.Arg{{Name: "text", Type: protocol.ArgString, Required: true}}},
				Handler: save}),
		},
	}, start)
}

func manifest() protocol.Manifest {
	return protocol.Manifest{
		Exec: "greeter", Permissions: []string{protocol.PermUIDisplay},
		API: protocol.API{Groups: []protocol.Group{{Path: "greeter", Summary: "Manage greetings"}}},
		UI: modkit.NewUI(
			protocol.UIScreen{ID: "greeting", Slot: protocol.UISlotPage, Title: "Greeting",
				Actions: []protocol.UIAction{{ID: "show", Label: "Show greeting", Command: "greeter.show"}}},
			protocol.UIScreen{ID: "welcome", Slot: protocol.UISlotAgent, Title: "Welcome",
				Actions: []protocol.UIAction{{ID: "greet", Label: "Greet agent", Command: "greeter.greet"}}},
			protocol.UIScreen{ID: "preferences", Slot: protocol.UISlotSettings, Title: "Greeting preferences",
				Actions: []protocol.UIAction{{ID: "save", Label: "Save greeting", Command: "greeter.save",
					Fields: []protocol.UIField{{Name: "text", Label: "Greeting text", Required: true}}}}},
		),
	}
}

// Replace atomically so concurrent readers see a complete greeting.
func saveGreeting(path, text string) error {
	f, err := os.CreateTemp(filepath.Dir(path), "greeting-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(text)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
