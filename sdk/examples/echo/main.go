// Command echo is a protocol 2 module with an operator command, an agent tool
// and a private service that reads the last operator message.
package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"

	"github.com/alekzonder/tariboy/sdk/modkit"
	"github.com/alekzonder/tariboy/sdk/protocol"
)

type EchoResult struct {
	Text string `json:"text"`
}

type LastRequest struct{}

func main() { modkit.Main(echo()) }

func echo() (*modkit.Module, func(context.Context, modkit.Env) error) {
	// The socket starts accepting requests before the startup callback runs.
	ready := make(chan struct{})
	var last string
	start := func(_ context.Context, env modkit.Env) error {
		last = filepath.Join(env.Workdir, "last")
		close(ready)
		return nil
	}
	say := modkit.WithResult[EchoResult](modkit.Command{
		Command: protocol.Command{Path: "echo.say", Summary: "Echo and save a message",
			Args: []protocol.Arg{{Name: "text", Type: "string", Required: true}},
			HTTP: &protocol.HTTPRoute{Method: "POST", Path: "/api/echo"}},
		Handler: func(_ context.Context, r modkit.Request) (any, error) {
			text, err := r.String("text")
			if err != nil {
				return nil, err
			}
			<-ready
			return EchoResult{Text: text}, save(last, text)
		},
	})
	read := modkit.ServiceOf("echo.last", "Read the last operator message", func(_ context.Context, _ LastRequest) (EchoResult, error) {
		<-ready
		b, err := os.ReadFile(last)
		if errors.Is(err, os.ErrNotExist) {
			return EchoResult{}, modkit.Error{Status: 404, Code: "not_found", Msg: "no message yet"}
		}
		return EchoResult{Text: string(b)}, err
	})
	tool := protocol.AgentRoute{Method: "GET", Path: "/tools/echo", Capability: "echo"}
	return &modkit.Module{
		Name: "echo", Version: "0.1.0",
		Manifest: func() protocol.Manifest {
			return protocol.Manifest{Exec: "echo", Capabilities: []string{tool.Capability}, API: protocol.API{
				Groups:      []protocol.Group{{Path: "echo", Summary: "Echo messages"}},
				AgentRoutes: []protocol.AgentRoute{tool},
			}}
		},
		Commands: []modkit.Command{say},
		Services: []modkit.Service{read},
		Routes: func(mux *http.ServeMux) {
			mux.HandleFunc(tool.Method+" "+tool.Path, func(w http.ResponseWriter, r *http.Request) {
				req := modkit.Request{Params: map[string]any{"text": r.URL.Query().Get("text")}}
				text, err := req.String("text")
				if err != nil {
					modkit.WriteError(w, err)
					return
				}
				modkit.WriteOK(w, EchoResult{Text: text})
			})
		},
	}, start
}

// Replace atomically so concurrent readers only see complete messages.
func save(path, text string) error {
	f, err := os.CreateTemp(filepath.Dir(path), "echo-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(text)
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return errors.Join(err, closeErr)
	}
	return os.Rename(f.Name(), path)
}
