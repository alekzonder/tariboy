package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/maintenance"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/plugins"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/coder/websocket"
)

func TestTasksModuleStopReason(t *testing.T) {
	t.Parallel()
	p := paths.New(t.TempDir())
	p.Runtime = testutil.ShortDir(t)
	reason := moduleStopReason(p)
	if got := reason(); got != modproto.StopReasonStop {
		t.Fatalf("unmarked stop = %q", got)
	}
	if err := os.WriteFile(p.HandoffMarker(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := reason(); got != modproto.StopReasonHandoff {
		t.Fatalf("marked stop = %q", got)
	}
}

// tasksSocket is the socket the daemon serves the supervised tasks module on:
// it lives in the runtime directory, the socket directory.
func tasksSocket(p paths.Paths) string {
	return filepath.Join(p.RuntimeDir(), "modules", "tasks.sock")
}

// unixClient is an HTTP client whose every request goes to sock.
func unixClient(sock string) *http.Client {
	return &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		},
	}}
}

// TestDaemonServesTasksThroughTheSupervisedModule checks that the task routes
// reach the supervised module: the operator route answers, the plugin listing
// shows the module running, and the module listens on its private socket.
func TestDaemonServesTasksThroughTheSupervisedModule(t *testing.T) {
	t.Parallel()
	d := startTasksDaemon(t, newModuleBase(t), Options{})
	waitAnswer(t, d.p.Socket(), "GET", "/api/task-queues", 200, `"queues"`)

	_, body := unixCall(t, d.p.Socket(), "GET", "/api/plugins", "")
	var listed struct {
		Result struct {
			Plugins []map[string]any `json:"plugins"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &listed); err != nil {
		t.Fatalf("plugin.ls = %s: %v", body, err)
	}
	found := false
	for _, p := range listed.Result.Plugins {
		if p["name"] == "tasks" {
			found = p["state"] == "running"
		}
	}
	if !found {
		t.Fatalf("plugin.ls has no running tasks module: %s", body)
	}

	sock := tasksSocket(d.p)
	fi, err := os.Stat(sock)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSocket == 0 || fi.Mode().Perm() != 0o600 {
		t.Fatalf("%s mode = %v, want a socket with 0600", sock, fi.Mode())
	}
	if code, body := unixCall(t, sock, "GET", "/health", ""); code != 200 {
		t.Fatalf("module /health = %d %s", code, body)
	}
	if fi, err := os.Stat(filepath.Dir(sock)); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("socket directory %v %v, want mode 0700", fi, err)
	}
	if _, err := os.Stat(filepath.Join(d.p.PluginsDir(), "tasks", "plugin.sock")); !os.IsNotExist(err) {
		t.Fatalf("<plugins>/tasks/plugin.sock: %v, want none", err)
	}
}

// TestDaemonServesTasksWithALongBaseDirectory starts a daemon whose base
// directory is too long for a socket under it, with a short runtime
// directory: every socket the daemon listens on, the supervised module's too,
// lives in the runtime directory, so the daemon starts and serves tasks.
func TestDaemonServesTasksWithALongBaseDirectory(t *testing.T) {
	t.Parallel()
	// Long enough that <base>/plugins/tasks/plugin.sock, the socket path
	// before the runtime directory held it, is over the limit.
	base := t.TempDir()
	if n := paths.MaxSockPath - 15 - len(base); n > 0 {
		base = filepath.Join(base, strings.Repeat("b", n))
	}
	base = filepath.Join(base, "base")
	if len(base) <= paths.MaxSockPath-30 || paths.BindableSocketPath(filepath.Join(base, "plugins", "tasks", "plugin.sock")) == nil {
		t.Fatalf("base %s is not long enough", base)
	}
	storetest.Seed(t, paths.New(base).DB())
	runtime := testutil.ShortDir(t)
	d := startTasksDaemon(t, base, Options{runtimeDir: runtime})
	if d.p.RuntimeDir() != runtime {
		t.Fatalf("runtime directory = %s, want %s", d.p.RuntimeDir(), runtime)
	}
	waitAnswer(t, d.p.Socket(), "GET", "/api/task-queues", 200, `"queues"`)
	if code, body := unixCall(t, filepath.Join(runtime, "modules", "tasks.sock"), "GET", "/health", ""); code != 200 {
		t.Fatalf("module /health = %d %s", code, body)
	}
}

// TestSupervisedTasksModuleTokenIsAModuleIdentity calls the module API with the
// supervised module's token: it holds agents.read (200), not an unknown token (401).
func TestSupervisedTasksModuleTokenIsAModuleIdentity(t *testing.T) {
	t.Parallel()
	envs := make(chan taskLaunch, 1)
	d := startTasksDaemon(t, newModuleBase(t), Options{pluginRunner: taskRunner{before: func(env taskLaunch) {
		select {
		case envs <- env:
		default:
		}
	}}})
	var env taskLaunch
	select {
	case env = <-envs:
	case <-time.After(20 * time.Second):
		t.Fatal("the daemon never served the supervised tasks module")
	}
	if env.Token == "" {
		t.Fatal("the supervised module has no token")
	}
	req, err := http.NewRequest("GET", "http://unix/api/module/v1/agents", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+env.Token)
	resp, err := unixClient(d.p.Socket()).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"result":[]`) {
		t.Fatalf("module API with the tasks token = %d %s, want 200 with an empty agent list", resp.StatusCode, raw)
	}
}

func TestDaemonSkipsTasksWithModulesOff(t *testing.T) {
	t.Parallel()
	dir := testutil.ShortDir(t)
	marker := filepath.Join(dir, "discovered")
	if err := os.WriteFile(filepath.Join(dir, "tariboy-module-tasks"), []byte("#!/bin/sh\ntouch "+marker+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	d := startModuleDaemon(t, newModuleBase(t), dir, Options{Modules: "off", pluginRunner: taskRunner{before: func(taskLaunch) { t.Error("launched Tasks in off mode") }}})
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("discovered Tasks in off mode")
	}
	if code, body := unixCall(t, d.p.Socket(), "GET", "/api/task-queues", ""); code != 404 {
		t.Fatalf("queue route = %d, want 404: %s", code, body)
	}
}

func TestTaskMailThroughSupervisedModule(t *testing.T) {
	t.Parallel()
	d := startTasksDaemon(t, newModuleBase(t), Options{})
	d.createAgent(t, "worker", "context")
	if _, err := d.cl.Call("POST", "/api/task-queues", map[string]any{"prefix": "IN", "name": "Inbound"}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.cl.Call("POST", "/api/tasks", map[string]any{"queue": "IN", "title": "first", "assignee": "worker"}); err != nil {
		t.Fatal(err)
	}
	if !testutil.WaitFor(10*time.Second, func() bool { return len(assignedLetters(t, d.base)) == 1 }) {
		t.Fatalf("task.assigned letters = %+v; want one in the worker's inbox", assignedLetters(t, d.base))
	}
	if _, err := d.cl.Call("POST", "/api/task-queues/IN/workflow-triggers",
		map[string]any{"pattern": "user:*", "action": "create_task"}); err != nil {
		t.Fatal(err)
	}
	d.sendToQueue(t, "IN", "inbound incident")
	if !testutil.WaitFor(10*time.Second, func() bool { return tasksTitled(t, d.base, "IN", "inbound incident") == 1 }) {
		t.Fatal("the queue letter made no task")
	}
}

// TestReplyToATaskQuestionFollowsTheTasksManifest replies to a task.question
// through the operator API: the mail service refuses it with the rule the
// supervised tasks module's manifest declares.
func TestReplyToATaskQuestionFollowsTheTasksManifest(t *testing.T) {
	t.Parallel()
	d := startTasksDaemon(t, newModuleBase(t), Options{})
	waitAnswer(t, d.p.Socket(), "GET", "/api/task-queues", 200, `"queues"`)
	d.createAgent(t, "worker", "")
	code, body := unixCall(t, d.p.Socket(), "POST", "/api/mail",
		`{"as":"agent:worker","to":["user:customer"],"kind":"task.question","subject":"Question on DEV-1","text":"Which database?","data":{"task_key":"DEV-1"}}`)
	if code != http.StatusOK {
		t.Fatalf("send = %d %s", code, body)
	}
	var sent struct {
		Result struct {
			Letters []struct {
				ID string `json:"id"`
			} `json:"letters"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &sent); err != nil || len(sent.Result.Letters) != 1 {
		t.Fatalf("send = %s: %v", body, err)
	}
	id := sent.Result.Letters[0].ID
	code, body = unixCall(t, d.p.Socket(), "POST", "/api/mail/"+id+"/reply", `{"text":"postgres"}`)
	var refused struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &refused); err != nil {
		t.Fatalf("reply = %d %s: %v", code, body, err)
	}
	want := "letter " + id + ` is a task question; answer it on the task: ttasks comment DEV-1 "<answer>"`
	if code != http.StatusConflict || refused.Error.Code != "answer_on_task" || refused.Error.Message != want {
		t.Fatalf("reply = %d %s, want 409 answer_on_task %q", code, body, want)
	}
}

// TestTasksStreamWorksThroughTheOperatorAPI dials the task event stream on the
// daemon's socket and sees the hint of a task created afterwards.
func TestTasksStreamWorksThroughTheOperatorAPI(t *testing.T) {
	t.Parallel()
	d := startTasksDaemon(t, newModuleBase(t), Options{})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ws, resp, err := websocket.Dial(ctx, "ws://unix/api/tasks/ws",
		&websocket.DialOptions{HTTPClient: unixClient(d.p.Socket())})
	if err != nil {
		t.Fatalf("dial /api/tasks/ws: %v (response %+v)", err, resp)
	}
	defer ws.CloseNow()
	if _, err := d.cl.Call("POST", "/api/task-queues", map[string]any{"prefix": "WS", "name": "Stream"}); err != nil {
		t.Fatal(err)
	}
	raw, err := d.cl.Call("POST", "/api/tasks", map[string]any{"queue": "WS", "title": "streamed"})
	if err != nil {
		t.Fatal(err)
	}
	var task tasks.Task
	if err := json.Unmarshal(raw, &task); err != nil || task.Key == "" {
		t.Fatalf("created task = %s: %v", raw, err)
	}
	for {
		_, msg, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("no hint of %s: %v", task.Key, err)
		}
		var hint tasks.EventHint
		if err := json.Unmarshal(msg, &hint); err != nil {
			t.Fatal(err)
		}
		if hint.TaskKey == task.Key {
			return
		}
	}
}

// TestAgentTaskToolGoesThroughTheGateway calls the task tool route on the
// tools socket of an agent with the tasks capability and of one without.
func TestAgentTaskToolGoesThroughTheGateway(t *testing.T) {
	t.Parallel()
	checkAgentTaskTool(t, Options{})
}

func TestAgentTaskToolGoesThroughTheGatewayWithModulesOff(t *testing.T) {
	t.Parallel()
	checkAgentTaskTool(t, Options{Modules: "off"})
}

// checkAgentTaskTool starts a daemon with an agent that has the tasks
// capability and one without it, assigns a task to the first and checks that
// its tasks.mine tool returns that task: the agent's identity reaches the
// module through the gateway. The other agent gets plugin_disabled.
func checkAgentTaskTool(t *testing.T, opts Options) {
	t.Helper()
	base := testutil.ShortDir(t)
	storetest.Seed(t, paths.New(base).DB())
	// An agent has the capabilities of its image.
	buildBasicImage(t, filepath.Join(base, "images"), "tasks")
	buildTestImage(t, filepath.Join(base, "images"), "plain")
	d := startModuleDaemon(t, base, tasksModuleBinaries(t), opts)
	if opts.Modules != "off" {
		waitAnswer(t, d.p.Socket(), "GET", "/api/task-queues", 200, "TASK")
	}
	d.createAgent(t, "tasker", "context,tasks")
	if _, err := d.cl.Call("POST", "/api/agents", map[string]any{
		"name": "plain", "image": "plain:latest", "harness": "stub", "plugins": "context",
	}); err != nil {
		t.Fatal(err)
	}
	for _, agent := range []string{"tasker", "plain"} {
		if _, err := d.cl.Call("POST", "/api/agents/"+agent+"/start", nil); err != nil {
			t.Fatal(err)
		}
	}
	if opts.Modules == "off" {
		waitAnswer(t, toolsSocket(d.p, "tasker"), "POST", "/tools/tasks/mine", 503, modproto.CodeModuleUnavailable)
		waitAnswer(t, toolsSocket(d.p, "plain"), "POST", "/tools/tasks/mine", 404, "plugin_disabled")
		return
	}
	if _, err := d.cl.Call("POST", "/api/task-queues", map[string]any{"prefix": "AG", "name": "Agents"}); err != nil {
		t.Fatal(err)
	}
	raw, err := d.cl.Call("POST", "/api/tasks", map[string]any{"queue": "AG", "title": "for tasker", "assignee": "tasker"})
	if err != nil {
		t.Fatal(err)
	}
	var task struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(raw, &task); err != nil || task.Key == "" {
		t.Fatalf("create task = %s (%v)", raw, err)
	}
	waitAnswer(t, toolsSocket(d.p, "tasker"), "POST", "/tools/tasks/mine", 200, `"key":"`+task.Key+`"`)
	waitAnswer(t, toolsSocket(d.p, "plain"), "POST", "/tools/tasks/mine", 404,
		`{"error":{"code":"plugin_disabled","message":"command not available: plugin 'tasks' not enabled for this agent"},"ok":false}`)
}

func TestOperatorCannotReplaceSupervisedTasks(t *testing.T) {
	t.Parallel()
	d := startTasksDaemon(t, newModuleBase(t), Options{})
	pkg := t.TempDir()
	manifest := `{"name": "tasks", "version": "9.0.0", "protocol_version": 2, "exec": "run.sh"}`
	if err := os.WriteFile(filepath.Join(pkg, "plugin.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, "run.sh"), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	install, err := json.Marshal(map[string]any{"path": pkg})
	if err != nil {
		t.Fatal(err)
	}
	if code, body := unixCall(t, d.p.Socket(), "POST", "/api/plugins", string(install)); code != 409 || !strings.Contains(body, "name_reserved") {
		t.Fatalf("install over Tasks = %d %s", code, body)
	}
	if _, err := d.cl.Call("POST", "/api/plugins/tasks/restart", nil); err != nil {
		t.Fatal(err)
	}
	waitAnswer(t, d.p.Socket(), "GET", "/api/task-queues", 200, "TASK")
	if code, body := unixCall(t, d.p.Socket(), "GET", "/api/plugins/tasks", ""); code != http.StatusOK ||
		!strings.Contains(body, `"name":"tasks"`) || !strings.Contains(body, `"state":"running"`) {
		t.Fatalf("plugin inspect tasks = %d %s", code, body)
	}
	waitAnswer(t, d.p.Socket(), "GET", "/api/task-queues", 200, `"queues"`)
}

// An operator record and directory cannot opt into the trusted Tasks launch.
func TestDaemonRefusesForeignTasksRegistration(t *testing.T) {
	t.Parallel()
	base := newModuleBase(t)
	p := paths.New(base)
	fake := writeFakeModule(t)
	pkg := filepath.Join(p.PluginsDir(), "tasks", "1.0.0")
	if err := os.MkdirAll(pkg, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"plugin.json", "run.sh"} {
		raw, err := os.ReadFile(filepath.Join(fake.dir, rel))
		if err != nil {
			t.Fatal(err)
		}
		if rel == "plugin.json" {
			raw = []byte(strings.Replace(string(raw), `"name": "fake"`, `"name": "tasks"`, 1))
		}
		if err := os.WriteFile(filepath.Join(pkg, rel), raw, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	leftoverSock := filepath.Join(p.PluginsDir(), "tasks", "plugin.sock")
	for path, body := range map[string]string{
		filepath.Join(p.PluginsDir(), "tasks", "active-version"): "1.0.0\n",
		leftoverSock: "stale",
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	st, err := store.Open(p.DB())
	if err != nil {
		t.Fatal(err)
	}
	if err := plugins.NewStore(st, time.Now).Upsert(plugins.Record{
		Name: "tasks", Version: "1.0.0", Types: []string{}, ProtocolVersion: 2, Exec: "run.sh",
		Enabled: true, State: "installed", Health: "{}",
	}); err != nil {
		t.Fatal(err)
	}
	st.Close()

	d := startModuleDaemon(t, base, tasksModuleBinaries(t), Options{})
	waitAnswer(t, d.p.Socket(), "GET", "/api/task-queues", 503, "module_unavailable")
	if socketAnswers(tasksSocket(d.p)) {
		t.Fatal("served unverified Tasks")
	}
	// The operator plugin's directory keeps its stale socket file.
	if got, err := os.ReadFile(leftoverSock); err != nil || string(got) != "stale" {
		t.Fatalf("leftover plugin.sock = %q %v, want it unchanged", got, err)
	}
	// Stop the daemon first: a life of the plugin started at any point of
	// its run has recorded its start by the time the host has stopped it.
	d.stop()
	if records := fake.records(t); len(records) != 0 {
		t.Fatalf("the leftover tasks plugin started: %v", records)
	}
	st, err = store.Open(p.DB())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rec, ok, err := plugins.NewStore(st, time.Now).Get("tasks")
	if err != nil || !ok || rec.Version != "1.0.0" || rec.Exec != "run.sh" || !rec.Enabled || rec.Bundled || rec.State != "stopped" {
		t.Fatalf("foreign record = %+v %v %v, want original owner and no service", rec, ok, err)
	}
}

func seedExpiredTasks(t *testing.T, base string) *store.Store {
	t.Helper()
	st := storetest.OpenAt(t, paths.New(base).DB())
	startTasksDaemon(t, base, Options{}).stop()
	private := openTasksDB(t, base)
	old := store.FormatTime(time.Now().AddDate(0, 0, -100))
	if _, err := private.Exec(`
		INSERT INTO task_queues(prefix,name,created_at,updated_at) VALUES ('OLD','Old',?1,?1);
		INSERT INTO tasks(id,task_key,queue_prefix,parent_id,title,status,author,customer,created_at,updated_at,completed_at) VALUES
			(1,'OLD-root','OLD',NULL,'expired','done','user:customer','user:customer',?1,?1,?1),
			(2,'OLD-leaf','OLD',1,'expired','cancelled','user:customer','user:customer',?1,?1,?1);
		INSERT INTO task_idempotency(actor,action,idempotency_key,response,created_at) VALUES ('a','x','old','{}',?1)`, old); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestMaintenanceNightlyWithInvalidPlugin(t *testing.T) {
	t.Parallel()
	base := testutil.ShortDir(t)
	st := seedExpiredTasks(t, base)
	d := startTasksDaemon(t, base, Options{})
	if err := plugins.NewStore(st, nil).Upsert(plugins.Record{Name: "broken", Version: "1", ProtocolVersion: 2, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`UPDATE plugins SET types='invalid' WHERE name='broken'`); err != nil {
		t.Fatal(err)
	}
	res := runMaintenance(t, d.p.Socket())
	if !strings.Contains(res.Error, "list installed modules") || res.Deleted["tasks"] != 2 || res.Deleted["task_idempotency"] != 1 {
		t.Errorf("maintenance with an invalid plugin: %+v", res)
	}
	last, err := maintenance.New(st, "", nil, nil).LastResult()
	if err != nil || last == nil || last.Error != res.Error || last.Deleted["tasks"] != 2 || last.Deleted["task_idempotency"] != 1 {
		t.Errorf("persisted maintenance result = %+v, %v", last, err)
	}
	if got := tasksTitled(t, d.base, "OLD", "expired"); got != 0 {
		t.Fatalf("database still has %d expired tasks", got)
	}
}

func TestMaintenanceNightlyWithModulesOff(t *testing.T) {
	t.Parallel()
	base := testutil.ShortDir(t)
	seedExpiredTasks(t, base)
	dir := filepath.Join(base, "tasks", "OLD-root")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	d := startModuleDaemon(t, base, tasksModuleBinaries(t), Options{Modules: "off"})
	res := runMaintenance(t, d.p.Socket())
	if res.Error != "" || res.Deleted["tasks"] != 0 || res.Deleted["task_idempotency"] != 0 {
		t.Fatalf("maintenance with modules off: %+v", res)
	}
	d.stop()
	if got := tasksTitled(t, base, "OLD", "expired"); got != 2 {
		t.Fatalf("off mode retained %d expired tasks, want 2", got)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("expired task directory changed while off: %v", err)
	}
	d = startTasksDaemon(t, base, Options{})
	res = runMaintenance(t, d.p.Socket())
	if res.Error != "" || res.Deleted["tasks"] != 2 || res.Deleted["task_idempotency"] != 1 {
		t.Fatalf("maintenance after restart: %+v", res)
	}
	if got := tasksTitled(t, d.base, "OLD", "expired"); got != 0 {
		t.Fatalf("database still has %d expired tasks", got)
	}
	snapshots, err := filepath.Glob(filepath.Join(filepath.Dir(res.Backup), "modules", "tasks-*", "tasks.db"))
	if err != nil || len(snapshots) != 1 {
		t.Fatalf("private backups = %v, %v", snapshots, err)
	}
	var count int
	if err := existingTasksDB(t, snapshots[0]).QueryRow("SELECT count(*) FROM tasks WHERE title='expired'").Scan(&count); err != nil || count != 2 {
		t.Fatalf("snapshot = %d expired tasks, %v", count, err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("purged task directory: %v", err)
	}
}
