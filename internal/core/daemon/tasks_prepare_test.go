package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/aiproxy"
	"github.com/alekzonder/tariboy/internal/core/paths"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
)

// TestAnIterationGetsItsFocusFromTheTasksModule runs one iteration of an
// agent whose Goal is a task, through a started daemon with the supervised
// tasks module: the loop asks iteration.prepare, and the iteration's
// prompt.md holds the module's Goal section with the task's key and title
// and the mode line flexible, and its AI lease carries task_id = the key.
//
// Not parallel: t.Setenv points the stub harness at /usr/bin/true.
func TestAnIterationGetsItsFocusFromTheTasksModule(t *testing.T) {
	t.Setenv("TARIBOY_STUB_HARNESS", "/usr/bin/true")
	base := testutil.ShortDir(t)
	storetest.Seed(t, paths.New(base).DB())
	buildBasicImage(t, filepath.Join(base, "images"), "tasks")
	spawner := &captureSpawner{fired: make(chan struct{}), holdResult: true}
	d := startTasksDaemon(t, base, workerOptions(t, base, Options{Spawner: spawner}))
	t.Cleanup(func() { _ = spawner.finish() })

	d.createAgent(t, "worker", "context,tasks")
	waitGoalOwner(t, d.p.Socket(), "worker")
	if _, err := d.cl.Call("POST", "/api/task-queues", map[string]any{"prefix": "FLEX", "name": "Flexible"}); err != nil {
		t.Fatal(err)
	}
	const title = "Write the release notes"
	raw, err := d.cl.Call("POST", "/api/tasks", map[string]any{"queue": "FLEX", "title": title, "assignee": "worker"})
	if err != nil {
		t.Fatal(err)
	}
	var task struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(raw, &task); err != nil || task.Key == "" {
		t.Fatalf("create task = %s (%v)", raw, err)
	}
	if _, err := d.cl.Call("POST", "/api/agents/worker/start", nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-spawner.fired:
	case <-time.After(20 * time.Second):
		t.Fatal("the iteration never spawned")
	}

	spawner.mu.Lock()
	iterDir := spawner.iterDir
	spawner.mu.Unlock()
	body, err := os.ReadFile(filepath.Join(iterDir, "PROMPT.md"))
	if err != nil {
		t.Fatal(err)
	}
	prompt := string(body)
	for _, want := range []string{
		"\n\nIteration mode: `flexible`. The goal task has no workflow: your image instructions set the process.\n\n",
		"\n\n## Goal\n\n",
		"key: " + task.Key + "\ntitle: " + title + "\n",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt.md misses %q:\n%s", want, prompt)
		}
	}
	if strings.Index(prompt, "key: "+task.Key) < strings.Index(prompt, "\n\n## Goal\n\n") {
		t.Fatalf("the task is not in the Goal section:\n%s", prompt)
	}

	baseURL := spawner.envMap(t)["ANTHROPIC_BASE_URL"]
	_, token, ok := strings.Cut(baseURL, "/_tariboy/")
	if !ok || token == "" {
		t.Fatalf("ANTHROPIC_BASE_URL = %q; want a tokenized proxy URL", baseURL)
	}
	leases, err := aiproxy.OpenTokenRegistry(paths.New(base).ProxyHandoffFile(), nil)
	if err != nil {
		t.Fatal(err)
	}
	lease, ok := leases.Resolve(token)
	if !ok || lease.TaskID != task.Key || lease.EpicID != task.Key {
		t.Fatalf("lease = %+v, %v; want task_id and epic_id %s", lease, ok, task.Key)
	}
}
