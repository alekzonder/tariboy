package commands

import (
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/registry"
)

func versionCommand() dispatch.Command {
	return dispatch.Command{
		Path:    "version",
		Summary: "Print the Tariboy version",
		Handler: func(c *dispatch.Ctx, _ registry.Request) (any, error) {
			return c.Version, nil
		},
	}
}
