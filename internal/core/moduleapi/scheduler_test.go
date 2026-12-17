package moduleapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/loop"
	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/groupproto"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func scheduled(t *testing.T) (*conditionalMail, modproto.ScheduledMailRequest) {
	t.Helper()
	f := newConditionalMail(t)
	f.service.SetGroupServices(groupproto.Services{Call: func(_ context.Context, _, _ string, _, out any) error {
		f.lookups.Add(1)
		if !f.removing.Load() {
			out.(*groupproto.Snapshot).Groups = []groupproto.Group{{Name: "team", Members: []groupproto.Member{{Name: "worker", Incarnation: f.incarnation}}}}
		}
		return nil
	}})
	f.cfg.Reader = f.st.Reader()
	f.token = f.schedulerToken(t)
	return f, modproto.ScheduledMailRequest{
		Agent: "worker", Incarnation: f.incarnation, ScheduleID: "sch-1", NextFireAt: "2026-01-01T10:00:00.000000000Z",
		To: "group:team", Kind: "schedule.fire", Text: "wake", Data: map[string]any{},
	}
}

func TestScheduledMailRetry(t *testing.T) {
	t.Parallel()
	f, req := scheduled(t)
	h := moduleapi.New(f.cfg).PrivateHandler()
	lost := moduleapitest.Serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(httptest.NewRecorder(), r)
		w.WriteHeader(502)
	}), f.token)
	if err := lost.SendScheduledMail(t.Context(), req); err == nil {
		t.Fatal("missing response accepted")
	}
	f.checkMail(t, 1, 1)
	var sender, key string
	if err := f.st.DB.QueryRow("SELECT sender,idempotency_key FROM mail").Scan(&sender, &key); err != nil || sender != "system:schedule" || key != "schedule:sch-1:"+req.NextFireAt {
		t.Fatal(sender, key, err)
	}
	f.exec(t, "DELETE FROM mail")
	f.removing.Store(true)
	lookups, hooks := f.lookups.Load(), f.hooks.Load()
	f.host.StopEmbedded("scheduler")
	c := moduleapitest.Serve(t, moduleapi.New(f.cfg).PrivateHandler(), f.schedulerToken(t))
	if err := c.SendScheduledMail(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	req.Text = "changed"
	var denied *modproto.ServiceError
	if err := c.SendScheduledMail(t.Context(), req); !errors.As(err, &denied) || denied.Status != 409 {
		t.Fatalf("payload change: %v", err)
	}
	f.checkMail(t, 0, 0)
	if hooks == 0 || hooks != f.hooks.Load() || lookups != f.lookups.Load() {
		t.Fatal("replayed effects or resolved again")
	}
}

func TestScheduledMailAdmission(t *testing.T) {
	t.Parallel()
	for _, tc := range []string{"incarnation", "revoke", "grant", "disable", "stop", "remove", "write"} {
		t.Run(tc, func(t *testing.T) {
			f, req := scheduled(t)
			c := moduleapitest.Serve(t, moduleapi.New(f.cfg).PrivateHandler(), f.token)
			f.resolved = func() error {
				switch tc {
				case "incarnation":
					_, err := f.st.DB.Exec("DELETE FROM agents;" + addWorker)
					return err
				case "revoke":
					f.tokens.Revoke(f.token)
				case "grant":
					id, _ := f.tokens.Resolve(f.token)
					id.Permissions[0] = "mail.send"
				case "disable":
					_, err := f.st.DB.Exec("INSERT INTO module_disabled_periods(module,disabled_at) VALUES('scheduler','2026-01-02T00:00:00.000000000Z')")
					return err
				case "stop":
					close(f.done)
				case "remove":
					f.removing.Store(true)
				case "write":
					_, err := f.st.DB.Exec("CREATE TRIGGER refused BEFORE INSERT ON mail BEGIN SELECT RAISE(ABORT,'no'); END")
					return err
				}
				return nil
			}
			if err := c.SendScheduledMail(t.Context(), req); err == nil {
				t.Fatal("accepted")
			}
			f.checkMail(t, 0, 0)
			var n int
			if err := f.st.DB.QueryRow("SELECT COUNT(*) FROM module_effects").Scan(&n); err != nil || n != 0 || f.lookups.Load() == 0 || f.hooks.Load() != 0 {
				t.Fatal(n, err)
			}
		})
	}
}

