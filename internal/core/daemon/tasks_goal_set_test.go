package daemon

// POST /tools/goal/set, an agent's mid-iteration Goal selection, called on
// the agent's tools socket of a started daemon (the real loop with a spawner
// that holds the iteration open, the real AI proxy lease, the supervised tasks
// module, the real task service and Goal store). The test does not know which
// side serves the route: its golden files were written from the core's
// handler, and the route must answer the same once the tasks module serves
// it. A golden file that changes is a regression, not a file to update.
//
// Not parallel: t.Setenv points the stub harness at /usr/bin/true.

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/aiproxy"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/testutil"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

var updateGoalSetGolden = flag.Bool("update-goalset-golden", false,
	"rewrite testdata/goalset/*.golden from the answers of POST /tools/goal/set")

// goalSetDaemon is an endDaemon with the AI proxy, whose leases a case
// labels or revokes, and the task keys of the cases by their golden name.
type goalSetDaemon struct {
	*endDaemon
	proxy *aiproxy.Proxy
	names map[string]string // task key -> <name> in the golden files
}

func startGoalSetDaemon(t *testing.T) *goalSetDaemon {
	t.Helper()
	base := testutil.ShortDir(t)
	storetest.Seed(t, paths.New(base).DB())
	images := filepath.Join(base, "images")
	buildBasicImage(t, images, "tasks", "goal")
	buildTestImage(t, images, "nogoal", "tasks")
	var px atomic.Pointer[aiproxy.Proxy]
	d := startEndDaemon(t, base, &endSpawner{}, Options{onProxy: func(p *aiproxy.Proxy) { px.Store(p) }})
	for _, q := range []string{"FLEX", "ROOTQ", "WORKQ", "HIDQ"} {
		if _, err := d.cl.Call("POST", "/api/task-queues", map[string]any{"prefix": q, "name": q}); err != nil {
			t.Fatal(err)
		}
	}
	return &goalSetDaemon{endDaemon: d, proxy: px.Load(), names: map[string]string{}}
}

// agent creates and starts the agent name of image with its capabilities.
// It runs no iteration: the agent is not interactive and has no letters.
func (d *goalSetDaemon) agent(t *testing.T, name, image, capabilities string) {
	t.Helper()
	if _, err := d.cl.Call("POST", "/api/agents", map[string]any{
		"name": name, "image": image, "harness": "stub", "capabilities": capabilities, "interactive": false,
	}); err != nil {
		t.Fatalf("create agent %s: %v", name, err)
	}
	waitGoalOwner(t, d.p.Socket(), name)
	if _, err := d.cl.Call("POST", "/api/agents/"+name+"/start", nil); err != nil {
		t.Fatal(err)
	}
}

// goalAgent is agent with the image basic:latest, which has goal.
func (d *goalSetDaemon) goalAgent(t *testing.T, name string) {
	t.Helper()
	d.agent(t, name, "basic:latest", "context,tasks,goal")
}

// iterate runs an iteration of name, held open by the spawner, and returns
// its id once it runs with a live AI lease.
func (d *goalSetDaemon) iterate(t *testing.T, name string) string {
	t.Helper()
	if _, err := d.cl.Call("POST", "/api/agents/"+name+"/exec", map[string]any{"prompt": "work"}); err != nil {
		t.Fatal(err)
	}
	var id string
	if !testutil.WaitFor(20*time.Second, func() bool {
		id = d.value(t, `SELECT id FROM iterations WHERE agent = ? AND status = 'running'`, name)
		if id == "" || !d.started(id) {
			return false
		}
		_, ok := d.lease(t, id)
		return ok
	}) {
		t.Fatalf("no iteration of %s runs with a lease", name)
	}
	return id
}

// started reports whether the spawner started iteration id.
func (d *goalSetDaemon) started(id string) bool {
	d.sp.mu.Lock()
	defer d.sp.mu.Unlock()
	for _, got := range d.sp.ids {
		if got == id {
			return true
		}
	}
	return false
}

