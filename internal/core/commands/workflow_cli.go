package commands

import (
	"encoding/json"

	"github.com/alekzonder/tariboy/internal/core/dispatch"
)

// DecorateWorkflowCLI restores CLI behavior for the embedded Tasks module.
func DecorateWorkflowCLI(cmd *dispatch.Command) {
	switch cmd.Path {
	case "workflow.validate":
		cmd.AbsPathArgs = []string{"path"}
		cmd.ExitCodeFrom = invalidExitCode
	case "workflow.build":
		cmd.AbsPathArgs = []string{"path"}
		cmd.Local = buildLocal(cmd.HTTP.Path)
	}
}

// invalidExitCode is 1 when a validate result says the source is invalid. The
// route returns validation errors in its result, not as an HTTP error, so
// without it a script could not gate on `image validate` or `workflow
// validate`. Other commands with a `valid` field, such as `image source
// validate`, keep exit 0.
func invalidExitCode(raw json.RawMessage) int {
	var result struct {
		Valid *bool `json:"valid"`
	}
	if json.Unmarshal(raw, &result) == nil && result.Valid != nil && !*result.Valid {
		return 1
	}
	return 0
}
