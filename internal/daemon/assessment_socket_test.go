package daemon

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/assessment"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
)

func TestTaskAssessmentOverAgentSocket(t *testing.T) {
	// The stub harness is set through the environment.
	t.Setenv("TARIBOY_STUB_HARNESS", "/usr/bin/true")
	base := testutil.ShortDir(t)
	storetest.Seed(t, paths.New(base).DB())
	buildBasicImage(t, filepath.Join(base, "images"), "assessments")
	sp := &endSpawner{}
	d := startEndDaemon(t, base, sp, Options{runtimeDir: testutil.ShortDir(t)})
	d.createAgent(t, "judge", "context,assessments")
	waitGoalOwner(t, d.p.Socket(), "judge")
	if _, err := d.cl.Call("POST", "/api/agents/judge/start", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := d.cl.Call("POST", "/api/agents/judge/exec", map[string]any{"prompt": "review"}); err != nil {
		t.Fatal(err)
	}
	iteration := sp.iteration(t, 0)
	d.flexibleQueue(t)
	task := d.task(t, map[string]any{"queue": "FLEX", "title": "Work", "assignee": "judge"})
	if _, err := d.tasksDB.Exec(`INSERT INTO task_key_aliases(old_key, task_id, created_at)
		SELECT 'FLEX-old', id, created_at FROM tasks WHERE task_key = ?`, task.Key); err != nil {
		t.Fatal(err)
	}

	add := func(key string) (int, string) {
		body := fmt.Sprintf(`{"rubric_version":"r/1","iteration_id":%q,"task_key":%q,"summary":"Reviewed",
			"axes":[{"axis":"image_process","verdict":"not_applicable"},
				{"axis":"role","verdict":"not_applicable"},{"axis":"task_fit","verdict":"not_applicable"}]}`, iteration, key)
		return unixCall(t, toolsSocket(d.p, "judge"), "POST", "/tools/assessment/add", body)
	}
	status, raw := add("FLEX-old")
	var response struct {
		Result assessment.AssessmentShowResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(raw), &response); status != http.StatusOK || err != nil {
		t.Fatalf("add with alias = %d %s (%v)", status, raw, err)
	}
	record := response.Result.Assessment
	if record.ID == "" || record.TaskKey != task.Key || record.AssessorAgent != "judge" || record.SubjectAgent != "judge" {
		t.Fatalf("assessment = %+v", record)
	}
	if status, raw := add("FLEX-missing"); status != http.StatusBadRequest || !strings.Contains(raw, "invalid_assessment") {
		t.Fatalf("add with unknown key = %d %s", status, raw)
	}
	if n := d.value(t, `SELECT COUNT(*) FROM assessments`); n != "1" {
		t.Fatalf("assessment rows = %s; want 1", n)
	}
}
