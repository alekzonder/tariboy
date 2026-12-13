package tasksmodule

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/moduleapi"
	"github.com/alekzonder/tariboy/internal/moduleapi/moduleapitest"
	"github.com/alekzonder/tariboy/internal/plugins"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/store/storetest"
)

const rehearsalModule = "tasks-handover-test"

type rehearsal struct {
	t    *testing.T
	core *store.Store
	dir  string
	db   *database
}

// Sequential tests only. Each owns a temporary grant and isolated paths.
// Neither the environment nor the SDK client exposes the source file path.
func newRehearsal(t *testing.T) *rehearsal {
	t.Helper()
	t.Setenv("TARIBOY_BASE_DIR", t.TempDir())
	t.Setenv("TARIBOY_RUNTIME_DIR", t.TempDir())
	t.Setenv("TARIBOY_HTTP_ADDR", "127.0.0.1:0")
	if _, ok := store.LegacyModuleTables[rehearsalModule]; ok {
		t.Fatal("test module already has a grant")
	}
	store.LegacyModuleTables[rehearsalModule] = slices.Clone(handoverTables)
	t.Cleanup(func() { delete(store.LegacyModuleTables, rehearsalModule) })
	dir := privateDatabaseDir(t)
	return &rehearsal{t, storetest.Open(t), dir, openTestDatabase(t, dir)}
}

func (h *rehearsal) reopen() {
	h.db = reopenHandoverDB(h.t, h.db, h.dir)
}

type socketTrace struct {
	gets, posts []string
	conflicts   int
}

// Intercept replies only after the actual authenticated handler runs, so
// a corrupt POST response still leaves a committed receipt in the core.
func (h *rehearsal) transfer(limit int, fault string) socketTrace {
	t := h.t
	t.Helper()
	reg := plugins.NewTokenRegistry(nil)
	token, err := reg.Mint(plugins.Identity{Name: rehearsalModule, Protocol: 2, Bundled: true, LegacyTables: handoverTables})
	if err != nil {
		t.Fatal(err)
	}
	newAPI := func() *moduleapi.API {
		api := moduleapi.New(moduleapi.Config{Tokens: reg, Handover: moduleapi.NewStoreHandover(h.core.DB, nil)})
		t.Cleanup(api.StopOperations)
		return api
	}
	api := newAPI()
	var mu sync.Mutex
	var trace socketTrace
	client := moduleapitest.Serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		table := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/module/v1/handover/"), "/done")
		if r.Method == http.MethodPost {
			trace.posts = append(trace.posts, table)
		} else {
			trace.gets = append(trace.gets, table)
		}
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		if fault == "compact" && table == "task_comments" && after > 0 {
			switch trace.conflicts {
			case 0:
				api = newAPI() // Lose the server's in-memory pass.
			case 1:
				if err := h.core.Compact(); err != nil {
					t.Error(err)
				}
			}
		}
		reply := httptest.NewRecorder()
		api.ServeHTTP(reply, r)
		if reply.Code == http.StatusConflict {
			trace.conflicts++
		}
		w.WriteHeader(reply.Code)
		_, _ = w.Write(trace.response(reply.Body.Bytes(), table, fault))
	}), token)
	err = h.db.importHandover(t.Context(), modkit.Env{Core: client}, limit)
	mu.Lock()
	defer mu.Unlock()
	wantFailure := fault == "missing" || fault == "damaged" || fault == "ack"
	if (err != nil) != wantFailure {
		t.Fatalf("fault=%q, transfer returned %v", fault, err)
	}
	return trace
}

func (trace socketTrace) response(body []byte, table, fault string) []byte {
	switch {
	case fault == "changed" && table == "task_event_cursor":
		return bytes.Replace(body, []byte(`"seq":123`), []byte(`"seq":124`), 1)
	case fault == "missing" && table == "tasks":
		return bytes.Replace(body, []byte(`"workflow_revision":null,`), nil, 1)
	case fault == "damaged" && table == "tasks":
		return bytes.Replace(body, []byte(`"budget_usd":1.125`), []byte(`"budget_usd":"damaged"`), 1)
	case fault == "ack" && len(trace.posts) == 7:
		return []byte(`{"ok":true,"result":{}}`)
	}
	return body
}

