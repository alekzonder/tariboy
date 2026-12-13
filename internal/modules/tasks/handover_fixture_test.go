package tasksmodule

import (
	"database/sql"
	"log/slog"
	"reflect"
	"slices"
	"strconv"

	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/workflowimage"
)

func (h *rehearsal) seed(query string) {
	h.t.Helper()
	if _, err := h.core.DB.Exec(query); err != nil {
		h.t.Fatal(err)
	}
}

// These identities outlive both SDK starts. No PID or child process is
// needed to exercise a recorder holding the state file for a running row.
var rehearsalRuns = []workflowIdentity{
	{Kind: tasks.RunKindCheck, ID: 1, TaskKey: "FIX-abcd", StartedAt: "2026-01-03T00:00:00Z"},
	{Kind: tasks.RunKindSource, ID: 1, Queue: "FIX", Source: "pull-requests", StartedAt: "2026-01-04T00:00:00Z"},
}

func (h *rehearsal) populate() RuntimeConfig {
	t := h.t
	images, _ := supervisorImage(t)
	cfg := RuntimeConfig{BaseDir: t.TempDir(), WorkflowsDir: images.Dir}
	for _, id := range rehearsalRuns {
		state, err := id.create(cfg.BaseDir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { state.Close() })
	}
	if err := (&workflowimage.Registry{Store: images, DB: h.core.DB}).Reconcile(); err != nil {
		t.Fatal(err)
	}
	h.seed(`
	INSERT INTO agents(name,image_ref,enabled) VALUES ('worker','bare',0);
	INSERT INTO task_queues(prefix,name,created_at,updated_at) VALUES ('FIX','Fixture','then','now'),('TASK','Existing','then','now');
	INSERT INTO task_workflow_versions VALUES (1,'archived',1,'{}','published','then','now','then');
	INSERT INTO task_legacy_keys_migrated VALUES (1,'already migrated');
	UPDATE task_workflow_ingress_state SET last_message_sequence=987;
	INSERT INTO task_reminders VALUES ('worker','digest','then','now');
	INSERT INTO task_agent_goals VALUES ('worker','FIX-abcd','now');
	INSERT INTO task_event_cursor VALUES ('budget',11),('iteration',23),('customer',9007199254740993);
	INSERT INTO task_idempotency VALUES ('user:test','create','request','{"key":"FIX-abcd"}','then');
	INSERT INTO task_mail_close_outbox VALUES
		(1,'{ "ids": ["letter-one"] }','then',91,'2025-01-01T00:00:00Z','permanent refusal'),
		(2,'{"invalid','then',72,'2025-01-01T01:00:00Z','invalid JSON'),
		(3,'{"ids":["letter-three"]}','now',0,'2025-01-01T02:00:00Z','');
	INSERT INTO task_queue_owners VALUES ('FIX','worker');
	INSERT INTO task_agent_pools VALUES(1,'FIX','devs',3,'then','now');
	INSERT INTO task_agent_pool_members VALUES (1,'worker',3);
	INSERT INTO task_queue_workflow_triggers VALUES (1,'FIX','{}','correlation','{}',1,'user:test','then','now',81,1);
	INSERT INTO task_queue_workflows SELECT 'FIX',digest,2,'now','demo:latest' FROM task_workflow_images;
	INSERT INTO task_queue_secrets(queue_prefix,key,value,updated_at) VALUES ('FIX','DEMO_KEY','synthetic-value','now');
	INSERT INTO task_queue_source_runs(id,queue_prefix,source,script,workflow_digest,state,started_at)
		SELECT 1,'FIX','pull-requests','./scripts/items.sh',digest,'running','2026-01-04T00:00:00Z' FROM task_workflow_images;
	INSERT INTO task_queue_source_items VALUES ('FIX','pull-requests','pr-23','FIX-abcd','then');
	INSERT INTO tasks(id,task_key,queue_prefix,title,author,customer,created_at,updated_at,budget_usd,workflow_digest,workflow_status)
		SELECT 1,'FIX-abcd','FIX','Task','agent:worker','user:test','then','now',1.125,digest,'work' FROM task_workflow_images;
	INSERT INTO tasks(id,task_key,queue_prefix,title,author,customer,created_at,updated_at,budget_usd)
		VALUES(2,'FIX-2345','FIX','Parent','user:test','user:test','then','now',1.2345678901234567);
	UPDATE tasks SET parent_id=2 WHERE id=1;
	INSERT INTO task_key_aliases VALUES ('FIX-1',1,'then');
	INSERT INTO task_relations VALUES (1,1,2,'blocks','user:test','now');
	INSERT INTO task_comments(id,task_id,author,body,created_at,updated_at)
		VALUES(9007199254740993,1,'user:test','café песня 🎬'||char(0)||'end','then','now'),
		(9007199254740999,1,'user:test','deleted','then','now');
	DELETE FROM task_comments WHERE id=9007199254740999;
	INSERT INTO task_waiting_for VALUES (1,1,'agent:worker','user:test',9007199254740993,'now',NULL,'');
	INSERT INTO task_events VALUES (1,'event-one',1,'FIX','task.created','user:test',3,'{}','then');
	INSERT INTO task_notification_outbox(notification_id,event_sequence,channel,message_type,next_attempt_at,attempts,published_message,published_at)
		VALUES ('tn-aaaa',1,'user:test','task.question','2025-01-01T00:00:00Z',7,'',''),('tn-bbbb',1,'agent:worker','task.assigned','then',1,'letter-one','then');
	INSERT INTO task_workflow_holders VALUES (1,'devs','worker','then',0,'');
	INSERT INTO task_status_visits(id,task_id,sequence,status_id,entered_at,entered_by,workflow_digest,owner_pool,idle_last_iteration)
		SELECT 1,1,1,'work','then','user:test',digest,'devs','iteration-93' FROM task_workflow_images;
	INSERT INTO task_transition_requests(id,task_id,visit_id,outcome,actor,state,created_at) VALUES (1,1,1,'done','agent:worker','pending','now');
	INSERT INTO task_script_runs(id,task_id,visit_id,request_id,kind,script,run_as,state,created_at,started_at)
		VALUES (1,1,1,1,'check','./scripts/pass.sh','queue','running','then','2026-01-03T00:00:00Z');
	INSERT INTO task_artifacts VALUES (1,1,'proof','café песня 🎬','agent:worker','now');
	UPDATE sqlite_sequence SET seq=seq+7 WHERE (name='tasks' OR name GLOB 'task_*') AND name!='task_comments';
	`)
	for _, table := range handoverTables {
		checkSchemaRows(t, h.core.Reader(), "SELECT EXISTS(SELECT 1 FROM "+table+")", "1")
	}
	checkSchemaRows(t, h.core.Reader(), "SELECT count(*) FROM sqlite_sequence WHERE name='tasks' OR name GLOB 'task_*'", "14")
	return cfg
}

