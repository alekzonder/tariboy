package tasksmodule

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
)

func (h *privateFixture) poolClient(wrap func(http.Handler) http.Handler) *modkit.Client {
	api := moduleapi.New(h.apiConfig())
	h.t.Cleanup(api.StopOperations)
	var handler http.Handler = api
	if wrap != nil {
		handler = wrap(api)
	}
	return moduleapitest.Serve(h.t, handler, h.env.Token)
}

func (h *privateFixture) privateService(client *modkit.Client) *tasks.Service {
	h.t.Helper()
	svc := tasks.NewService(h.db.writer, "test", nil)
	if err := h.db.preparePoolReferences(h.t.Context(), svc, client, h.verifyPair); err != nil {
		h.t.Fatal(err)
	}
	return svc
}

// Observe the real authenticated requests. Inject faults at the wire so
// pagination, version checks and error classification still use the SDK.
type referenceTrace struct {
	h           *privateFixture
	beforePatch func(modproto.AgentReferencePatch)
	afterPatch  func(modproto.AgentReferencePatch)
	shorten     bool
	losePatch   int

	mu                            sync.Mutex
	patches                       []modproto.AgentReferencePatch
	projections, reads, conflicts int
}

func (tr *referenceTrace) wrap(api http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tr.mu.Lock()
		defer tr.mu.Unlock()
		if tr.h.db.writer.Stats().InUse != 0 || tr.h.db.reader.Stats().InUse != 0 {
			tr.h.t.Error("private SQL connection held during module request")
		}
		switch {
		case strings.HasPrefix(r.URL.Path, modproto.APIPrefix+"handover/"):
			tr.h.t.Error("private service attempted a handover request")
		case r.Method == http.MethodPatch:
			body, err := io.ReadAll(r.Body)
			var p modproto.AgentReferencePatch
			if err != nil || json.Unmarshal(body, &p) != nil {
				tr.h.t.Error("invalid reference patch")
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			tr.patches = append(tr.patches, p)
			if tr.beforePatch != nil {
				tr.beforePatch(p)
			}
		case r.URL.Path == modproto.APIPrefix+"agents":
			tr.projections++
		case r.URL.Path == modproto.APIPrefix+"agent-references":
			tr.reads++
		}
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, r)
		if tr.afterPatch != nil && r.Method == http.MethodPatch {
			tr.afterPatch(tr.patches[len(tr.patches)-1])
		}
		if rec.Code == http.StatusConflict {
			tr.conflicts++
		}
		if tr.shorten && r.URL.Query().Get("offset") == "500" {
			rec.Body.Truncate(rec.Body.Len() / 2)
		}
		if r.Method == http.MethodPatch && len(tr.patches) == tr.losePatch {
			rec.Body.Reset() // the core committed, but the reply never arrived
		}
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
	})
}

func TestPrivateReplacementCannotReleaseReferences(t *testing.T) {
	// Sequential because the fixture sets environment variables.
	h := protectedPool(t)
	h.stop()
	h.dir = privateDatabaseDir(t)
	h.open()
	trace := &referenceTrace{h: h}
	svc := tasks.NewService(h.db.writer, "test", nil)
	if err := h.db.preparePoolReferences(t.Context(), svc, h.poolClient(trace.wrap), h.verifyPair); err == nil {
		t.Fatal("accepted a different private database")
	}
	trace.checkEdits(0)
	checkSchemaRows(t, h.core.Reader(), "SELECT agent FROM module_agent_references", "worker")
}

