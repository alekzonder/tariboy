package tasks_test

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/taskstest"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
)

// staleCloseBeforeSQL is the statement CloseStaleTaskLetters ran on the mail
// table before Tasks read and closed letters through the module API (as of
// a3c7880f). The benchmark runs it directly for the "before" number.
const staleCloseBeforeSQL = `
	UPDATE mail SET answered_at = ?, close_note = 'task-not-assigned-work'
	WHERE recipient = ? AND kind IN (?, ?, ?) AND answered_at = '' AND dead_at = '' AND json_valid(data)
	AND EXISTS (SELECT 1 FROM tasks t
		WHERE (t.task_key = json_extract(mail.data, '$.task_key')
			OR t.id = (SELECT task_id FROM task_key_aliases WHERE old_key = json_extract(mail.data, '$.task_key')))
		AND (mail.kind <> 'task.answered' OR t.assignee = mail.recipient)
		AND (t.status IN ('done', 'cancelled') OR t.assignee <> mail.recipient
			OR (t.workflow_digest IS NOT NULL AND (t.workflow_owner_kind <> 'pool' OR t.workflow_paused_reason <> ''))))`

// BenchmarkCloseStaleTaskLetters measures the stale-notice close for an agent
// whose inbox is empty: the cost every message peek of the iteration loop
// pays. module_api is the close as it runs now (a read of the open notices
// through the module API on a unix socket, with the real handlers; nothing to
// decide or close); direct_sql_before is the one statement it ran on the mail
// table before.
func BenchmarkCloseStaleTaskLetters(b *testing.B) {
	b.Run("module_api", func(b *testing.B) {
		st, svc, m := benchStaleStore(b)
		svc.SetMailroom(moduleapitest.NewCore(b, st, m, moduleapitest.TasksIdentity()))
		ctx := context.Background()
		b.ReportAllocs()
		for b.Loop() {
			if n, err := svc.CloseStaleTaskLetters(ctx, "worker"); err != nil || n != 0 {
				b.Fatalf("closed %d, %v; want 0, nil", n, err)
			}
		}
	})
	b.Run("direct_sql_before", func(b *testing.B) {
		db := benchStaleBefore(b)
		now := store.FormatTime(time.Now())
		b.ReportAllocs()
		for b.Loop() {
			res, err := db.Exec(staleCloseBeforeSQL, now, "agent:worker", "task.goal", "task.assigned", "task.answered")
			if err != nil {
				b.Fatal(err)
			}
			if n, _ := res.RowsAffected(); n != 0 {
				b.Fatalf("closed %d; want 0", n)
			}
		}
	})
}

// benchStaleStore gives worker one task in Tasks and an empty inbox in core.
func benchStaleStore(b *testing.B) (*store.Store, *tasks.Service, *mail.Mail) {
	b.Helper()
	st := storetest.Open(b)
	svc := tasks.NewService(taskstest.Open(b).DB, "customer", nil)
	svc.SetLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()
	customer := tasks.CustomerActor("customer")
	if _, err := svc.CreateQueue(ctx, customer, tasks.CreateQueueInput{Prefix: "BEN", Name: "Bench"}); err != nil {
		b.Fatal(err)
	}
	if _, err := svc.CreateTask(ctx, customer, tasks.CreateTaskInput{Queue: "BEN", Title: "bench", Assignee: "worker"}); err != nil {
		b.Fatal(err)
	}
	return st, svc, mail.New(st, nil, intentDirectory{})
}

// benchStaleBefore gives the historical single statement an isolated
// synthetic database with only the columns and indexes it reads.
func benchStaleBefore(b *testing.B) *sql.DB {
	b.Helper()
	db, err := sql.Open("sqlite", filepath.Join(b.TempDir(), "before.db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`
		CREATE TABLE mail (recipient TEXT, kind TEXT, data TEXT, answered_at TEXT,
			dead_at TEXT, close_note TEXT, created_at TEXT);
		CREATE INDEX idx_mail_inbox ON mail(recipient, answered_at, created_at);
		CREATE TABLE tasks (id INTEGER PRIMARY KEY, task_key TEXT UNIQUE, assignee TEXT,
			status TEXT, workflow_digest TEXT, workflow_owner_kind TEXT, workflow_paused_reason TEXT);
		CREATE TABLE task_key_aliases (old_key TEXT PRIMARY KEY, task_id INTEGER);
		INSERT INTO tasks(task_key,assignee,status) VALUES ('BEN-b1','agent:worker','open');`); err != nil {
		b.Fatal(err)
	}
	return db
}
