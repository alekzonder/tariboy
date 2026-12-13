package tasksmodule

import (
	"log/slog"
	"testing"

	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/workflowimage"
)

func (h *privateFixture) seed(query string) {
	h.t.Helper()
	if _, err := h.core.DB.Exec(query); err != nil {
		h.t.Fatal(err)
	}
}

// These identities outlive both SDK starts. No PID or child process is
// needed to exercise a recorder holding the state file for a running row.
var privateRuns = []workflowIdentity{
	{Kind: tasks.RunKindCheck, ID: 1, TaskKey: "FIX-abcd", StartedAt: "2026-01-03T00:00:00Z"},
	{Kind: tasks.RunKindSource, ID: 1, Queue: "FIX", Source: "pull-requests", StartedAt: "2026-01-04T00:00:00Z"},
}

func (h *privateFixture) populate() RuntimeConfig {
	t := h.t
	images, _ := supervisorImage(t)
	cfg := RuntimeConfig{BaseDir: t.TempDir(), WorkflowsDir: images.Dir}
	for _, id := range privateRuns {
		state, err := id.create(cfg.BaseDir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { state.Close() })
	}
	if err := (&workflowimage.Registry{Store: images, DB: h.db.writer}).Reconcile(); err != nil {
		t.Fatal(err)
	}
	h.seed("INSERT INTO agents(name,image_ref,enabled) VALUES ('worker','bare',0)")
	h.privateExec("INSERT INTO goal_owners VALUES ('worker',?,0,0,23,'iteration-93')", h.identity("worker"))
	h.privateExec("UPDATE goal_owner_epoch SET generation=17")
	h.privateExec("INSERT INTO pool_member_identities VALUES('worker',?)", h.identity("worker"))
	h.privateExec(`
	INSERT INTO task_queues(prefix,name,created_at,updated_at) VALUES ('FIX','Fixture','then','now'),('TASK','Existing','then','now');
	INSERT INTO task_agent_goals VALUES ('worker','FIX-abcd','now');
	INSERT INTO task_event_cursor VALUES ('budget',11),('iteration',23),('customer',9007199254740993);
	INSERT INTO task_mail_close_outbox VALUES
		(1,'{ "ids": ["letter-one"] }','then',91,'2025-01-01T00:00:00Z','permanent refusal'),
		(2,'{"invalid','then',72,'2025-01-01T01:00:00Z','invalid JSON'),
		(3,'{"ids":["letter-three"]}','now',0,'2025-01-01T02:00:00Z','');
	INSERT INTO task_agent_pools VALUES(1,'FIX','devs',3,'then','now');
	INSERT INTO task_agent_pool_members VALUES (1,'worker',3);
	INSERT INTO task_queue_workflows SELECT 'FIX',digest,2,'now','demo:latest' FROM task_workflow_images;
	INSERT INTO task_queue_secrets(queue_prefix,key,value,updated_at) VALUES ('FIX','DEMO_KEY','synthetic-value','now');
	INSERT INTO task_queue_source_runs(id,queue_prefix,source,script,workflow_digest,state,started_at)
		SELECT 1,'FIX','pull-requests','./scripts/items.sh',digest,'running','2026-01-04T00:00:00Z' FROM task_workflow_images;
	INSERT INTO tasks(id,task_key,queue_prefix,title,author,customer,created_at,updated_at,budget_usd,workflow_digest,workflow_status)
		SELECT 1,'FIX-abcd','FIX','Task','agent:worker','user:test','then','now',1.125,digest,'work' FROM task_workflow_images;
	INSERT INTO tasks(id,task_key,queue_prefix,title,author,customer,created_at,updated_at,budget_usd)
		VALUES(2,'FIX-2345','FIX','Parent','user:test','user:test','then','now',1.2345678901234567);
	UPDATE tasks SET parent_id=2 WHERE id=1;
	INSERT INTO task_relations VALUES (1,1,2,'blocks','user:test','now');
	INSERT INTO task_comments(id,task_id,author,body,created_at,updated_at)
		VALUES(9007199254740993,1,'user:test','café песня 🎬'||char(0)||'end','then','now'),
		(9007199254740999,1,'user:test','deleted','then','now');
	DELETE FROM task_comments WHERE id=9007199254740999;
	INSERT INTO task_events VALUES (1,'event-one',1,'FIX','task.created','user:test',3,'{}','then');
	INSERT INTO task_notification_outbox(notification_id,event_sequence,channel,message_type,next_attempt_at,attempts,published_message,published_at)
		VALUES ('tn-aaaa',1,'user:test','task.question','2025-01-01T00:00:00Z',7,'',''),('tn-bbbb',1,'agent:worker','task.assigned','then',1,'letter-one','then');
	INSERT INTO task_workflow_holders VALUES (1,'devs','worker','then',0,'');
	INSERT INTO task_status_visits(id,task_id,sequence,status_id,entered_at,entered_by,workflow_digest,owner_pool,idle_last_iteration)
		SELECT 1,1,1,'work','then','user:test',digest,'devs','iteration-93' FROM task_workflow_images;
	INSERT INTO task_transition_requests(id,task_id,visit_id,outcome,actor,state,created_at) VALUES (1,1,1,'done','agent:worker','pending','now');
	INSERT INTO task_script_runs(id,task_id,visit_id,request_id,kind,script,run_as,state,created_at,started_at)
		VALUES (1,1,1,1,'check','./scripts/pass.sh','queue','running','then','2026-01-03T00:00:00Z');
	UPDATE sqlite_sequence SET seq=seq+7 WHERE (name='tasks' OR name GLOB 'task_*') AND name!='task_comments';
	`)
	return cfg
}

