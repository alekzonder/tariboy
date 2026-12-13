package tasksmodule

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/moduleapi"
	"github.com/alekzonder/tariboy/internal/moduleapi/moduleapitest"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
)

func (h *rehearsal) poolClient(wrap func(http.Handler) http.Handler) *modkit.Client {
	api := moduleapi.New(h.apiConfig())
	h.t.Cleanup(api.StopOperations)
	var handler http.Handler = api
	if wrap != nil {
		handler = wrap(api)
	}
	return moduleapitest.Serve(h.t, handler, h.env.Token)
}

func (h *rehearsal) privateService(client *modkit.Client) *tasks.Service {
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
	h           *rehearsal
	beforePatch func(modproto.AgentReferencePatch)
	shorten     bool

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
		case r.Method == http.MethodPost:
			tr.h.t.Error("admission attempted handover confirmation")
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
		if rec.Code == http.StatusConflict {
			tr.conflicts++
		}
		if tr.shorten && r.URL.Query().Get("offset") == "500" {
			rec.Body.Truncate(rec.Body.Len() / 2)
		}
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
	})
}

func TestPoolReferenceAdmission(t *testing.T) {
	// Sequential for the rehearsal's temporary grant.
	h := newRehearsal(t)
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
	reject("before import", h.verifyPair)
	h.transfer(4, "ack")
	reject("unconfirmed", h.verifyPair)
	h.transfer(4, "")
	h.reopen()
	reject("missing pair", nil)
	reject("wrong pair", func(context.Context) error { return errors.New("wrong pair") })
	last := handoverTables[len(handoverTables)-1]
	h.privateExec("UPDATE handover_tables SET confirmed=0 WHERE table_name=?", last)
	reject("last mark unconfirmed", h.verifyPair)
	h.privateExec("UPDATE handover_tables SET confirmed=1 WHERE table_name=?", last)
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
	extra := modproto.AgentReference{Name: "unused", Incarnation: schemaRows(t, h.core.Reader(), "SELECT incarnation FROM agent_identities WHERE name='unused'")[0]}
	if _, err := h.poolClient(nil).PatchAgentReferences(t.Context(), modproto.AgentReferencePatch{Version: "0", Hold: []modproto.AgentReference{extra}}); err != nil {
		t.Fatal(err)
	}
	trace.mu.Lock()
	h.project = func(views []modproto.AgentView) ([]modproto.AgentView, error) {
		return slices.DeleteFunc(views, func(v modproto.AgentView) bool { return v.Name == "unused" }), nil
	}
	trace.mu.Unlock()
	reject("missing agent for an extra reference", h.verifyPair)
	trace.mu.Lock()
	h.project = nil
	trace.mu.Unlock()
	if _, err := h.core.DB.Exec("DELETE FROM module_handover WHERE table_name=?", last); err != nil {
		t.Fatal(err)
	}
	reject("missing final core receipt", h.verifyPair)
}

func TestPoolReferenceReconcile(t *testing.T) {
	// Sequential for the rehearsal's temporary grant. A disabled worker
	// belongs to two queues. The other members span two batches.
	h := newRehearsal(t)
	h.populate()
	h.seed(`
		INSERT INTO task_agent_pools VALUES(2,'TASK','others',1,'then','now');
		INSERT INTO task_agent_pool_members VALUES(2,'worker',1);
		WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<500)
		INSERT INTO agents(name,image_ref) SELECT 'a'||i,'bare' FROM n;
		INSERT INTO task_agent_pool_members SELECT 2,name,rowid+2 FROM agents WHERE name LIKE 'a%';
		INSERT INTO agents(name,image_ref) VALUES ('unused','bare');`)
	h.transfer(1000, "")
	ctx := t.Context()
	client := h.poolClient(nil)
	extra := modproto.AgentReference{Name: "unused", Incarnation: schemaRows(t, h.core.Reader(), "SELECT incarnation FROM agent_identities WHERE name='unused'")[0]}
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
	// Sequential for the rehearsal's temporary grant.
	h := newRehearsal(t)
	h.transfer(4, "")
	trace := &referenceTrace{h: h}
	h.privateService(h.poolClient(trace.wrap))
	trace.mu.Lock()
	defer trace.mu.Unlock()
	if len(trace.patches) != 1 || trace.patches[0].Version != "0" || len(trace.patches[0].Hold)+len(trace.patches[0].Release) != 0 {
		t.Fatal("expected one empty conditional patch")
	}
}

func TestPoolReferenceDelayedRelease(t *testing.T) {
	// Sequential for the rehearsal's temporary grant.
	for name, releaseFirst := range map[string]bool{"release first": true, "empty patch first": false} {
		t.Run(name, func(t *testing.T) {
			h := newRehearsal(t)
			h.populate()
			h.transfer(4, "")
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
	// Sequential for the rehearsal's temporary grant.
	h := newRehearsal(t)
	h.transfer(4, "")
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
