package daemon

import (
	"encoding/json"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/paths"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/testutil"
)

func customerTask(t *testing.T, d *moduleDaemon, principal string) tasks.Task {
	t.Helper()
	raw, err := d.cl.Call("POST", "/api/tasks", map[string]any{"queue": "TASK", "title": "Created by " + principal})
	if err != nil {
		t.Fatal(err)
	}
	var task tasks.Task
	if err := json.Unmarshal(raw, &task); err != nil || task.Customer != principal || task.Author != principal {
		t.Fatalf("task for %s = %s, %v", principal, raw, err)
	}
	return task
}

func TestCustomerLoginRestartPreservesAuthorship(t *testing.T) {
	for _, mode := range []string{"", "off"} {
		for _, retention := range []string{"retained", "pruned"} {
			t.Run(retention+"/modules="+firstNonEmpty(mode, "default"), func(t *testing.T) {
				checkCustomerRestart(t, mode, retention)
			})
		}
	}
}

func checkCustomerRestart(t *testing.T, mode, retention string) {
	t.Helper()
	base := newModuleBase(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TARIBOY_BASE_DIR", base)
	t.Setenv("TARIBOY_RUNTIME_DIR", testutil.ShortDir(t))
	db := paths.New(base).DB()
	withStore(t, db, func(st *store.Store) {
		if err := st.ConfigSet(customerLoginKey, "customer"); err != nil {
			t.Fatal(err)
		}
		// Place the unrelated event first so pruning just this row expires cursor zero.
		if _, err := st.DB.Exec(`INSERT INTO module_events(type,agent,ts,data)
			VALUES ('agent.config_changed','gone','2026-12-01T00:00:00Z','{"field":"goal_enabled","enabled":false,"goal_config_revision":1}')`); err != nil {
			t.Fatal(err)
		}
	})
	opts := Options{Onboarding: "off"}
	first := startTasksDaemon(t, base, opts)
	first.createAgent(t, "worker", "context")
	task := customerTask(t, first, "user:customer")
	if _, err := first.cl.Call("POST", "/api/tasks/"+task.Key+"/comments", map[string]any{"body": "original"}); err != nil {
		t.Fatal(err)
	}
	for _, letter := range []map[string]any{
		{"to": "agent:worker", "subject": "from customer", "text": "hello"},
		{"as": "agent:worker", "to": "user:customer", "subject": "to customer", "text": "hello"},
	} {
		if _, err := first.cl.Call("POST", "/api/mail", letter); err != nil {
			t.Fatal(err)
		}
	}
	first.stop()
	withStore(t, db, func(st *store.Store) {
		if err := st.ConfigSet(customerLoginKey, " user:shared "); err != nil {
			t.Fatal(err)
		}
		if retention == "pruned" {
			if _, err := st.DB.Exec(`DELETE FROM module_events WHERE type='agent.config_changed'`); err != nil {
				t.Fatal(err)
			}
		}
	})
	if mode == "off" {
		d := startTasksAtReady(t, base, tasksModuleBinaries(t), Options{Modules: "off", Onboarding: "off"})
		waitAnswer(t, d.p.Socket(), "GET", "/api/task-queues", 404, "not_found")
		d.stop()
	}
	second := startTasksDaemon(t, base, opts)
	customerTask(t, second, "user:shared")
	if _, err := second.cl.Call("POST", "/api/mail", map[string]any{"as": "agent:worker", "to": "user:shared", "subject": "new mail", "text": "hello"}); err != nil {
		t.Fatal(err)
	}
	second.stop()
	private := openTasksDB(t, base)
	for _, query := range []string{
		`SELECT customer FROM tasks WHERE task_key=?`,
		`SELECT author FROM tasks WHERE task_key=?`,
		`SELECT author FROM task_comments WHERE task_id=(SELECT id FROM tasks WHERE task_key=?)`,
		`SELECT group_concat(DISTINCT actor) FROM task_events WHERE task_id=(SELECT id FROM tasks WHERE task_key=?)`,
	} {
		var got string
		if err := private.QueryRow(query, task.Key).Scan(&got); err != nil || got != "user:customer" {
			t.Errorf("%s = %q, %v", query, got, err)
		}
	}
	withStore(t, db, func(st *store.Store) {
		for subject, want := range map[string]string{
			"from customer": "user:customer>agent:worker",
			"to customer":   "agent:worker>user:customer",
			"new mail":      "agent:worker>user:shared",
		} {
			var got string
			if err := st.DB.QueryRow(`SELECT sender || '>' || recipient FROM mail WHERE subject=?`, subject).Scan(&got); err != nil || got != want {
				t.Errorf("%s addresses = %q, %v, want %q", subject, got, err, want)
			}
		}
	})
}
