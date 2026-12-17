package operations

import (
	"encoding/json"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// View converts a stored operation to its API representation.
func View(rec Record) modproto.Operation {
	op := modproto.Operation{
		ID: rec.ID, Kind: rec.Kind, Title: rec.Title, Status: rec.Status, Initiator: rec.Initiator, Params: rec.Params,
		ErrorCode: rec.ErrorCode, ErrorMessage: rec.ErrorMessage, CreatedAt: rec.CreatedAt, FinishedAt: rec.FinishedAt,
	}
	if len(rec.Result) == 0 {
		return op
	}
	switch rec.Kind {
	case "image.build":
		var result modproto.ImageBuildResult
		if json.Unmarshal(rec.Result, &result) == nil {
			op.ImageResult = &result
		}
	case "workflow.build":
		var result modproto.WorkflowImageBuildResult
		if json.Unmarshal(rec.Result, &result) == nil {
			op.WorkflowResult = &result
		}
	}
	return op
}
