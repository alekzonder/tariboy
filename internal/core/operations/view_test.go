package operations

import (
	"encoding/json"
	"maps"
	"testing"
)

func TestOperationView(t *testing.T) {
	t.Parallel()
	const (
		finished = "2026-12-12T10:00:01.000000000Z"
		workflow = `{"name":"w","version":"1","digest":"d","tags":[],"created":false}`
		image    = `{"name":"i","tag":"latest","digest":"d","layers":0}`
		images   = `{"images":[{"name":"i","tag":"a","digest":"d","layers":2},{"name":"i","tag":"b","digest":"d","layers":2}]}`
	)
	for _, tc := range []struct {
		name                    string
		rec                     Record
		wantWorkflow, wantImage string
	}{
		{"running", Record{Kind: "workflow.build", Status: StatusRunning}, "", ""},
		{"existing workflow", Record{Kind: "workflow.build", Status: StatusSucceeded, FinishedAt: finished, Result: json.RawMessage(workflow)}, workflow, ""},
		{"zero layers", Record{Kind: "image.build", Status: StatusSucceeded, FinishedAt: finished, Result: json.RawMessage(image)}, "", image},
		{"multiple refs", Record{Kind: "image.build", Status: StatusSucceeded, FinishedAt: finished, Result: json.RawMessage(images)}, "", images},
		{"failed", Record{Kind: "image.build", Status: StatusFailed, FinishedAt: finished, ErrorCode: "bad_imagefile", ErrorMessage: "line 2"}, "", ""},
		{"interrupted", Record{Kind: "workflow.build", Status: StatusInterrupted, FinishedAt: finished, ErrorCode: "interrupted", ErrorMessage: "daemon stopped"}, "", ""},
		{"malformed workflow", Record{Kind: "workflow.build", Result: json.RawMessage(`{`)}, "", ""},
		{"malformed image", Record{Kind: "image.build", Result: json.RawMessage(`{"layers":"bad"}`)}, "", ""},
		{"unknown kind", Record{Kind: "other", Result: json.RawMessage(workflow)}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec := tc.rec
			rec.ID, rec.Title, rec.Initiator = 17, "build demo", "cli"
			rec.CreatedAt = "2026-12-12T10:00:00.000000000Z"
			rec.Params = map[string]string{"path": "/demo"}
			op := View(rec)
			if op.ID != rec.ID || op.Kind != rec.Kind || op.Title != rec.Title || op.Status != rec.Status ||
				op.Initiator != rec.Initiator || !maps.Equal(op.Params, rec.Params) ||
				op.CreatedAt != rec.CreatedAt || op.FinishedAt != rec.FinishedAt ||
				op.ErrorCode != rec.ErrorCode || op.ErrorMessage != rec.ErrorMessage {
				t.Fatalf("View(%+v) = %+v", rec, op)
			}
			if (op.WorkflowResult != nil) != (tc.wantWorkflow != "") || (op.ImageResult != nil) != (tc.wantImage != "") {
				t.Fatalf("unexpected result branch in %+v", op)
			}
			data, err := json.Marshal(op)
			if err != nil {
				t.Fatal(err)
			}
			var wire map[string]json.RawMessage
			if err := json.Unmarshal(data, &wire); err != nil {
				t.Fatal(err)
			}
			if string(wire["workflow_result"]) != tc.wantWorkflow || string(wire["image_result"]) != tc.wantImage {
				t.Fatalf("wire result = %s, want workflow %q and image %q", data, tc.wantWorkflow, tc.wantImage)
			}
		})
	}
}
