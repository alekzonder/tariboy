package modkit

import (
	"context"
	"encoding/json"
	"io"

	"github.com/alekzonder/tariboy/internal/modproto"
)

// CLICaller sends a command on the socket selected by the module client.
type CLICaller interface {
	Call(method, route string, body any) (json.RawMessage, error)
}

// CLICommands provides help and remote dispatch for a module's operator commands.
type CLICommands interface {
	Tree() map[string]any
	Commands() []modproto.Command
	Run(context.Context, []string, CLICaller, io.Writer, io.Writer) int
}
