package commands

import "github.com/alekzonder/tariboy/internal/core/dispatch"

// jsonEscapedBodyLimit is the body limit for a route that carries a text file
// of up to maxFile bytes as one JSON string: an escape such as \u0000 takes six
// bytes, plus room for the other fields.
func jsonEscapedBodyLimit(maxFile int64) int64 { return 6*maxFile + 64<<10 }

// withMaxBody sets the request body bound of an HTTP command.
func withMaxBody(cmd dispatch.Command, limit int64) dispatch.Command {
	route := *cmd.HTTP
	route.MaxBodyBytes = limit
	cmd.HTTP = &route
	return cmd
}