// Compare named columns and actual driver values, including their types.
// JSON or SQL text rendering could hide precision loss. Never log cell values.
func (h *rehearsal) equalTable(table string) bool {
	t := h.t
	read := func(db *sql.DB) ([]string, [][]any) {
		rows, err := db.Query("SELECT * FROM " + table + " ORDER BY rowid")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		names, err := rows.Columns()
		if err != nil {
			t.Fatal(err)
		}
		var data [][]any
		dest := make([]any, len(names))
		for rows.Next() {
			row := make([]any, len(names))
			for i := range row {
				dest[i] = &row[i]
			}
			if err := rows.Scan(dest...); err != nil {
				t.Fatal(err)
			}
			data = append(data, row)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return names, data
	}
	want, source := read(h.core.Reader())
	got, local := read(h.db.reader)
	return slices.Equal(got, want) && reflect.DeepEqual(local, source)
}

func (h *rehearsal) verify() {
	t := h.t
	h.reopen()
	checkSchemaRows(t, h.core.Reader(), "SELECT table_name FROM module_handover WHERE module='tasks-handover-test' ORDER BY rowid", handoverTables...)
	checkSchemaRows(t, h.db.reader, "SELECT table_name FROM handover_tables WHERE confirmed=1 ORDER BY rowid", handoverTables...)
	checkSchemaRows(t, h.db.reader, "SELECT singleton FROM handover_ready", "1")
	checkSchemaRows(t, h.db.reader, "SELECT name FROM sqlite_schema WHERE name GLOB 'handover_stage_*'")
	checkSchemaRows(t, h.db.reader, "PRAGMA integrity_check", "ok")
	checkSchemaRows(t, h.db.reader, "SELECT count(*) FROM pragma_foreign_key_check", "0")
	triggers := taskSchema + "SELECT sql FROM objects WHERE type='trigger' ORDER BY name"
	want := schemaRows(t, h.core.Reader(), triggers)
	if len(want) != 8 {
		t.Fatal("expected eight source triggers")
	}
	checkSchemaRows(t, h.db.reader, triggers, want...)
	for _, table := range handoverTables {
		if !h.equalTable(table) {
			t.Fatalf("changed columns or values in %s", table)
		}
	}
	const counters = "SELECT name||':'||seq FROM sqlite_sequence WHERE (name='tasks' OR name GLOB 'task_*') AND seq>0 ORDER BY name"
	checkSchemaRows(t, h.db.reader, counters, schemaRows(t, h.core.Reader(), counters)...)
}

func (h *rehearsal) startTwice(cfg RuntimeConfig) {
	t := h.t
	var migrated, keys []string
	populated := len(schemaRows(t, h.core.Reader(), "SELECT id FROM task_script_runs")) != 0
	legacy := !populated && len(schemaRows(t, h.core.Reader(), "SELECT id FROM tasks")) != 0
	for i := range 2 {
		h.reopen()
		trace := h.transfer(1, "")
		if !slices.Equal(trace.gets, handoverTables) || len(trace.posts) != 0 {
			t.Fatal("unexpected startup requests")
		}
		cfg.DB, cfg.Read, cfg.CustomerLogin = h.db.writer, h.db.reader, "test"
		rt, err := NewRuntime(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		module := rt.OpenModule(t.Context())
		if i == 0 {
			migrated = schemaRows(t, cfg.Read, "SELECT migrated_at FROM task_legacy_keys_migrated")
			keys = schemaRows(t, cfg.Read, "SELECT task_key FROM tasks ORDER BY id")
		}
		if len(migrated) != 1 {
			t.Fatal("missing migration")
		}
		checkSchemaRows(t, cfg.Read, "SELECT migrated_at FROM task_legacy_keys_migrated", migrated...)
		checkSchemaRows(t, cfg.Read, "SELECT count(*) FROM task_queues WHERE prefix='TASK'", "1")
		checkSchemaRows(t, cfg.Read, "SELECT task_key FROM tasks ORDER BY id", keys...)
		if legacy {
			checkSchemaRows(t, cfg.Read, "SELECT old_key FROM task_key_aliases WHERE task_id=1", "FIX-1")
			checkSchemaRows(t, cfg.Read, "SELECT current_task_key FROM task_agent_goals WHERE agent='worker'", keys...)
			checkSchemaRows(t, cfg.Read, "SELECT count(*) FROM tasks WHERE task_key='FIX-1'", "0")
		}
		if populated {
			h.checkPopulatedStartup(rt, module)
		} else {
			var tail int
			if err := h.core.Reader().QueryRow("SELECT coalesce(max(seq),0) FROM sqlite_sequence WHERE name='task_events'").Scan(&tail); err != nil {
				t.Fatal(err)
			}
			checkSchemaRows(t, cfg.Read, "SELECT sequence FROM task_events WHERE kind='task.queue_created'", strconv.Itoa(tail+1))
		}
	}
}

func (h *rehearsal) checkPopulatedStartup(rt *Runtime, module *Module) {
	t := h.t
	m, err := module.cfg.WorkflowImages.Inspect("demo", "latest")
	if err != nil {
		t.Fatal(err)
	}
	checkSchemaRows(t, h.db.reader, "SELECT workflow_digest FROM task_queue_workflows WHERE queue_prefix='FIX'", m.Digest)
	h.adopt(rt)
	for _, table := range handoverTables {
		if !h.equalTable(table) {
			t.Fatalf("startup changed %s", table)
		}
	}
}

func (h *rehearsal) adopt(rt *Runtime) {
	t := h.t
	w := worker{s: &Supervisor{Jobs: rt.service, Sources: rt.service, BaseDir: rt.cfg.BaseDir}, log: slog.Default(), runs: make(map[workflowIdentity]*observedRun)}
	w.enumerate(t.Context())
	if !w.enumerated || len(w.runs) != 2 {
		t.Fatal("missing active runs")
	}
	for _, id := range rehearsalRuns {
		run := w.runs[id]
		if run == nil || !w.observe(t.Context(), run) || run.done != nil || run.dir == "" {
			t.Fatal("recorder was not adopted")
		}
	}
}
