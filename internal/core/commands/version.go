package commands

import (
	"github.com/alekzonder/tariboy/internal/core/dispatch"
)

func versionCommand() dispatch.Command {
	return dispatch.Command{
		Path:    "version",
		Summary: "Print the Tariboy version",
		Handler: cliOnly,
	}
}