func TestHandoverSocket(t *testing.T) {
	// Sequential for the test module's temporary grant.
	h := newRehearsal(t)
	cfg := h.populate()
	for _, fault := range []string{"missing", "damaged"} {
		trace := h.transfer(1, fault)
		if len(trace.posts) != 0 || len(trace.gets) == 0 || trace.gets[len(trace.gets)-1] != "tasks" {
			t.Fatalf("%s: wrong stopping point", fault)
		}
		h.reopen()
		checkSchemaRows(t, h.db.reader, "SELECT id FROM tasks")
		checkSchemaRows(t, h.db.reader, "SELECT singleton FROM handover_ready")
		checkSchemaRows(t, h.core.Reader(), "SELECT table_name FROM module_handover")
	}
	trace := h.transfer(1, "ack")
	// Earlier tables are already marked and get one probe each.
	wantGets := slices.Insert(slices.Clone(handoverTables), slices.Index(handoverTables, "tasks"), "tasks")
	wantGets = slices.Insert(wantGets, slices.Index(wantGets, "task_notification_outbox"), "task_notification_outbox")
	if !slices.Equal(trace.gets, wantGets) || !slices.Equal(trace.posts, handoverTables[:7]) {
		t.Fatal("did not stop after the damaged acknowledgement")
	}
	h.reopen()
	checkSchemaRows(t, h.core.Reader(), "SELECT table_name FROM module_handover ORDER BY rowid", handoverTables[:7]...)
	checkSchemaRows(t, h.db.reader, "SELECT table_name FROM handover_tables WHERE confirmed=1 ORDER BY rowid", handoverTables[:6]...)
	trace = h.transfer(1, "")
	if !slices.Equal(trace.gets, handoverTables) || !slices.Equal(trace.posts, handoverTables[6:]) {
		t.Fatal("did not resume at the uncertain acknowledgement")
	}
	h.verify()
	h.startTwice(cfg)
	h.checkMailReplay()
	h.checkNewWrites()
}

func TestHandoverSocketEmpty(t *testing.T) {
	// Sequential for the test module's temporary grant.
	h := newRehearsal(t)
	h.seed(`DELETE FROM task_workflow_ingress_state;
	INSERT INTO task_events(sequence,event_id,queue_prefix,kind,actor,created_at) VALUES(25,'old','TASK','deleted','user:test','then');
	DELETE FROM task_events;`)
	trace := h.transfer(1, "")
	if !slices.Equal(trace.gets, handoverTables) || !slices.Equal(trace.posts, handoverTables) {
		t.Fatal("wrong empty handover requests")
	}
	h.verify()
	h.startTwice(RuntimeConfig{BaseDir: t.TempDir(), WorkflowsDir: t.TempDir()})
}

func TestHandoverSocketCompaction(t *testing.T) {
	// Sequential for the temporary grant and process-wide compaction generation.
	h := newRehearsal(t)
	h.seed(`INSERT INTO task_queues(prefix,name,created_at,updated_at) VALUES('FIX','Fixture','then','now');
	INSERT INTO tasks(id,task_key,queue_prefix,title,author,customer,created_at,updated_at)
	VALUES(1,'FIX-1','FIX','Task','user:test','user:test','then','now');
	INSERT INTO task_agent_goals VALUES('worker','FIX-1','then');
	WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<3001)
	INSERT INTO task_comments(task_id,author,body,created_at,updated_at)
	SELECT 1,'user:test','文字 '||i,'then','now' FROM n;`)
	trace := h.transfer(1000, "compact")
	// Two first pages and two conflicts, then a fresh four-page pass.
	i := slices.Index(handoverTables, "task_comments")
	want := slices.Insert(slices.Clone(handoverTables), i, slices.Repeat([]string{"task_comments"}, 7)...)
	if trace.conflicts != 2 || !slices.Equal(trace.gets, want) || !slices.Equal(trace.posts, handoverTables) {
		t.Fatalf("compaction: %+v", trace)
	}
	h.verify()
	h.startTwice(RuntimeConfig{BaseDir: t.TempDir(), WorkflowsDir: t.TempDir()})
}

// A valid but changed value is detectable only by the independent comparison.
// The module must read what the API served, even when it differs from disk.
func TestHandoverSocketWireOnly(t *testing.T) {
	// Sequential for the test module's temporary grant.
	h := newRehearsal(t)
	h.seed("INSERT INTO task_event_cursor VALUES('customer',123)")
	trace := h.transfer(1, "changed")
	if !slices.Equal(trace.gets, handoverTables) || !slices.Equal(trace.posts, handoverTables) {
		t.Fatal("wrong wire-only handover requests")
	}
	h.reopen()
	if h.equalTable("task_event_cursor") {
		t.Fatal("comparison missed damaged cursor or importer bypassed the API")
	}
	checkSchemaRows(t, h.core.Reader(), "SELECT seq FROM task_event_cursor", "123")
	checkSchemaRows(t, h.db.reader, "SELECT seq FROM task_event_cursor", "124")
}