func (h *privateFixture) adopt(rt *Runtime) {
	t := h.t
	w := worker{s: &Supervisor{Jobs: rt.service, Sources: rt.service, BaseDir: rt.cfg.BaseDir}, log: slog.Default(), runs: make(map[workflowIdentity]*observedRun)}
	w.enumerate(t.Context())
	if !w.enumerated || len(w.runs) != 2 {
		t.Fatal("missing active runs")
	}
	for _, id := range privateRuns {
		run := w.runs[id]
		if run == nil || !w.observe(t.Context(), run) || run.done != nil || run.dir == "" {
			t.Fatal("recorder was not adopted")
		}
	}
}

func (h *privateFixture) start(cfg RuntimeConfig) *Runtime {
	t := h.t
	t.Helper()
	cfg.DB, cfg.Read, cfg.CustomerLogin = h.db.writer, h.db.reader, "test"
	rt, err := newTestRuntime(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	rt.OpenModule(t.Context())
	trace := &referenceTrace{h: h}
	if err := h.db.preparePoolReferences(t.Context(), rt.service, h.poolClient(trace.wrap), h.verifyPair); err != nil {
		t.Fatal(err)
	}
	checkSchemaRows(t, cfg.Read, "SELECT count(*) FROM task_queues WHERE prefix='TASK'", "1")
	checkSchemaRows(t, h.core.Reader(), "SELECT table_name FROM module_handover")
	return rt
}

func TestPrivateFirstStart(t *testing.T) {
	// Sequential because the fixture sets environment variables.
	h := newPrivateFixture(t)
	cfg := RuntimeConfig{BaseDir: t.TempDir(), WorkflowsDir: t.TempDir()}
	h.seed("INSERT INTO agents(name,image_ref) VALUES ('worker','bare')")
	rt := h.start(cfg)
	checkSchemaRows(t, h.db.reader, "SELECT prefix FROM task_queues", "TASK")
	checkSchemaRows(t, h.db.reader, "SELECT task_key FROM tasks")
	checkSchemaRows(t, h.db.reader, "SELECT sequence FROM task_events WHERE kind='task.queue_created'", "1")
	actor := tasks.CustomerActor("test")
	task, err := rt.service.CreateTask(t.Context(), actor, tasks.CreateTaskInput{Queue: "TASK", Title: "Build"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rt.service.RebindAgentPool(t.Context(), actor, "TASK", "devs", []string{"worker"}, 0, ""); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		h.reopen()
		rt = h.start(cfg)
		got, err := rt.service.GetTask(t.Context(), actor, task.Key)
		if err != nil || got.Task.Title != task.Title {
			t.Fatalf("reopened task: %+v, %v", got.Task, err)
		}
		checkSchemaRows(t, h.db.reader, "SELECT sequence FROM task_events WHERE kind='task.queue_created'", "1")
		(&referenceTrace{h: h}).checkMembers("worker")
	}
	checkSchemaRows(t, h.core.Reader(), "SELECT name FROM sqlite_schema WHERE name IN ('tasks','task_agent_pool_members')")
}

func TestPrivateWorkflowRestart(t *testing.T) {
	// Sequential because the fixture sets environment variables.
	h := newPrivateFixture(t)
	cfg := h.populate()
	for range 2 {
		h.reopen()
		rt := h.start(cfg)
		m, err := rt.module.cfg.WorkflowImages.Inspect("demo", "latest")
		if err != nil {
			t.Fatal(err)
		}
		checkSchemaRows(t, h.db.reader, "SELECT workflow_digest FROM task_queue_workflows WHERE queue_prefix='FIX'", m.Digest)
		checkSchemaRows(t, h.db.reader, "SELECT task_key FROM tasks ORDER BY id", "FIX-abcd", "FIX-2345")
		// An all-digit random suffix is a valid key. It must still resolve
		// directly after each restart without creating an alias.
		detail, err := rt.service.GetTask(t.Context(), tasks.CustomerActor("test"), "FIX-2345")
		if err != nil || detail.Task.Key != "FIX-2345" {
			t.Fatalf("all-digit key on restart = %+v, %v", detail.Task, err)
		}
		checkSchemaRows(t, h.db.reader, "SELECT old_key FROM task_key_aliases")
		checkSchemaRows(t, h.db.reader, "SELECT seq FROM task_event_cursor WHERE name='customer'", "9007199254740993")
		checkSchemaRows(t, h.db.reader, "SELECT incarnation||':'||completion_seq||':'||completion_id FROM goal_owners", h.identity("worker")+":23:iteration-93")
		checkSchemaRows(t, h.db.reader, "SELECT generation FROM goal_owner_epoch", "17")
		h.adopt(rt)
	}
	h.checkMailReplay()
	h.checkNewWrites()
}
