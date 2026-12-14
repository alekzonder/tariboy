package daemon

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/paths"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/modules/assessments/assessment"
	"github.com/alekzonder/tariboy/internal/testutil"
)

// Only these tests need the additional sibling. Keep the shared Tasks
// executable directory immutable and start from an isolated installation.
func assessmentBinaries(t *testing.T, withTasks bool) string {
	t.Helper()
	dir := t.TempDir()
	build := exec.Command("go", "build", "-o", dir+string(filepath.Separator), "github.com/alekzonder/tariboy/cmd/tariboy-module-assessments")
	build.Dir = tasksBuildDir
	build.Env = append(os.Environ(), "HOME="+testutil.RealHome())
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build assessments: %v\n%s", err, out)
	}
	if withTasks {
		for _, name := range []string{"tariboy-module-tasks", "tariboy-tasks"} {
			if err := os.Link(filepath.Join(tasksModuleBinaries(t), name), filepath.Join(dir, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	return dir
}

func startAssessmentDaemon(t *testing.T, base, dir string, withTasks bool) *endDaemon {
	t.Helper()
	sp := &endSpawner{db: paths.New(base).DB()}
	opts := workerOptions(t, base, Options{Spawner: sp})
	d := &endDaemon{moduleDaemon: startTasksAtReady(t, base, dir, opts), sp: sp}
	t.Cleanup(sp.release)
	if withTasks {
		waitAnswer(t, d.p.Socket(), "GET", "/api/task-queues", 200, `"queues"`)
		d.tasksDB = openTasksDB(t, base)
	}
	if code, raw := unixCall(t, d.p.Socket(), "GET", "/api/assessments", ""); code == 404 {
		t.Fatalf("provider missing at ready: %s", raw)
	}
	waitAnswer(t, d.p.Socket(), "GET", "/api/assessments", 200, `"assessments"`)
	return d
}

func (d *endDaemon) startJudge(t *testing.T) string {
	t.Helper()
	if _, err := d.cl.Call("POST", "/api/agents", map[string]any{
		"name": "judge", "image": "basic:latest", "harness": "stub", "interactive": false,
	}); err != nil {
		t.Fatal(err)
	}
	if d.tasksDB != nil {
		waitGoalOwner(t, d.p.Socket(), "judge")
	}
	d.startWorker(t, "judge")
	if _, err := d.cl.Call("POST", "/api/agents/judge/exec", map[string]any{"prompt": "review"}); err != nil {
		t.Fatal(err)
	}
	return d.sp.iteration(t, 0)
}

func TestTaskAssessmentOverAgentSocket(t *testing.T) {
	// The stub harness is set through the environment.
	t.Setenv("TARIBOY_STUB_HARNESS", "/usr/bin/true")
	base := testutil.ShortDir(t)
	storetest.Seed(t, paths.New(base).DB())
	buildBasicImage(t, filepath.Join(base, "images"), "assessments")
	d := startAssessmentDaemon(t, base, assessmentBinaries(t, true), true)
	iteration := d.startJudge(t)
	d.flexibleQueue(t)
	task := d.task(t, map[string]any{"queue": "FLEX", "title": "Work", "assignee": "judge"})
	if _, err := d.tasksDB.Exec(`INSERT INTO task_key_aliases(old_key, task_id, created_at)
		SELECT 'FLEX-old', id, created_at FROM tasks WHERE task_key = ?`, task.Key); err != nil {
		t.Fatal(err)
	}

	status, raw := d.addAssessment(t, iteration, "FLEX-old")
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
	if status, raw := d.addAssessment(t, iteration, "FLEX-missing"); status != http.StatusBadRequest || !strings.Contains(raw, "invalid_assessment") {
		t.Fatalf("add with unknown key = %d %s", status, raw)
	}
	if _, err := d.cl.Call("GET", "/api/metrics/tasks/"+task.Key, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := d.cl.Call("POST", "/api/plugins/assessments/disable", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := d.cl.Call("GET", "/api/tasks/"+task.Key, nil); err != nil {
		t.Fatalf("disabling assessments disrupted Tasks: %v", err)
	}
}

func (d *endDaemon) addAssessment(t *testing.T, iteration, key string) (int, string) {
	t.Helper()
	body := fmt.Sprintf(`{"assessor_agent":"spoof","rubric_version":"r/1","iteration_id":%q,"task_key":%q,"summary":"Reviewed",
			"axes":[{"axis":"image_process","verdict":"not_applicable"},
				{"axis":"role","verdict":"not_applicable"},{"axis":"task_fit","verdict":"not_applicable"}]}`, iteration, key)
	return unixCall(t, toolsSocket(d.p, "judge"), "POST", "/tools/assessment/add", body)
}

func checkAssessmentRoutes(t *testing.T, d *moduleDaemon, want int, code string) {
	t.Helper()
	for _, path := range []string{"/api/assessments", "/api/assessments/as-1", "/api/metrics", "/api/metrics/tasks/DEV-1"} {
		if status, raw := unixCall(t, d.p.Socket(), "GET", path, ""); status != want || !strings.Contains(raw, code) {
			t.Errorf("%s = %d %s, want %d %s", path, status, raw, want, code)
		}
	}
}

func TestAssessmentAbsentAtBoot(t *testing.T) {
	_, dir := writeBundledFakeModule(t, strings.Replace(fakeModuleManifest, `"name": "fake"`, `"name": "assessments"`, 1))
	d := startTasksAtReady(t, newModuleBase(t), dir, Options{})
	checkAssessmentRoutes(t, d, 404, "not_found")
	if code, raw := unixCall(t, d.p.Socket(), "GET", "/api/fake/ping", ""); code != 404 {
		t.Errorf("discovered a module under a reserved name: %d %s", code, raw)
	}
	d.stop()
	off := startTasksAtReady(t, newModuleBase(t), assessmentBinaries(t, false), Options{Modules: "off"})
	checkAssessmentRoutes(t, off, 404, "not_found")
}

func checkAssessmentReader(t *testing.T, d *endDaemon, id string) {
	t.Helper()
	sock := toolsSocket(d.p, "reader")
	for _, path := range []string{"/tools/assessment/ls", "/tools/assessment/show/" + id} {
		waitAnswer(t, sock, "GET", path, 200, id)
	}
	if status, raw := unixCall(t, sock, "POST", "/tools/assessment/add", "{}"); status != 404 || !strings.Contains(raw, "plugin_disabled") {
		t.Fatalf("ungranted write = %d %s", status, raw)
	}
}

func TestAssessmentWithoutTasks(t *testing.T) {
	t.Setenv("TARIBOY_STUB_HARNESS", "/usr/bin/true")
	base := testutil.ShortDir(t)
	storetest.Seed(t, paths.New(base).DB())
	buildBasicImage(t, filepath.Join(base, "images"), "assessments")
	buildTestImage(t, filepath.Join(base, "images"), "read-only")
	dir := assessmentBinaries(t, false)
	d := startAssessmentDaemon(t, base, dir, false)
	iteration := d.startJudge(t)
	status, raw := d.addAssessment(t, iteration, "")
	var response struct {
		Result assessment.AssessmentShowResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(raw), &response); err != nil || status != 200 {
		t.Fatalf("iteration-only add = %d %s (%v)", status, raw, err)
	}
	record := response.Result.Assessment
	if record.ID == "" || record.AssessorAgent != "judge" || record.IterationID != iteration {
		t.Fatalf("assessment = %+v", record)
	}
	if status, raw := d.addAssessment(t, iteration, "DEV-1"); status != 503 || !strings.Contains(raw, "module_unavailable") {
		t.Fatalf("task add = %d %s", status, raw)
	}
	if _, err := d.cl.Call("GET", "/api/metrics", nil); err != nil {
		t.Fatal(err)
	}
	if status, raw := unixCall(t, d.p.Socket(), "GET", "/api/metrics/tasks/DEV-1", ""); status != 503 || !strings.Contains(raw, "module_unavailable") {
		t.Fatalf("task metrics = %d %s", status, raw)
	}
	d.sp.release()
	d.awaitEnd(t, iteration)
	if _, err := d.cl.Call("DELETE", "/api/agents/judge?force=true&purge=true", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := d.cl.Call("POST", "/api/agents", map[string]any{
		"name": "reader", "image": "read-only:latest", "harness": "stub", "interactive": false,
	}); err != nil {
		t.Fatal(err)
	}
	d.startWorker(t, "reader")
	checkAssessmentReader(t, d, record.ID)
	if _, err := d.cl.Call("POST", "/api/plugins/assessments/disable", nil); err != nil {
		t.Fatal(err)
	}
	checkAssessmentRoutes(t, d.moduleDaemon, 404, "not_found")
	waitAnswer(t, toolsSocket(d.p, "reader"), "GET", "/tools/assessment/ls", 503, "module_unavailable")
	if _, err := d.cl.Call("POST", "/api/plugins/assessments/enable", nil); err != nil {
		t.Fatal(err)
	}
	checkAssessmentReader(t, d, record.ID)
	if got := d.value(t, "SELECT COUNT(*) FROM sqlite_schema WHERE name='assessments'"); got != "0" {
		t.Fatalf("core contains %s assessments tables", got)
	}
	d.stop()
	ageAssessment(t, d.p, record.ID)

	d = startAssessmentDaemon(t, base, dir, false)
	d.startWorker(t, "reader")
	checkAssessmentReader(t, d, record.ID)
	waitAnswer(t, d.p.Socket(), "GET", "/api/assessments/"+record.ID, 200, iteration)
	res := runMaintenance(t, d.p.Socket())
	if res.Error != "" || res.Deleted["assessments"] != 1 {
		t.Fatalf("nightly = %+v", res)
	}
	waitAnswer(t, d.p.Socket(), "GET", "/api/assessments/"+record.ID, 404, "not_found")
	if matches, err := filepath.Glob(filepath.Join(filepath.Dir(res.Backup), "modules", "assessments-*", "assessments.db")); err != nil || len(matches) != 1 {
		t.Fatalf("private assessment backups = %v, %v", matches, err)
	}
	d.stop()

	broken := startTasksAtReady(t, base, t.TempDir(), Options{})
	checkAssessmentRoutes(t, broken, 503, "module_unavailable")
}

func ageAssessment(t *testing.T, p paths.Paths, id string) {
	t.Helper()
	db := existingTasksDB(t, filepath.Join(p.PluginsDir(), "assessments", "workdir", "assessments.db"))
	if _, err := db.Exec("UPDATE assessments SET created_at='2000-01-01T00:00:00Z' WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}