func TestSchedulerPrivate(t *testing.T) {
	t.Parallel()
	f, req := scheduled(t)
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	valid := string(raw)
	a := moduleapi.New(f.cfg)
	for _, tc := range []struct {
		h           http.Handler
		token, body string
		status      int
	}{
		{a, f.token, "{}", 404},
		{a.PrivateHandler(), f.token, `{"from":"system:schedule",` + valid[1:], 400},
		{a.PrivateHandler(), f.token, `{"instant":true,` + valid[1:], 400},
		{a.PrivateHandler(), f.token, strings.Replace(valid, `"subject":"",`, "", 1), 400},
		{a.PrivateHandler(), f.token, strings.Replace(valid, `"notice":false`, `"notice":false,"notice":true`, 1), 400},
		{a.PrivateHandler(), "unknown", "{}", 401},
	} {
		r := httptest.NewRequest("POST", modproto.APIPrefix+"scheduler/mail", strings.NewReader(tc.body))
		r.Header.Set("Authorization", "Bearer "+tc.token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		tc.h.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatalf("%d: %s", w.Code, w.Body)
		}
	}
}

func TestSchedulerPeriods(t *testing.T) {
	t.Parallel()
	f, req := scheduled(t)
	f.exec(t, `INSERT INTO module_disabled_periods(module,disabled_at,enabled_at)
 SELECT m,'2026-01-01T00:00:00.000000000Z','2026-01-02T00:00:00.000000000Z' FROM (SELECT '' m UNION ALL SELECT 'reports' UNION ALL SELECT 'scheduler')`)
	c := moduleapitest.Serve(t, moduleapi.New(f.cfg).PrivateHandler(), f.token)
	periods, err := c.DisabledPeriods(t.Context(), 0)
	if err != nil || len(periods) != 2 || periods[0].ID != 1 || periods[1].ID != 3 {
		t.Fatal(periods, err)
	}
	if page, err := c.DisabledPeriods(t.Context(), 1); err != nil || len(page) != 1 || page[0] != periods[1] {
		t.Fatal(page, err)
	}
	if err := c.SendScheduledMail(t.Context(), req); err != nil {
		t.Fatal(err)
	}
}

func (f *conditionalMail) schedulerToken(t *testing.T) string {
	return f.register(t, moduleManifest{Name: "scheduler", ProtocolVersion: 2, Version: "1", Permissions: []string{"scheduler.callbacks"}, LegacyTables: []string{"scheduler_handover"}})
}

func TestSchedulerHandoverTrusted(t *testing.T) {
	f, _ := scheduled(t)
	f.cfg.Handover = moduleapi.NewStoreHandover(f.st.DB, nil)
	h := moduleapi.New(f.cfg)
	for method, suffix := range map[string]string{"GET": "", "POST": "/done"} {
		r := httptest.NewRequest(method, modproto.APIPrefix+"handover/scheduler_handover"+suffix, nil)
		r.Header.Set("Authorization", "Bearer "+f.token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("%d: %s", w.Code, w.Body)
		}
	}
}

func TestScheduledMailConcurrent(t *testing.T) {
	t.Parallel()
	f, req := scheduled(t)
	client := moduleapitest.Serve(t, moduleapi.New(f.cfg).PrivateHandler(), f.token)
	ready := make(chan struct{}, 2)
	proceed := make(chan struct{})
	f.resolved = func() error { ready <- struct{}{}; <-proceed; return nil }
	errs := make(chan error, 2)
	for range 2 {
		go func() { errs <- client.SendScheduledMail(t.Context(), req) }()
	}
	for range 2 {
		select {
		case <-ready:
		case err := <-errs:
			close(proceed)
			t.Fatalf("returned before resolution: %v", err)
		}
	}
	close(proceed)
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	f.checkMail(t, 1, 1)
	if f.hooks.Load() != 3 {
		t.Fatal(f.hooks.Load())
	}
}

