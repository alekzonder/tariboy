package tasks_test

import (
	"database/sql"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/taskstest"
)

var cleanupNow = time.Date(2026, 9, 24, 3, 0, 0, 11, time.UTC)
var cleanupCutoff = cleanupNow.AddDate(0, 0, -90)

func cleanupService(t *testing.T) (*tasks.Service, *sql.DB) {
	t.Helper()
	db := taskstest.Open(t).DB
	return tasks.NewService(db, "customer", nil), db
}

func cleanupExec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func cleanupCount(t *testing.T, db *sql.DB, q string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

func cleanupTime(daysAgo int) string {
	return store.FormatTime(cleanupNow.AddDate(0, 0, -daysAgo))
}

// addTask inserts a task with one comment, an answered wait, an event with a
// customer notification.
func addTask(t *testing.T, db *sql.DB, id int, parent any, status string, completedDaysAgo int) {
	t.Helper()
	completed := ""
	if status == "done" || status == "cancelled" {
		completed = cleanupTime(completedDaysAgo)
	}
	cleanupExec(t, db, `INSERT OR IGNORE INTO task_queues(prefix,name,created_at,updated_at) VALUES ('T','T',?,?)`, cleanupTime(400), cleanupTime(400))
	cleanupExec(t, db, `INSERT INTO tasks(id,task_key,queue_prefix,parent_id,title,status,author,customer,created_at,updated_at,completed_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`, id, "T-"+string(rune('a'+id)), "T", parent, "t", status, "user:c", "user:c", cleanupTime(400), cleanupTime(400), completed)
	res, err := db.Exec(`INSERT INTO task_comments(task_id,author,body,created_at,updated_at) VALUES (?,?,?,?,?)`, id, "user:c", "b", cleanupTime(400), cleanupTime(400))
	if err != nil {
		t.Fatal(err)
	}
	cid, _ := res.LastInsertId()
	cleanupExec(t, db, `INSERT INTO task_waiting_for(task_id,expected_principal,requesting_principal,requesting_comment_id,requested_at,resolving_comment_id,resolved_at)
		VALUES (?,?,?,?,?,?,?)`, id, "agent:a", "user:c", cid, cleanupTime(400), cid, cleanupTime(400))
	res, err = db.Exec(`INSERT INTO task_events(event_id,task_id,queue_prefix,kind,actor,created_at) VALUES (?,?,?,?,?,?)`,
		"e"+string(rune('a'+id)), id, "T", "k", "user:c", cleanupTime(400))
	if err != nil {
		t.Fatal(err)
	}
	seq, _ := res.LastInsertId()
	nid := "n" + string(rune('a'+id))
	cleanupExec(t, db, `INSERT INTO task_notification_outbox(notification_id,event_sequence,channel,message_type,next_attempt_at) VALUES (?,?,?,?,?)`, nid, seq, "c", "m", cleanupTime(400))
}

func taskExists(t *testing.T, db *sql.DB, id int) bool {
	return cleanupCount(t, db, `SELECT COUNT(*) FROM tasks WHERE id=?`, id) == 1
}

func TestCleanupDeletesOnlyOldFinishedTrees(t *testing.T) {
	t.Parallel()
	svc, db := cleanupService(t)
	// Tree 1: old done root with old cancelled child -> removed.
	addTask(t, db, 1, nil, "done", 100)
	addTask(t, db, 2, 1, "cancelled", 120)
	// Tree 3: old done root with an open child -> kept whole.
	addTask(t, db, 3, nil, "done", 100)
	addTask(t, db, 4, 3, "open", 0)
	// Tree 5: recently completed -> kept.
	addTask(t, db, 5, nil, "done", 10)
	// Tree 6: old done but related to open task 7 -> kept.
	addTask(t, db, 6, nil, "done", 100)
	addTask(t, db, 7, nil, "in_progress", 0)
	cleanupExec(t, db, `INSERT INTO task_relations(source_id,target_id,type,created_by,created_at) VALUES (6,7,'related','user:c',?)`, cleanupTime(100))
	// Trees 8 and 9: both old and related to each other -> both removed.
	addTask(t, db, 8, nil, "done", 100)
	addTask(t, db, 9, nil, "done", 100)
	cleanupExec(t, db, `INSERT INTO task_relations(source_id,target_id,type,created_by,created_at) VALUES (8,9,'blocks','user:c',?)`, cleanupTime(100))
	cleanupExec(t, db, `INSERT INTO task_idempotency(actor,action,idempotency_key,response,created_at) VALUES ('a','x','old','{}',?),('a','x','new','{}',?)`, cleanupTime(100), cleanupTime(1))

	deleted, err := svc.CleanupExpired(t.Context(), cleanupCutoff)
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int]bool{1: false, 2: false, 3: true, 4: true, 5: true, 6: true, 7: true, 8: false, 9: false} {
		if got := taskExists(t, db, id); got != want {
			t.Errorf("task %d exists = %v, want %v", id, got, want)
		}
	}
	if deleted["tasks"] != 4 {
		t.Errorf("deleted tasks = %d, want 4", deleted["tasks"])
	}
	for _, table := range []string{"task_comments", "task_waiting_for", "task_events", "task_notification_outbox"} {
		if n := cleanupCount(t, db, `SELECT COUNT(*) FROM `+table); n != 5 {
			t.Errorf("%s rows = %d, want 5", table, n)
		}
	}
	if n := cleanupCount(t, db, `SELECT COUNT(*) FROM task_relations`); n != 1 {
		t.Errorf("relations = %d, want 1", n)
	}
	if n := cleanupCount(t, db, `SELECT COUNT(*) FROM task_idempotency`); n != 1 {
		t.Errorf("idempotency rows = %d, want 1", n)
	}
}