func TestPoolReferenceAdmission(t *testing.T) {
	// Sequential because the fixture sets environment variables.
	h := newPrivateFixture(t)
	h.populate()
	trace := &referenceTrace{h: h}
	client := h.poolClient(trace.wrap)
	reject := func(why string, verify func(context.Context) error) {
		t.Helper()
		svc := tasks.NewService(h.db.writer, "test", nil)
		err := h.db.preparePoolReferences(t.Context(), svc, client, verify)
		trace.mu.Lock()
		defer trace.mu.Unlock()
		if err == nil || len(trace.patches) != 0 {
			t.Fatalf("%s: err=%v patches=%d", why, err, len(trace.patches))
		}
	}
	reject("missing pair", nil)
	reject("wrong pair", func(context.Context) error { return errors.New("wrong pair") })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	svc := tasks.NewService(h.db.writer, "test", nil)
	err := h.db.preparePoolReferences(ctx, svc, client, func(context.Context) error { cancel(); return nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("verification cancellation: %v", err)
	}
	trace.checkEdits(0)
	if trace.projections != 0 {
		t.Fatal("read agents before verifying the installation")
	}
	id := schemaRows(t, h.db.reader, "SELECT incarnation FROM pool_member_identities")[0]
	for _, fault := range []string{
		"DELETE FROM pool_member_identities",
		"INSERT INTO pool_member_identities VALUES ('unused',lower(hex(randomblob(16))))",
		"UPDATE pool_member_identities SET incarnation=lower(hex(randomblob(16)))",
		"PRAGMA ignore_check_constraints=ON; UPDATE pool_member_identities SET incarnation=CAST(incarnation AS BLOB); PRAGMA ignore_check_constraints=OFF",
		"UPDATE task_agent_pool_members SET agent=CAST(agent AS BLOB); UPDATE pool_member_identities SET agent=CAST(agent AS BLOB)",
	} {
		h.privateExec(fault)
		reject(fault, h.verifyPair)
		h.privateExec("UPDATE task_agent_pool_members SET agent='worker'; DELETE FROM pool_member_identities; INSERT INTO pool_member_identities VALUES('worker',?)", id)
	}
	// A damaged projection of an extra hold must also stop the pass before
	// the service reserves the missing worker or releases the extra.
	h.seed("INSERT INTO agents(name,image_ref) VALUES ('unused','bare')")
	extra := modproto.AgentReference{Name: "unused", Incarnation: h.identity("unused")}
	if _, err := h.poolClient(nil).PatchAgentReferences(t.Context(), modproto.AgentReferencePatch{Version: "0", Hold: []modproto.AgentReference{extra}}); err != nil {
		t.Fatal(err)
	}
	trace.mu.Lock()
	h.project = func(views []modproto.AgentView) ([]modproto.AgentView, error) {
		return slices.DeleteFunc(views, func(v modproto.AgentView) bool { return v.Name == "unused" }), nil
	}
	trace.mu.Unlock()
	reject("missing agent for an extra reference", h.verifyPair)
}

func TestPoolReferenceReconcile(t *testing.T) {
	// Sequential because the fixture sets environment variables.
	// A disabled worker belongs to two queues. Other members span two batches.
	h := newPrivateFixture(t)
	h.populate()
	h.seed(`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<500)
		INSERT INTO agents(name,image_ref) SELECT 'a'||i,'bare' FROM n;
		INSERT INTO agents(name,image_ref) VALUES ('unused','bare');`)
	h.privateExec(`INSERT INTO task_agent_pools VALUES(2,'TASK','others',1,'then','now');
		INSERT INTO task_agent_pool_members VALUES(2,'worker',1);`)
	ctx := t.Context()
	client := h.poolClient(nil)
	views, err := client.Agents(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := h.db.writer.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for i, view := range views {
		if !strings.HasPrefix(view.Name, "a") {
			continue
		}
		if _, err := tx.Exec("INSERT INTO task_agent_pool_members VALUES(2,?,?)", view.Name, i+2); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec("INSERT INTO pool_member_identities VALUES(?,?)", view.Name, view.Incarnation); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	extra := modproto.AgentReference{Name: "unused", Incarnation: h.identity("unused")}
	seed, err := client.PatchAgentReferences(ctx, modproto.AgentReferencePatch{Version: "0", Hold: []modproto.AgentReference{extra}})
	if err != nil {
		t.Fatal(err)
	}
	trace := &referenceTrace{h: h}
	svc := h.privateService(h.poolClient(trace.wrap))
	set, err := client.AgentReferences(ctx)
	if err != nil || set.Total != 501 || set.References[500].Name != "worker" {
		t.Fatalf("reconciled total=%d err=%v", set.Total, err)
	}
	if err := svc.ReconcilePoolReferences(ctx); err != nil {
		t.Fatal(err)
	}
	short := &referenceTrace{h: h, shorten: true}
	if err := h.db.preparePoolReferences(ctx, tasks.NewService(h.db.writer, "test", nil), h.poolClient(short.wrap), h.verifyPair); err == nil {
		t.Fatal("accepted a truncated second reference page")
	}
	short.mu.Lock()
	defer short.mu.Unlock()
	if short.reads != 2 || len(short.patches) != 0 {
		t.Fatal("patched before completing all reference pages")
	}
	trace.mu.Lock()
	defer trace.mu.Unlock()
	p := trace.patches
	if len(p) != 4 || p[0].Version != seed.Version || !slices.Equal(p[0].Hold, set.References[:500]) ||
		!slices.Equal(p[1].Hold, set.References[500:]) || !slices.Equal(p[2].Release, []modproto.AgentReference{extra}) ||
		p[3].Version != set.Version || len(p[3].Hold)+len(p[3].Release) != 0 || trace.reads != 3 {
		t.Fatalf("wrong hold, release or confirmation sequence (%d patches, %d reads)", len(p), trace.reads)
	}
}

func TestPoolReferenceEmpty(t *testing.T) {
	// Sequential because the fixture sets environment variables.
	h := newPrivateFixture(t)
	trace := &referenceTrace{h: h}
	h.privateService(h.poolClient(trace.wrap))
	trace.mu.Lock()
	defer trace.mu.Unlock()
	if len(trace.patches) != 1 || trace.patches[0].Version != "0" || len(trace.patches[0].Hold)+len(trace.patches[0].Release) != 0 {
		t.Fatal("expected one empty conditional patch")
	}
}

func TestPoolReferenceDelayedRelease(t *testing.T) {
	// Sequential because the fixture sets environment variables.
	for name, releaseFirst := range map[string]bool{"release first": true, "empty patch first": false} {
		t.Run(name, func(t *testing.T) {
			h := newPrivateFixture(t)
			h.populate()
			client := h.poolClient(nil)
			h.privateService(client)
			set, err := client.AgentReferences(t.Context())
			if err != nil || set.Total != 1 {
				t.Fatalf("initial references: %v, %v", set, err)
			}
			// The old request already has its version. Let the server receive
			// it only after the new instance has read the same set.
			arrived, proceed := make(chan struct{}), make(chan struct{})
			old := h.poolClient(func(api http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					close(arrived)
					select {
					case <-proceed:
						api.ServeHTTP(w, r)
					case <-r.Context().Done():
					}
				})
			})
			done := make(chan error, 1)
			go func() {
				_, err := old.PatchAgentReferences(t.Context(), modproto.AgentReferencePatch{Version: set.Version, Release: set.References})
				done <- err
			}()
			select {
			case <-arrived:
			case err := <-done:
				t.Fatalf("release never reached the barrier: %v", err)
			}
			h.reopen()
			trace := &referenceTrace{h: h}
			if releaseFirst {
				trace.beforePatch = func(p modproto.AgentReferencePatch) {
					if p.Version == set.Version {
						close(proceed)
						if err := <-done; err != nil {
							t.Errorf("release lost: %v", err)
						}
					}
				}
			}
			h.privateService(h.poolClient(trace.wrap))
			if !releaseFirst {
				close(proceed)
				var ce *modkit.CoreError
				if err := <-done; !errors.As(err, &ce) || ce.Status != http.StatusConflict || ce.Code != modproto.CodeReferenceConflict {
					t.Fatalf("stale release: %v", err)
				}
			}
			got, err := client.AgentReferences(t.Context())
			if err != nil || !slices.Equal(got.References, set.References) || got.Version == set.Version {
				t.Fatalf("protection lost: %v, %v", got, err)
			}
			trace.mu.Lock()
			defer trace.mu.Unlock()
			n := 1
			if releaseFirst {
				n = 2
			}
			if trace.reads != n || trace.projections != n || trace.conflicts != n-1 || len(trace.patches) != n ||
				len(trace.patches[0].Hold)+len(trace.patches[0].Release) != 0 || releaseFirst && !slices.Equal(trace.patches[1].Hold, set.References) {
				t.Fatalf("release first=%t: wrong reconciliation sequence", releaseFirst)
			}
		})
	}
}

func TestPoolReferenceConflictLimit(t *testing.T) {
	// Sequential because the fixture sets environment variables.
	h := newPrivateFixture(t)
	client := h.poolClient(nil)
	trace := &referenceTrace{h: h, beforePatch: func(p modproto.AgentReferencePatch) {
		if _, err := client.PatchAgentReferences(t.Context(), modproto.AgentReferencePatch{Version: p.Version}); err != nil {
			t.Errorf("intervening patch: %v", err)
		}
	}}
	svc := tasks.NewService(h.db.writer, "test", nil)
	err := h.db.preparePoolReferences(t.Context(), svc, h.poolClient(trace.wrap), h.verifyPair)
	trace.mu.Lock()
	defer trace.mu.Unlock()
	var ce *modkit.CoreError
	if !errors.As(err, &ce) || ce.Status != http.StatusConflict || ce.Code != modproto.CodeReferenceConflict ||
		trace.projections != 3 || trace.reads != 3 || trace.conflicts != 3 {
		t.Fatalf("three conflicts: err=%v reads=%d projections=%d conflicts=%d", err, trace.reads, trace.projections, trace.conflicts)
	}
}

// FIX/devs has a disabled member and an open visit. TASK has no pools.
func poolEditFixture(t *testing.T) (*tasks.Service, *referenceTrace) {
	t.Helper()
	h := newPrivateFixture(t)
	h.populate()
	h.seed("INSERT INTO agents(name,image_ref) VALUES ('next','bare'),('other','bare')")
	tr := &referenceTrace{h: h}
	svc := h.privateService(h.poolClient(tr.wrap))
	tr.mu.Lock()
	tr.patches, tr.reads = nil, 0
	tr.mu.Unlock()
	return svc, tr
}

func (tr *referenceTrace) checkEdits(reads int, want ...string) {
	t := tr.h.t
	t.Helper()
	tr.mu.Lock()
	defer tr.mu.Unlock()
	var got []string
	for _, p := range tr.patches {
		if len(p.Hold)+len(p.Release) == 0 {
			got = append(got, "confirm")
		}
		for _, ref := range p.Hold {
			got = append(got, "+"+ref.Name)
		}
		for _, ref := range p.Release {
			got = append(got, "-"+ref.Name)
		}
	}
	if tr.reads != reads || !slices.Equal(got, want) {
		t.Fatalf("reference reads=%d patches=%v, want %d %v", tr.reads, got, reads, want)
	}
}

func (tr *referenceTrace) checkMembers(names ...string) {
	h := tr.h
	h.t.Helper()
	checkSchemaRows(h.t, h.db.reader, "SELECT DISTINCT agent FROM task_agent_pool_members ORDER BY agent", names...)
	checkSchemaRows(h.t, h.core.Reader(), "SELECT agent FROM module_agent_references ORDER BY agent", names...)
	want := schemaRows(h.t, h.core.Reader(), "SELECT name||':'||incarnation FROM agent_identities JOIN module_agent_references ON agent=name ORDER BY name")
	checkSchemaRows(h.t, h.db.reader, "SELECT agent||':'||incarnation FROM pool_member_identities ORDER BY agent", want...)
}

func TestPoolReferenceEdit(t *testing.T) {
	// Sequential because the fixture sets environment variables.
	svc, tr := poolEditFixture(t)
	ctx, actor := t.Context(), tasks.CustomerActor("test")
	set := func(pool string, rev int64, agents ...string) (tasks.AgentPool, error) {
		return svc.RebindAgentPool(ctx, actor, " fix ", pool, agents, rev, "")
	}
	if _, err := set("extra", 1, "next"); tasks.ErrorCode(err) != "revision_conflict" {
		t.Fatal(err)
	}
	if _, err := set("devs", 0, "next"); tasks.ErrorCode(err) != "revision_conflict" {
		t.Fatal(err)
	}
	if _, err := set("devs", 3); tasks.ErrorCode(err) != "workflow_pool_empty" {
		t.Fatalf("required pool: %v", err)
	}
	if _, err := svc.DeleteAgentPool(ctx, actor, "FIX", "devs", 3, ""); tasks.ErrorCode(err) != "workflow_pool_empty" {
		t.Fatalf("open visit: %v", err)
	}
	tr.checkEdits(0)
	if pool, err := set(" extra ", 0, "agent:other", "next", "other"); err != nil || !slices.Equal(pool.Agents, []string{"next", "other"}) {
		t.Fatalf("created: %+v %v", pool, err)
	}
	tr.h.privateExec("UPDATE task_status_visits SET owner_pool='extra' WHERE id=1")
	if _, err := svc.DeleteAgentPool(ctx, actor, "FIX", "extra", 1, ""); tasks.ErrorCode(err) != "workflow_pool_empty" {
		t.Fatalf("delete with only an open visit: %v", err)
	}
	tr.h.privateExec("UPDATE task_status_visits SET owner_pool='devs' WHERE id=1")
	if pool, err := set("extra", 1, "next"); err != nil || pool.Revision != 2 {
		t.Fatalf("rebound: %+v %v", pool, err)
	}
	tr.checkEdits(0, "+next", "+other", "+next", "-other")
	tr.checkMembers("next", "worker")
	if _, err := set("extra", 2); err != nil {
		t.Fatal(err)
	}
	tr.checkEdits(0, "+next", "+other", "+next", "-other", "-next")
	tr.checkMembers("worker")
	tr.h.privateExec("UPDATE pool_member_identities SET incarnation=lower(hex(randomblob(16)))")
	if _, err := set("extra", 3, "worker"); err == nil {
		t.Fatal("ignored other pool's saved incarnation")
	}
	tr.checkEdits(0, "+next", "+other", "+next", "-other", "-next")
}

func TestPoolReferenceReplay(t *testing.T) {
	// Sequential because the fixture sets environment variables.
	svc, tr := poolEditFixture(t)
	ctx, actor := t.Context(), tasks.CustomerActor("test")
	signals := 0
	svc.SetGoalSignal(func() { signals++ })
	set, err := svc.RebindAgentPool(ctx, actor, "TASK", "any", []string{"next"}, 0, "key")
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := svc.RebindAgentPool(ctx, actor, "FIX", "devs", []string{"other"}, 9, "key")
	if err != nil || !reflect.DeepEqual(replayed, set) || signals != 1 {
		t.Fatalf("replay %+v signals=%d err=%v", replayed, signals, err)
	}
	tr.checkEdits(0, "+next")
	deleted, err := svc.DeleteAgentPool(ctx, actor, "TASK", "any", 1, "key")
	if err != nil {
		t.Fatal(err)
	}
	again, err := svc.DeleteAgentPool(ctx, actor, "FIX", "devs", 9, "key")
	if err != nil || again != deleted || signals != 2 {
		t.Fatalf("delete replay %+v signals=%d err=%v", again, signals, err)
	}
	tr.checkEdits(0, "+next", "-next")
	// A stored reply becomes visible only after preflight. The final
	// writer must skip both the event and the wake, then drop the spare hold.
	tr.mu.Lock()
	tr.beforePatch = func(p modproto.AgentReferencePatch) {
		if len(p.Hold) == 0 {
			return
		}
		if _, err := tr.h.db.writer.Exec(`INSERT INTO task_idempotency
			SELECT actor,action,'late',response,created_at FROM task_idempotency
			WHERE action='rebind_agent_pool' AND idempotency_key='key'`); err != nil {
			t.Error(err)
		}
	}
	tr.mu.Unlock()
	late, err := svc.RebindAgentPool(ctx, actor, "FIX", "devs", []string{"other"}, 3, "late")
	if err != nil || !reflect.DeepEqual(late, set) || signals != 2 {
		t.Fatalf("writer replay %+v signals=%d err=%v", late, signals, err)
	}
	tr.checkEdits(0, "+next", "-next", "+other", "-other")
	tr.checkMembers("worker")
	checkSchemaRows(t, tr.h.db.reader, "SELECT kind FROM task_events WHERE kind LIKE 'task.agent_pool_%' ORDER BY sequence", "task.agent_pool_rebound", "task.agent_pool_deleted")
}

func TestPoolReferenceSharedMember(t *testing.T) {
	// Sequential because the fixture sets environment variables.
	svc, tr := poolEditFixture(t)
	ctx, actor := t.Context(), tasks.CustomerActor("test")
	if _, err := svc.RebindAgentPool(ctx, actor, "TASK", "devs", []string{"worker"}, 0, ""); err != nil {
		t.Fatal(err)
	}
	tr.checkEdits(0, "+worker")
	// Hold the FIX rebind at reservation while a delete in TASK starts.
	arrived, proceed := make(chan struct{}), make(chan struct{})
	tr.mu.Lock()
	tr.beforePatch = func(p modproto.AgentReferencePatch) {
		if len(p.Hold) != 0 {
			close(arrived)
			<-proceed
		}
	}
	tr.mu.Unlock()
	done := make(chan error, 1)
	go func() { _, err := svc.RebindAgentPool(ctx, actor, "FIX", "devs", []string{"next"}, 3, ""); done <- err }()
	select {
	case <-arrived:
	case err := <-done:
		t.Fatalf("no hold: %v", err)
	}
	// A delete that overtakes the hold could retire the shared identity.
	wait, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	_, err := svc.DeleteAgentPool(wait, actor, "TASK", "devs", 1, "")
	close(proceed)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("delete overtook reservation: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	tr.checkMembers("next", "worker")
	if _, err := svc.DeleteAgentPool(ctx, actor, "TASK", "devs", 1, ""); err != nil {
		t.Fatal(err)
	}
	tr.checkEdits(0, "+worker", "+next", "-worker")
	tr.checkMembers("next")
}

func TestPoolReferenceCleanupFault(t *testing.T) {
	// Sequential because the fixture sets environment variables.
	for _, fault := range []string{"hold reply", "final check", "local write", "commit", "cleanup read", "release reply"} {
		t.Run(fault, func(t *testing.T) {
			svc, tr := poolEditFixture(t)
			h := tr.h
			ctx, actor := t.Context(), tasks.CustomerActor("test")
			set := func(name string) (tasks.AgentPool, error) {
				return svc.RebindAgentPool(ctx, actor, "FIX", "devs", []string{name}, 3, "swap")
			}
			tr.mu.Lock()
			switch fault {
			case "hold reply":
				tr.losePatch = 1
			case "final check":
				tr.beforePatch = func(p modproto.AgentReferencePatch) {
					if len(tr.patches) == 1 {
						if _, err := h.db.writer.Exec("UPDATE task_agent_pools SET revision=4 WHERE id=1"); err != nil {
							t.Error(err)
						}
					}
				}
			case "local write":
				h.privateExec("CREATE TEMP TRIGGER fail BEFORE INSERT ON task_idempotency BEGIN SELECT RAISE(ABORT,'rollback'); END")
			case "commit":
				// Fail at COMMIT, after all statements have succeeded.
				h.privateExec(`CREATE TEMP TABLE deferred_fk (id INTEGER PRIMARY KEY,
					missing INTEGER REFERENCES deferred_fk(id) DEFERRABLE INITIALLY DEFERRED);
					CREATE TEMP TRIGGER fail BEFORE INSERT ON task_idempotency BEGIN
					INSERT INTO deferred_fk VALUES (1,2); END`)
			case "cleanup read":
				closed, err := sql.Open("sqlite", ":memory:")
				if err != nil {
					t.Fatal(err)
				}
				closed.Close()
				svc.SetGoalSignal(func() { svc.SetReader(closed) })
			case "release reply":
				tr.losePatch = 2
			}
			tr.mu.Unlock()
			pool, err := set("next")
			svc.SetGoalSignal(nil)
			svc.SetReader(h.db.reader)
			if fault == "cleanup read" || fault == "release reply" {
				if err != nil || pool.Revision != 4 {
					t.Fatalf("lost committed result: %+v %v", pool, err)
				}
				if again, err := set("other"); err != nil || !reflect.DeepEqual(pool, again) {
					t.Fatalf("lost replay %+v %v", again, err)
				}
				if fault == "cleanup read" {
					tr.checkEdits(0, "+next")
				} else {
					tr.checkEdits(0, "+next", "-worker")
				}
			} else {
				if err == nil {
					t.Fatal("unexpected success")
				}
				if fault == "hold reply" || fault == "commit" {
					tr.checkEdits(0, "+next")
				} else {
					tr.checkEdits(0, "+next", "-next")
				}
				checkSchemaRows(t, h.db.reader, "SELECT agent FROM task_agent_pool_members", "worker")
				checkSchemaRows(t, h.db.reader, "SELECT agent FROM pool_member_identities", "worker")
				checkSchemaRows(t, h.db.reader, "SELECT kind FROM task_events WHERE kind='task.agent_pool_rebound'")
				if fault == "local write" || fault == "commit" {
					h.privateExec("DROP TRIGGER fail")
				}
			}
			if _, err := svc.RebindAgentPool(ctx, actor, "TASK", "other", []string{"other"}, 0, "fresh"); err != nil {
				t.Fatal(err)
			}
			tr.mu.Lock()
			defer tr.mu.Unlock()
			if tr.reads != 1 {
				t.Fatalf("repair reads = %d, want 1", tr.reads)
			}
			if fault == "cleanup read" || fault == "release reply" {
				tr.checkMembers("next", "other")
			} else {
				tr.checkMembers("other", "worker")
			}
		})
	}
}

func TestPoolReferenceCleanupFaultHiddenMember(t *testing.T) {
	// Sequential because the fixture sets environment variables.
	svc, tr := poolEditFixture(t)
	ctx, actor := t.Context(), tasks.CustomerActor("test")
	if _, err := svc.RebindAgentPool(ctx, actor, "TASK", "extra", []string{"other", "worker"}, 0, ""); err != nil {
		t.Fatal(err)
	}
	// SQLite compares a BLOB unequal to the identical bytes bound as TEXT.
	// Damage the second name after commit. Even the first must stay held.
	svc.SetGoalSignal(func() {
		tr.h.privateExec("UPDATE task_agent_pool_members SET agent=CAST(agent AS BLOB); UPDATE pool_member_identities SET agent=CAST(agent AS BLOB)")
	})
	if _, err := svc.DeleteAgentPool(ctx, actor, "TASK", "extra", 1, ""); err != nil {
		t.Fatal(err)
	}
	tr.checkEdits(0, "+other", "+worker")
}