func TestScheduledMailCanonicalTime(t *testing.T) {
	t.Parallel()
	f, req := scheduled(t)
	client := moduleapitest.Serve(t, moduleapi.New(f.cfg).PrivateHandler(), f.token)
	if err := client.SendScheduledMail(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	req.NextFireAt = strings.Replace(req.NextFireAt, ".", ",", 1)
	var denied *modproto.ServiceError
	if err := client.SendScheduledMail(t.Context(), req); !errors.As(err, &denied) || denied.Status != 400 {
		t.Errorf("alternate timestamp: %v", err)
	}
	f.checkMail(t, 1, 1)
}

func TestAutomaticIterationPrivate(t *testing.T) {
	f, _ := scheduled(t)
	m := loop.NewManager(loop.ManagerConfig{Store: agent.NewStore(f.st)})
	f.cfg.AutomaticIteration = m.AutomaticIteration
	h := moduleapi.New(f.cfg).PrivateHandler()
	req := modproto.AutomaticIterationRequest{Agent: "worker", Incarnation: f.incarnation, Revision: "r1", Occurrence: "one", At: "2099-01-01T10:00:00.000000000Z", Action: "arm"}
	external, _ := f.tokens.Resolve(f.token)
	external.Name, external.Bundled = "scheduler", true
	tok, err := f.tokens.Mint(external)
	if err != nil {
		t.Fatal(err)
	}
	c := moduleapitest.Serve(t, h, tok)
	if _, err := c.AutomaticIteration(t.Context(), req); err == nil {
		t.Fatal("external provider accepted")
	}
	c = moduleapitest.Serve(t, h, f.token)
	if got, err := c.AutomaticIteration(t.Context(), req); err != nil || got.State != "armed" {
		t.Fatal(got, err)
	}
	req.Revision = "r2"
	if _, err := c.AutomaticIteration(t.Context(), req); err == nil {
		t.Fatal("reused occurrence accepted")
	}
	req.Revision = "r1"
	req.Action = "cancel"
	if got, err := c.AutomaticIteration(t.Context(), req); err != nil || got.State != "missed" {
		t.Fatal(got, err)
	}
	req.Action = "arm"
	if _, err := c.AutomaticIteration(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	original := req
	req.Action = "status"
	req.At = strings.Replace(req.At, ".", ",", 1)
	if _, err := c.AutomaticIteration(t.Context(), req); err == nil {
		t.Fatal("alternate timestamp accepted")
	}
	req = original
	f.exec(t, "DELETE FROM agents;"+addWorker)
	if _, err := c.AutomaticIteration(t.Context(), req); err == nil {
		t.Fatal("wrong incarnation accepted")
	}

}

func TestAutomaticIterationDelayedArm(t *testing.T) {
	f, _ := scheduled(t)
	m := loop.NewManager(loop.ManagerConfig{Store: agent.NewStore(f.st)})
	hold, release := make(chan struct{}), make(chan struct{})
	f.cfg.AutomaticIteration = func(req modproto.AutomaticIterationRequest, effect store.ModuleEffect, life <-chan struct{}, valid func() bool) (string, error) {
		if req.Action == "arm" {
			close(hold)
			<-release
		}
		return m.AutomaticIteration(req, effect, life, valid)
	}
	c := moduleapitest.Serve(t, moduleapi.New(f.cfg).PrivateHandler(), f.token)
	req := modproto.AutomaticIterationRequest{Agent: "worker", Incarnation: f.incarnation, Revision: "r1", Occurrence: "one", At: "2099-01-01T10:00:00.000000000Z", Action: "arm"}
	done := make(chan error, 1)
	go func(arm modproto.AutomaticIterationRequest) {
		_, err := c.AutomaticIteration(t.Context(), arm)
		done <- err
	}(req)
	select {
	case <-hold:
	case err := <-done:
		t.Fatal(err)
	}
	req.Action = "cancel"
	got, err := c.AutomaticIteration(t.Context(), req)
	close(release)
	if err != nil || got.State != "missed" {
		t.Fatal(got, err)
	}
	var denial *modproto.ServiceError
	if err := <-done; !errors.As(err, &denial) || denial.Code != "stale_request" {
		t.Errorf("late arm: %v", err)
	}
	req.Action = "status"
	if got, err := c.AutomaticIteration(t.Context(), req); err != nil || got.State != "missed" {
		t.Fatal(got, err)
	}
}