// lease is the attribution of the live AI lease of iteration id, as the
// proxy persists it.
func (d *goalSetDaemon) lease(t *testing.T, id string) (aiproxy.Attribution, bool) {
	t.Helper()
	raw, err := os.ReadFile(d.p.ProxyHandoffFile())
	if err != nil {
		if os.IsNotExist(err) {
			return aiproxy.Attribution{}, false
		}
		t.Fatal(err)
	}
	var state struct {
		Tokens map[string]aiproxy.Attribution `json:"tokens"`
	}
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	for _, a := range state.Tokens {
		if a.Iteration == id {
			return a, true
		}
	}
	return aiproxy.Attribution{}, false
}

// named creates a task through the operator API and names it in the golden
// files.
func (d *goalSetDaemon) named(t *testing.T, name string, body map[string]any) string {
	t.Helper()
	task := d.task(t, body)
	d.names[task.Key] = "<" + name + ">"
	return task.Key
}

// settle waits until the Goal reconciler leaves the stored Goal of name at
// want, so the stored Goal a case records is not a race with it.
func (d *goalSetDaemon) settle(t *testing.T, name, want string) {
	t.Helper()
	if !testutil.WaitFor(20*time.Second, func() bool { return d.storedGoal(t, name) == want }) {
		t.Fatalf("stored Goal of %s = %q; want %q", name, d.storedGoal(t, name), want)
	}
}

func (d *goalSetDaemon) storedGoal(t *testing.T, name string) string {
	t.Helper()
	return d.value(t, `SELECT current_goal_task_key FROM agents WHERE name = ?`, name)
}

