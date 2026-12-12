package taskproto

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestMetricsSnapshotRequiredFields(t *testing.T) {
	t.Parallel()
	const valid = `{
		"tasks":[{"id":1,"key":"DEV-1","title":"","status":"open","customer":"","workflow_digest":"",
			"started_at":"","completed_at":"","aliases":["OLD-1"],"customer_questions":0,
			"visits":[{"status":"open","outcome":"","workflow_digest":"","entered_at":"","left_at":"","rejected_requests":0}],
			"changes":[{"status":"open","created_at":""}]}],
		"workflows":[{"name":"flow","version":"","digest":"abc"}]
	}`
	var snapshot MetricsSnapshotResponse
	if err := json.Unmarshal([]byte(valid), &snapshot); err != nil {
		t.Fatalf("valid empty fields: %v", err)
	}
	task := snapshot.Tasks[0]
	if task.Key != "DEV-1" || task.Aliases[0] != "OLD-1" || task.Visits[0].Status != "open" ||
		task.Changes[0].Status != "open" || snapshot.Workflows[0].Digest != "abc" {
		t.Fatalf("decoded snapshot = %+v", snapshot)
	}
	for _, tt := range []struct{ from, to string }{
		{`"title":""`, `"title":null`},
		{`"title":""`, `"title":"","extra":0`},
		{`"customer_questions":0,`, ""},
		{`"OLD-1"`, "null"},
		{`"visits":[`, `"visits":[null,`},
		{`"outcome":"",`, ""},
		{`"outcome":""`, `"outcome":"","extra":0`},
		{`"rejected_requests":0`, `"rejected_requests":null`},
		{`"changes":[`, `"changes":[null,`},
		{`,"created_at":""`, ""},
		{`"created_at":""`, `"created_at":"","extra":0`},
		{`"version":"",`, ""},
		{`"version":""`, `"version":"","extra":0`},
		{`"digest":"abc"`, `"digest":null`},
	} {
		bad := strings.Replace(valid, tt.from, tt.to, 1)
		if err := json.Unmarshal([]byte(bad), &MetricsSnapshotResponse{}); err == nil {
			t.Errorf("accepted %q replaced with %q", tt.from, tt.to)
		}
	}
}
