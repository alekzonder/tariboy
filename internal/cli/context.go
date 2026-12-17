package cli

import (
	"io"

	"github.com/alekzonder/tariboy/internal/core/registry"
)

// Ctx holds the operator's settings and output streams for local commands.
type Ctx struct {
	BaseDir     string
	Socket      string
	Version     string
	Out, ErrOut io.Writer
	JSON        bool
}

type Command = registry.Command[*Ctx]
type Registry = registry.Registry[*Ctx]
type HandlerFunc = registry.HandlerFunc[*Ctx]