// addWorkflowRows gives task id the rows a workflow task carries: a visit, a
// holder, a transition request, and an artifact.
func addWorkflowRows(t *testing.T, db *sql.DB, id int) {
	t.Helper()
	res, err := db.Exec(`INSERT INTO task_status_visits(task_id,sequence,status_id,entered_at,entered_by,left_at) VALUES (?,1,'build',?,'system:workflow',?)`,
		id, cleanupTime(400), cleanupTime(400))
	if err != nil {
		t.Fatal(err)
	}
	visit, _ := res.LastInsertId()
	cleanupExec(t, db, `INSERT INTO task_workflow_holders(task_id,pool,agent,dispatched_at) VALUES (?,'builders','a',?)`, id, cleanupTime(400))
	cleanupExec(t, db, `INSERT INTO task_transition_requests(task_id,visit_id,outcome,actor,state,created_at,finished_at) VALUES (?,?,'ok','agent:a','applied',?,?)`,
		id, visit, cleanupTime(400), cleanupTime(400))
	cleanupExec(t, db, `INSERT INTO task_artifacts(task_id,name,value,author,created_at) VALUES (?,'plan','p','agent:a',?)`, id, cleanupTime(400))
}

func TestCleanupDeletesWorkflowRowsOfClosedTaskTrees(t *testing.T) {
	t.Parallel()
	svc, db := cleanupService(t)
	cleanupExec(t, db, `INSERT INTO task_workflow_images(digest,name,version,manifest,built_at) VALUES ('d1','flow','1.0.0','{}',?)`, cleanupTime(400))
	// Tree 1: an old closed workflow task -> removed with its workflow rows.
	addTask(t, db, 1, nil, "done", 100)
	addWorkflowRows(t, db, 1)
	// Tree 2: an open workflow task -> kept with its workflow rows.
	addTask(t, db, 2, nil, "in_progress", 0)
	addWorkflowRows(t, db, 2)
	cleanupExec(t, db, `INSERT INTO task_queue_source_items(queue_prefix,source,item_key,task_key,created_at) VALUES ('T','source','item','T-b',?)`, cleanupTime(400))
	cleanupExec(t, db, `INSERT INTO task_mail_close_outbox(request,created_at,next_attempt_at) VALUES ('{}',?,?)`, cleanupTime(400), cleanupTime(400))
	cleanupExec(t, db, `UPDATE tasks SET workflow_digest='d1', workflow_status='build'`)

	_, err := svc.CleanupExpired(t.Context(), cleanupCutoff)
	if err != nil {
		t.Fatal(err)
	}
	if taskExists(t, db, 1) || !taskExists(t, db, 2) {
		t.Fatalf("tasks after cleanup: 1=%v 2=%v; want only 2", taskExists(t, db, 1), taskExists(t, db, 2))
	}
	for _, table := range []string{"task_queue_source_items", "task_mail_close_outbox"} {
		if n := cleanupCount(t, db, `SELECT COUNT(*) FROM `+table); n != 1 {
			t.Errorf("%s rows = %d, want 1", table, n)
		}
	}
	for _, table := range []string{"task_status_visits", "task_workflow_holders", "task_transition_requests", "task_artifacts"} {
		if n := cleanupCount(t, db, `SELECT COUNT(*) FROM `+table+` WHERE task_id=1`); n != 0 {
			t.Errorf("%s rows of the purged task = %d, want 0", table, n)
		}
		if n := cleanupCount(t, db, `SELECT COUNT(*) FROM `+table+` WHERE task_id=2`); n != 1 {
			t.Errorf("%s rows of the kept task = %d, want 1", table, n)
		}
	}
}