// set calls POST /tools/goal/set on the tools socket of name with body and
// returns the status line and the body.
func (d *goalSetDaemon) set(t *testing.T, name, body string) (string, string) {
	t.Helper()
	resp, err := unixClient(toolsSocket(d.p, name)).Post("http://agent/tools/goal/set", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.Status, strings.TrimRight(string(raw), "\n")
}

// end lets iteration id of name end and returns the focus key its
// iteration.finished event carries.
func (d *goalSetDaemon) end(t *testing.T, id string) string {
	t.Helper()
	d.sp.mu.Lock()
	for i, path := range d.sp.held {
		if filepath.Base(filepath.Dir(path)) == id {
			if err := os.WriteFile(path, []byte(`{"exit_code":0}`), 0o600); err != nil {
				t.Error(err)
			}
			d.sp.held = append(d.sp.held[:i], d.sp.held[i+1:]...)
			break
		}
	}
	d.sp.mu.Unlock()
	d.awaitEnd(t, id)
	return d.value(t, `SELECT json_extract(data, '$.focus_key') FROM module_events WHERE type = ? AND json_extract(data, '$.iteration') = ?`,
		modproto.EventIterationFinished, id)
}

// goalSetRecord is what a case records: the call, the answer and the three
// effects (the stored Goal, the lease labels, the focus key).
type goalSetRecord struct {
	request, status, body, stored, lease, focus string
}

// record calls the route for name with body and records the answer and the
// effects. iteration is the running iteration of name ("" for none); with
// end it ends after the call so its focus key can be read, without it the
// iteration goes on to a later case of the same agent.
func (d *goalSetDaemon) record(t *testing.T, name, iteration string, end bool, body string) goalSetRecord {
	t.Helper()
	rec := goalSetRecord{request: body, lease: "no iteration", focus: "no iteration"}
	rec.status, rec.body = d.set(t, name, body)
	rec.stored = d.storedGoal(t, name)
	if iteration == "" {
		return rec
	}
	if a, ok := d.lease(t, iteration); ok {
		rec.lease = fmt.Sprintf("task_id=%q epic_id=%q", a.TaskID, a.EpicID)
	} else {
		rec.lease = "no live lease"
	}
	rec.focus = "read after a later case"
	if end {
		rec.focus = fmt.Sprintf("%q", d.end(t, iteration))
	}
	return rec
}

// text is the golden text of rec, with the task keys replaced by their names.
func (d *goalSetDaemon) text(rec goalSetRecord) string {
	out := fmt.Sprintf("request: %s\nstatus: %s\nbody: %s\nstored goal: %q\nlease: %s\nfocus key: %s\n",
		rec.request, rec.status, rec.body, rec.stored, rec.lease, rec.focus)
	keys := make([]string, 0, len(d.names))
	for k := range d.names {
		keys = append(keys, k)
	}
	// The longest key first, so a key that prefixes another is not replaced
	// inside it.
	sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
	for _, k := range keys {
		out = strings.ReplaceAll(out, k, d.names[k])
	}
	return out
}

// check compares rec with testdata/goalset/<file>.golden, or writes it under
// -update-goalset-golden.
func (d *goalSetDaemon) check(t *testing.T, file string, rec goalSetRecord) {
	t.Helper()
	got := d.text(rec)
	path := filepath.Join("testdata", "goalset", file+".golden")
	if *updateGoalSetGolden {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s:\ngot:\n%s\nwant:\n%s", path, got, want)
	}
}

func keyBody(key string) string { return `{"key":"` + key + `"}` }

// TestGoalSetGolden pins every answer of POST /tools/goal/set and its
// effects. The cases share one daemon; each has its own agent.
func TestGoalSetGolden(t *testing.T) {
	t.Setenv("TARIBOY_STUB_HARNESS", "/usr/bin/true")
	d := startGoalSetDaemon(t)

	// 1. No running iteration. The agent has no task: a letter would wake
	// an iteration.
	d.goalAgent(t, "idle")
	d.check(t, "01-no-iteration", d.record(t, "idle", "", false, keyBody("FLEX-NOPE")))

	// 2. An empty key, a key of spaces, a body that is not JSON, and an
	// empty key without an iteration: the key is checked first.
	d.check(t, "02c-empty-key-no-iteration", d.record(t, "idle", "", false, `{"key":""}`))
	d.goalAgent(t, "blank")
	blank := d.iterate(t, "blank")
	d.check(t, "02a-empty-key", d.record(t, "blank", blank, false, `{"key":""}`))
	d.check(t, "02d-bad-json", d.record(t, "blank", blank, false, `{"key":`))
	d.check(t, "02b-spaces-key", d.record(t, "blank", blank, true, `{"key":"   "}`))

	// 3. A task that does not exist.
	d.goalAgent(t, "ghost")
	ghost := d.iterate(t, "ghost")
	d.check(t, "03-not-found", d.record(t, "ghost", ghost, true, keyBody("FLEX-NOPE")))

	// 4. A task the agent reads only as a former workflow holder.
	d.goalAgent(t, "former")
	formerIter := d.iterate(t, "former")
	formerTask := d.named(t, "former-task", map[string]any{"queue": "HIDQ", "title": "Held once"})
	if _, err := d.tasksDB.Exec(`INSERT INTO task_workflow_holders(task_id, pool, agent, dispatched_at)
		SELECT id, 'devs', 'former', '2026-12-01T00:00:00Z' FROM tasks WHERE task_key = ?`, formerTask); err != nil {
		t.Fatal(err)
	}
	d.check(t, "04-former-holder", d.record(t, "former", formerIter, true, keyBody(formerTask)))

	// 5. The agent's Goal is disabled.
	d.goalAgent(t, "nogoal")
	d.sql(t, `UPDATE agents SET goal_enabled = 0 WHERE name = 'nogoal'`)
	nogoalIter := d.iterate(t, "nogoal")
	nogoalTask := d.named(t, "disabled-task", map[string]any{"queue": "FLEX", "title": "Disabled", "assignee": "nogoal"})
	d.check(t, "05-goal-disabled", d.record(t, "nogoal", nogoalIter, true, keyBody(nogoalTask)))

	// 6. A task that is not active: done.
	d.goalAgent(t, "closer")
	closerIter := d.iterate(t, "closer")
	doneTask := d.named(t, "done-task", map[string]any{"queue": "FLEX", "title": "Done", "assignee": "closer"})
	d.settle(t, "closer", doneTask)
	revision, err := strconv.ParseInt(tasksValue(t, d.tasksDB, `SELECT revision FROM tasks WHERE task_key = ?`, doneTask), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.cl.Call("POST", "/api/tasks/"+doneTask+"/complete", map[string]any{"revision": revision}); err != nil {
		t.Fatal(err)
	}
	d.settle(t, "closer", "")
	d.check(t, "06-not-active", d.record(t, "closer", closerIter, true, keyBody(doneTask)))

	// 7. Another Goal is already set.
	d.goalAgent(t, "busy")
	busyIter := d.iterate(t, "busy")
	first := d.named(t, "set-goal", map[string]any{"queue": "FLEX", "title": "First", "assignee": "busy", "priority": "P1"})
	other := d.named(t, "other-task", map[string]any{"queue": "FLEX", "title": "Other", "assignee": "busy", "priority": "P3"})
	d.settle(t, "busy", first)
	d.check(t, "07-goal-already-set", d.record(t, "busy", busyIter, true, keyBody(other)))

	// 8. The iteration's lease already carries another task.
	d.goalAgent(t, "labelled")
	labelledIter := d.iterate(t, "labelled")
	labelledTask := d.named(t, "labelled-task", map[string]any{"queue": "FLEX", "title": "Labelled", "assignee": "labelled"})
	d.settle(t, "labelled", labelledTask)
	if n := d.proxy.UpdateTask(labelledIter, "LETTER-1", "LETTER-1"); n != 1 {
		t.Fatalf("label the lease of %s: %d leases", labelledIter, n)
	}
	d.check(t, "08-lease-labelled", d.record(t, "labelled", labelledIter, true, keyBody(labelledTask)))

	// 9. No live lease.
	d.goalAgent(t, "leaseless")
	leaselessIter := d.iterate(t, "leaseless")
	leaselessTask := d.named(t, "leaseless-task", map[string]any{"queue": "FLEX", "title": "Leaseless", "assignee": "leaseless"})
	d.settle(t, "leaseless", leaselessTask)
	d.proxy.RevokeIteration(leaselessIter)
	d.check(t, "09-no-live-lease", d.record(t, "leaseless", leaselessIter, true, keyBody(leaselessTask)))

	// 10. Success for a root task.
	d.goalAgent(t, "rooted")
	rootedIter := d.iterate(t, "rooted")
	root := d.named(t, "root", map[string]any{"queue": "FLEX", "title": "Root", "assignee": "rooted"})
	d.settle(t, "rooted", root)
	d.check(t, "10-root", d.record(t, "rooted", rootedIter, true, keyBody(root)))

	// 11. Success for a task under a parent the agent cannot see: the
	// answer hides the root, the lease carries it.
	d.goalAgent(t, "leaf")
	leafIter := d.iterate(t, "leaf")
	hiddenRoot := d.named(t, "hidden-root", map[string]any{"queue": "ROOTQ", "title": "Project"})
	hiddenParent := d.named(t, "hidden-parent", map[string]any{"queue": "ROOTQ", "title": "Parent", "parent_key": hiddenRoot})
	leaf := d.named(t, "leaf", map[string]any{"queue": "WORKQ", "title": "Order", "parent_key": hiddenParent, "assignee": "leaf"})
	d.settle(t, "leaf", leaf)
	d.check(t, "11-hidden-root", d.record(t, "leaf", leafIter, true, keyBody(leaf)))

	// 12. The same Goal chosen again in the same iteration.
	d.goalAgent(t, "again")
	againIter := d.iterate(t, "again")
	againTask := d.named(t, "again-task", map[string]any{"queue": "FLEX", "title": "Again", "assignee": "again"})
	d.settle(t, "again", againTask)
	if status, body := d.set(t, "again", keyBody(againTask)); status != "200 OK" {
		t.Fatalf("first selection = %s %s", status, body)
	}
	d.check(t, "12-same-goal-again", d.record(t, "again", againIter, true, keyBody(againTask)))

	// 13. An agent without the goal capability.
	d.agent(t, "plain", "nogoal:latest", "context,tasks")
	d.check(t, "13-no-capability", d.record(t, "plain", "", false, keyBody(root)))
}
