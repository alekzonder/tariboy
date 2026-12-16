package tasksmodule

import (
	"context"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestDatabaseTriggerStartup(t *testing.T) {
	t.Parallel()
	workdir := privateDatabaseDir(t)
	db := openTestDatabase(t, workdir)
	const query = "SELECT sql FROM sqlite_schema WHERE type='trigger' ORDER BY name"
	want := schemaRows(t, db.reader, query)
	if len(want) != 8 {
		t.Fatalf("private Tasks triggers = %d, want 8", len(want))
	}

	version := schemaRows(t, db.reader, "PRAGMA schema_version")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = openTestDatabase(t, workdir)
	checkSchemaRows(t, db.reader, "PRAGMA schema_version", version...)
	checkSchemaRows(t, db.reader, query, want...)
	checkSchemaRows(t, db.reader, "PRAGMA integrity_check", "ok")
	checkSchemaRows(t, db.reader, "PRAGMA foreign_key_check")
}

func TestDatabaseTriggerWrites(t *testing.T) {
	t.Parallel()
	db := openTestDatabase(t, privateDatabaseDir(t))
	exec := func(query string) {
		t.Helper()
		if _, err := db.writer.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`
		INSERT INTO task_queues(prefix,name,created_at,updated_at) VALUES ('DEV','Development','now','now');
		INSERT INTO tasks(id,task_key,queue_prefix,title,author,customer,created_at,updated_at,workflow_digest,workflow_status)
		VALUES (1,'DEV-abcd','DEV','Blocker','user:u','user:u','now','now','v1','review');
		INSERT INTO task_workflow_images VALUES ('v1','demo','1','{"definition":{"statuses":[{"id":"review","owner":{"kind":"customer"}}]}}','now');
		INSERT INTO tasks(id,task_key,queue_prefix,title,author,customer,created_at,updated_at,workflow_digest,workflow_status)
		VALUES (2,'DEV-defg','DEV','Blocked','user:u','user:u','now','now','v1','review');`)
	const owners = "SELECT workflow_owner_kind FROM tasks ORDER BY id"
	checkSchemaRows(t, db.reader, owners, "customer", "customer")
	exec(`INSERT INTO task_status_visits(task_id,sequence,status_id,entered_at,entered_by,owner_pool)
		VALUES (1,1,'review','now','user:u','reviewers');
		UPDATE task_workflow_images SET manifest=manifest`)
	checkSchemaRows(t, db.reader, owners, "pool", "customer")
	exec(`UPDATE task_workflow_images SET manifest='{"definition":{"statuses":[{"id":"review","owner":{"kind":"pool"}}]}}'`)
	checkSchemaRows(t, db.reader, owners, "pool", "pool")
	exec("UPDATE tasks SET workflow_status='other' WHERE id=2")
	checkSchemaRows(t, db.reader, owners, "pool", "")

	const blockers = "SELECT open_blockers FROM tasks WHERE id=2"
	exec(`INSERT INTO task_relations(source_id,target_id,type,created_by,created_at)
		VALUES (1,2,'blocks','user:u','now')`)
	checkSchemaRows(t, db.reader, blockers, "1")
	exec("UPDATE tasks SET status='cancelled' WHERE id=1")
	checkSchemaRows(t, db.reader, blockers, "0")
	exec("UPDATE tasks SET status='done' WHERE id=1")
	checkSchemaRows(t, db.reader, blockers, "0")
	exec("UPDATE tasks SET status='in_progress', updated_at='start' WHERE id=1")
	checkSchemaRows(t, db.reader, "SELECT started_at FROM tasks WHERE id=1", "start")
	checkSchemaRows(t, db.reader, blockers, "1")
	exec("UPDATE tasks SET status='open' WHERE id=1; UPDATE tasks SET status='in_progress', updated_at='later' WHERE id=1")
	checkSchemaRows(t, db.reader, "SELECT started_at FROM tasks WHERE id=1", "start")
	exec("DELETE FROM task_relations")
	checkSchemaRows(t, db.reader, blockers, "0")
}

type privateDatabaseAgents struct{}

func (privateDatabaseAgents) Agents(context.Context) ([]modproto.AgentView, error) {
	return []modproto.AgentView{{Name: "dev", Enabled: true}}, nil
}

func (privateDatabaseAgents) Groups(context.Context) ([]modproto.GroupView, error) {
	return []modproto.GroupView{}, nil
}

func TestDatabaseServiceAfterMigration(t *testing.T) {
	t.Parallel()
	db := openTestDatabase(t, privateDatabaseDir(t))
	svc := tasks.NewService(db.writer, "customer", time.Now)
	svc.SetReader(db.reader)
	svc.SetAgentSource(privateDatabaseAgents{})
	ctx, customer := t.Context(), tasks.CustomerActor("customer")
	if _, err := svc.CreateQueue(ctx, customer, tasks.CreateQueueInput{Prefix: "DEV", Name: "Development"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RebindAgentPool(ctx, customer, "DEV", "devs", []string{"dev"}, 0, "pool"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.writer.Exec("DELETE FROM task_agent_pools"); err == nil {
		t.Fatal("deleted a pool with a member")
	}
	task, err := svc.CreateTask(ctx, customer, tasks.CreateTaskInput{Queue: "DEV", Title: "Build", Assignee: "agent:dev"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := svc.GetTask(ctx, tasks.AgentActor("dev"), task.Key)
	if err != nil || got.Task.Title != task.Title || got.Task.Assignee != "agent:dev" {
		t.Fatalf("agent read: %+v, %v", got.Task, err)
	}
	checkSchemaRows(t, db.reader, "PRAGMA integrity_check", "ok")
	checkSchemaRows(t, db.reader, "PRAGMA foreign_key_check")
}
