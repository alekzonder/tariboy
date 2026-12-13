package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/testutil"
)

func TestRestoreDuringIteration(t *testing.T) {
	// Sequential because the daemon and the stub harness read the environment.
	t.Run("standard", func(t *testing.T) { checkRestoreDuringIteration(t, "") })
	t.Run("off", func(t *testing.T) { checkRestoreDuringIteration(t, "off") })
}

func checkRestoreDuringIteration(t *testing.T, modules string) {
	base, runtime := newEndBase(t), testutil.ShortDir(t)
	t.Setenv("TARIBOY_BASE_DIR", base)
	t.Setenv("TARIBOY_RUNTIME_DIR", runtime)
	t.Setenv("TARIBOY_HTTP_ADDR", "127.0.0.1:0")
	t.Setenv("TARIBOY_STUB_HARNESS", "/usr/bin/true")
	sp := &endSpawner{steps: []spawnStep{{end: spawnHold}, {end: spawnDone}}}
	d := startEndDaemon(t, base, sp, Options{Modules: modules, runtimeDir: runtime})
	d.worker(t, "worker")
	exec := func() {
		t.Helper()
		if _, err := d.cl.Call("POST", "/api/agents/worker/exec", map[string]any{}); err != nil {
			t.Fatal(err)
		}
	}
	exec()
	id := sp.iteration(t, 0)
	const identity = "SELECT incarnation FROM agent_identities WHERE name='worker'"
	const status = "SELECT status FROM iterations WHERE id=?"
	old := d.value(t, identity)
	sock := toolsSocket(d.p, "worker")
	original, err := os.Stat(sock)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(d.p.AgentsDir(), "worker", "CONTEXT.md")
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("archive")
	archive := filepath.Join(base, "backup.tar.gz")
	if _, err := d.cl.Call("POST", "/api/backup", map[string]any{"target": "worker", "output": archive}); err != nil {
		t.Fatal(err)
	}
	write("live")
	restore := func() (int, string) {
		return unixCall(t, d.p.Socket(), "POST", "/api/restore", fmt.Sprintf(`{"file":%q,"force":true}`, archive))
	}
	refused := func(reason string) {
		t.Helper()
		code, body := restore()
		if code != 400 || !strings.Contains(body, "restore_failed") || !strings.Contains(body, reason) {
			t.Fatalf("restore = %d %s, want 400 restore_failed with %q", code, body, reason)
		}
		if old == "" || d.value(t, identity) != old || d.value(t, status, id) != "running" {
			t.Fatal("refusal changed the owner or running iteration")
		}
		if data, err := os.ReadFile(file); err != nil || string(data) != "live" {
			t.Fatalf("live file after refusal: %q, %v", data, err)
		}
		if got, err := os.Stat(sock); err != nil || !os.SameFile(got, original) {
			t.Fatalf("tools socket replaced during refusal: %v", err)
		}
	}
	d.sql(t, "INSERT INTO task_queues(prefix,name,created_at,updated_at) VALUES ('DAO','DAO','t','t')")
	d.sql(t, "INSERT INTO task_agent_pools(id,queue_prefix,name,created_at,updated_at) VALUES (1,'DAO','developers','t','t')")
	d.sql(t, "INSERT INTO task_agent_pool_members(pool_id,agent,position) VALUES (1,'worker',0)")
	refused("FOREIGN KEY")
	d.sql(t, "DELETE FROM task_agent_pool_members WHERE pool_id=1")
	refused("retry")

	sp.release()
	d.awaitEnd(t, id)
	// The close callback may still be running when the terminal row appears.
	var code int
	var body string
	if !testutil.WaitFor(5*time.Second, func() bool {
		code, body = restore()
		return code != 400 || !strings.Contains(body, "retry")
	}) || code != 200 {
		t.Fatalf("retry restore = %d %s", code, body)
	}
	if got := d.value(t, identity); got == "" || got == old || d.value(t, status, id) != "running" {
		t.Fatal("restore did not replace the agent with the same running history")
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "archive" {
		t.Fatalf("restored file: %q, %v", data, err)
	}
	exec()
	if next := sp.iteration(t, 1); next == id || d.awaitEnd(t, next) != "done" {
		t.Fatalf("manual exec after replacement did not finish a fresh iteration: %s", next)
	}
}