func TestCleanupRemovesTheFilesOfPurgedTasks(t *testing.T) {
	t.Parallel()
	svc, db := cleanupService(t)
	base := t.TempDir()
	svc.SetRunBaseDir(base)
	tasksDir := filepath.Join(base, "tasks")
	addTask(t, db, 1, nil, "done", 100)
	addTask(t, db, 2, nil, "in_progress", 0)
	addTask(t, db, 3, nil, "done", 100)
	// A key that is not a single path element is never used as a directory.
	cleanupExec(t, db, `UPDATE tasks SET task_key = '..' WHERE id = 3`)
	for _, key := range []string{"T-b", "T-c"} {
		if err := os.MkdirAll(filepath.Join(tasksDir, key, "runs", "1"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	keep := filepath.Join(base, "keep.txt")
	if err := os.WriteFile(keep, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := svc.CleanupExpired(t.Context(), cleanupCutoff)
	if err != nil {
		t.Fatal(err)
	}
	if taskExists(t, db, 1) || taskExists(t, db, 3) || !taskExists(t, db, 2) {
		t.Fatalf("tasks after cleanup: 1=%v 2=%v 3=%v", taskExists(t, db, 1), taskExists(t, db, 2), taskExists(t, db, 3))
	}
	if _, err := os.Stat(filepath.Join(tasksDir, "T-b")); !os.IsNotExist(err) {
		t.Fatalf("purged task directory: %v", err)
	}
	for _, kept := range []string{filepath.Join(tasksDir, "T-c", "runs", "1"), keep} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("%s: %v", kept, err)
		}
	}
}

func TestCleanupExpiredCutoff(t *testing.T) {
	t.Parallel()
	svc, db := cleanupService(t)
	older, at := store.FormatTime(cleanupCutoff.Add(-time.Nanosecond)), store.FormatTime(cleanupCutoff)
	addTask(t, db, 1, nil, "done", 100)
	addTask(t, db, 2, 1, "cancelled", 100)
	addTask(t, db, 3, nil, "done", 100)
	addTask(t, db, 4, nil, "done", 100)
	cleanupExec(t, db, `UPDATE tasks SET completed_at = CASE id WHEN 2 THEN ? WHEN 3 THEN ? ELSE '' END WHERE id IN (2,3,4)`, older, at)
	// A retained tree keeps the two old trees linked to it, even indirectly.
	addTask(t, db, 5, nil, "done", 100)
	addTask(t, db, 6, nil, "done", 100)
	addTask(t, db, 7, nil, "open", 0)
	cleanupExec(t, db, `INSERT INTO task_relations(source_id,target_id,type,created_by,created_at) VALUES (5,6,'related','user:c',?),(7,6,'related','user:c',?)`, older, older)
	cleanupExec(t, db, `INSERT INTO task_idempotency(actor,action,idempotency_key,response,created_at) VALUES ('a','x','old','',?),('a','x','at','',?)`, older, at)

	if got, err := svc.CleanupExpired(t.Context(), time.Time{}); err == nil || len(got) != 0 {
		t.Fatalf("zero cutoff returned %v, %v", got, err)
	}
	got, err := svc.CleanupExpired(t.Context(), cleanupCutoff)
	if err != nil || !maps.Equal(got, map[string]int64{"tasks": 2, "task_idempotency": 1}) {
		t.Fatalf("cleanup returned %v, %v", got, err)
	}
	for id := 1; id <= 7; id++ {
		if taskExists(t, db, id) != (id >= 3) {
			t.Errorf("wrong retention for task %d", id)
		}
	}
	if cleanupCount(t, db, `SELECT COUNT(*) FROM task_idempotency WHERE idempotency_key='at'`) != 1 {
		t.Error("lost idempotency key at the cutoff")
	}
	got, err = svc.CleanupExpired(t.Context(), cleanupCutoff)
	if err != nil || !maps.Equal(got, map[string]int64{"tasks": 0, "task_idempotency": 0}) {
		t.Fatalf("second cleanup returned %v, %v", got, err)
	}
}

func TestCleanupExpiredPartialFailure(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                              string
		abortTasks, abortKeys, blockFiles bool
		want                              map[string]int64
	}{
		{"tasks", true, false, false, map[string]int64{"task_idempotency": 1}},
		{"idempotency", false, true, false, map[string]int64{"tasks": 2}},
		{"both", true, true, false, map[string]int64{}},
		{"files", false, false, true, map[string]int64{"tasks": 2, "task_idempotency": 1}},
		{"files and idempotency", false, true, true, map[string]int64{"tasks": 2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc, db := cleanupService(t)
			base := t.TempDir()
			svc.SetRunBaseDir(base)
			addTask(t, db, 1, nil, "done", 100)
			addTask(t, db, 2, 1, "done", 100)
			cleanupExec(t, db, `UPDATE tasks SET task_key = '../sibling' WHERE id = 2`)
			cleanupExec(t, db, `INSERT INTO task_idempotency(actor,action,idempotency_key,response,created_at) VALUES ('a','x','old','',?)`, cleanupTime(100))
			if tc.abortTasks {
				cleanupExec(t, db, `CREATE TRIGGER fail_tasks BEFORE DELETE ON tasks WHEN old.id = 1 BEGIN SELECT RAISE(ABORT,'tree failed'); END`)
			}
			if tc.abortKeys {
				cleanupExec(t, db, `CREATE TRIGGER fail_keys BEFORE DELETE ON task_idempotency BEGIN SELECT RAISE(ABORT,'keys failed'); END`)
			}
			sibling := filepath.Join(base, "sibling")
			if err := os.WriteFile(sibling, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(base, "tasks", "T-b")
			if tc.blockFiles {
				if err := os.WriteFile(filepath.Join(base, "tasks"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			} else if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}

			signaled := false
			svc.SetOutboxSignal(func() { signaled = true })
			got, err := svc.CleanupExpired(t.Context(), cleanupCutoff)
			if err == nil || !maps.Equal(got, tc.want) {
				t.Fatalf("cleanup returned %v, %v, want %v and error", got, err, tc.want)
			}

			for msg, want := range map[string]bool{"tree failed": tc.abortTasks, "keys failed": tc.abortKeys, "task files of T-b": tc.blockFiles} {
				if strings.Contains(err.Error(), msg) != want {
					t.Errorf("error %v contains %q, want %t", err, msg, want)
				}
			}
			if signaled == tc.abortTasks {
				t.Errorf("worker signaled = %v", signaled)
			}
			if _, err := os.Stat(sibling); err != nil {
				t.Errorf("sibling: %v", err)
			}
			if tc.abortTasks {
				if _, err := os.Stat(dir); err != nil {
					t.Errorf("task directory after rollback: %v", err)
				}
			} else if !tc.blockFiles {
				if _, err := os.Stat(dir); !os.IsNotExist(err) {
					t.Errorf("task directory after commit: %v", err)
				}
			}
			for _, table := range []string{"tasks", "task_comments", "task_waiting_for", "task_events", "task_notification_outbox"} {
				if n := cleanupCount(t, db, "SELECT COUNT(*) FROM "+table); int64(n) != 2-got["tasks"] {
					t.Errorf("%s: %d rows", table, n)
				}
			}
			if n := cleanupCount(t, db, "SELECT COUNT(*) FROM task_idempotency"); int64(n) != 1-got["task_idempotency"] {
				t.Errorf("%d idempotency rows", n)
			}
		})
	}
}

func TestCleanupExpiredKeepsRunningScriptTreeUntilCompletionCommits(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"check", "watch"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			svc, db := cleanupService(t)
			base := t.TempDir()
			svc.SetRunBaseDir(base)
			addTask(t, db, 1, nil, "cancelled", 120)
			addTask(t, db, 2, 1, "cancelled", 120)
			addWorkflowRows(t, db, 2)
			addTask(t, db, 3, nil, "done", 100)
			cleanupExec(t, db, `INSERT INTO task_relations(source_id,target_id,type,created_by,created_at)
				VALUES (1,3,'related','user:c',?)`, cleanupTime(140))
			cleanupExec(t, db, `INSERT INTO task_script_runs(id,task_id,visit_id,kind,script,run_as,state,cancel_requested,created_at,started_at)
				SELECT 1,task_id,id,?,'test.sh','queue','running',1,?,? FROM task_status_visits WHERE task_id=2`,
				kind, cleanupTime(130), cleanupTime(130))
			dir := filepath.Join(base, "tasks", "T-c", "runs", "1")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "run.state")
			if err := os.WriteFile(path, []byte("result"), 0o600); err != nil {
				t.Fatal(err)
			}

			cleanupExec(t, db, `CREATE TRIGGER fail_completion BEFORE UPDATE ON task_script_runs
				BEGIN SELECT RAISE(ABORT,'completion failed'); END`)
			done := tasks.RunCompletion{Verdict: tasks.VerdictFailure, FinishedAt: cleanupNow}
			if err := svc.CompleteScriptRun(t.Context(), 1, done); err == nil {
				t.Fatal("completion committed")
			}
			if got, err := svc.CleanupExpired(t.Context(), cleanupCutoff); err != nil || got["tasks"] != 0 {
				t.Fatalf("cleanup before retry = %v, %v", got, err)
			}
			if n := cleanupCount(t, db, `SELECT COUNT(*) FROM task_script_runs WHERE id=1 AND state='running'`); n != 1 {
				t.Fatal("lost the running row")
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != "result" {
				t.Fatalf("state before retry = %q, %v", data, err)
			}

			cleanupExec(t, db, `DROP TRIGGER fail_completion`)
			if err := svc.CompleteScriptRun(t.Context(), 1, done); err != nil {
				t.Fatal(err)
			}
			if got, err := svc.CleanupExpired(t.Context(), cleanupCutoff); err != nil || got["tasks"] != 3 {
				t.Fatalf("cleanup after retry = %v, %v", got, err)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("purged run state = %v", err)
			}
			if n := cleanupCount(t, db, `SELECT COUNT(*) FROM task_script_runs`); n != 0 {
				t.Fatalf("runs after purge = %d", n)
			}
		})
	}
}
