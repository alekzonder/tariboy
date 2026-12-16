package modkit

import (
	"context"
	"encoding/json"
	"io"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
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
