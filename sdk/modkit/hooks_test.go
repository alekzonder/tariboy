package modkit

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func iterationHooksModule() *Module {
	return &Module{Name: "tasks", Version: "1.0.0", Hooks: map[string]HookFunc{
		modproto.HookIterationPrepare: IterationPrepareHook(
			func(_ context.Context, req modproto.IterationPrepareRequest) (modproto.IterationPrepareResponse, error) {
				if req.Agent == "fail" {
					return modproto.IterationPrepareResponse{}, Error{Status: http.StatusConflict, Code: "x", Msg: "boom"}
				}
				return modproto.IterationPrepareResponse{Focus: modproto.IterationFocus{Key: req.Agent + "/" + req.Iteration, Mode: "task"}}, nil
			}),
		modproto.HookMailTidy: MailTidyHook(
			func(_ context.Context, req modproto.MailTidyRequest) (modproto.MailTidyResponse, error) {
				return modproto.MailTidyResponse{Closed: len(req.Agent)}, nil
			}),
	}}
}

// The typed hooks decode the request, answer the result in the envelope and
// keep the status of an Error.
func TestIterationPrepareHookAndMailTidyHook(t *testing.T) {
	t.Parallel()
	m := iterationHooksModule()
	if mf := m.FullManifest(); !slices.Equal(mf.Hooks, []string{modproto.HookIterationPrepare, modproto.HookMailTidy}) {
		t.Fatalf("manifest hooks = %v", mf.Hooks)
	}
	h := m.Handler()

	rr := do(h, "POST", "/hooks/iteration.prepare", `{"agent":"bob","iteration":"it-1","at":"2026-12-09T10:00:00Z","letters_known":false}`, nil)
	var prep modproto.IterationPrepareResponse
	if e := decode(t, rr); rr.Code != 200 || !e.OK || json.Unmarshal(e.Result, &prep) != nil || prep.Focus.Key != "bob/it-1" {
		t.Fatalf("iteration.prepare = %d %s", rr.Code, rr.Body)
	}
	rr = do(h, "POST", "/hooks/mail.tidy", `{"agent":"bob"}`, nil)
	var tidy modproto.MailTidyResponse
	if e := decode(t, rr); rr.Code != 200 || !e.OK || json.Unmarshal(e.Result, &tidy) != nil || tidy.Closed != 3 {
		t.Fatalf("mail.tidy = %d %s", rr.Code, rr.Body)
	}
	rr = do(h, "POST", "/hooks/iteration.prepare", `{"agent":"fail"}`, nil)
	if e := decode(t, rr); rr.Code != http.StatusConflict || e.Error == nil || e.Error.Code != "x" || e.Error.Message != "boom" {
		t.Fatalf("error answer = %d %s", rr.Code, rr.Body)
	}
}

// A body that does not decode is 400 bad_request, for both hooks.
func TestIterationHooksRejectABadBody(t *testing.T) {
	t.Parallel()
	h := iterationHooksModule().Handler()
	for _, path := range []string{"/hooks/iteration.prepare", "/hooks/mail.tidy"} {
		for _, body := range []string{`{"agent":`, `{"agent":7}`, ``} {
			rr := do(h, "POST", path, body, nil)
			if e := decode(t, rr); rr.Code != http.StatusBadRequest || e.Error == nil || e.Error.Code != "bad_request" {
				t.Errorf("%s with %q = %d %s, want 400 bad_request", path, body, rr.Code, rr.Body)
			}
		}
	}
}

func TestMaintenanceNightlyHook(t *testing.T) {
	t.Parallel()
	var got modproto.MaintenanceNightlyRequest
	calls := 0
	m := &Module{Hooks: map[string]HookFunc{
		modproto.HookMaintenanceNightly: MaintenanceNightlyHook(
			func(_ context.Context, req modproto.MaintenanceNightlyRequest) (modproto.MaintenanceNightlyResponse, error) {
				calls++
				got = req
				return modproto.MaintenanceNightlyResponse{Deleted: map[string]int64{"tasks": 2}, Error: "partial"}, nil
			}),
	}}
	h := m.Handler()
	const path = "/hooks/maintenance.nightly"
	rr := do(h, "POST", path, `{"retention_days":90,"cutoff":"2026-09-13T03:00:00.123456789Z"}`, nil)
	var resp modproto.MaintenanceNightlyResponse
	if e := decode(t, rr); rr.Code != 200 || !e.OK || json.Unmarshal(e.Result, &resp) != nil ||
		resp.Deleted["tasks"] != 2 || resp.Error != "partial" {
		t.Fatalf("maintenance.nightly = %d %s", rr.Code, rr.Body)
	}
	if calls != 1 || got.RetentionDays != 90 || got.Cutoff != time.Date(2026, 9, 13, 3, 0, 0, 123456789, time.UTC) {
		t.Fatalf("provider got %+v in %d calls", got, calls)
	}

	for _, body := range []string{
		`{"retention_days":`,
		`{"retention_days":90,"cutoff":"invalid"}`,
		`{"retention_days":90}`,
		`{"retention_days":90,"cutoff":"0001-01-01T00:00:00Z"}`,
		`{"retention_days":0,"cutoff":"2026-09-13T03:00:00Z"}`,
		`{"retention_days":-1,"cutoff":"2026-09-13T03:00:00Z"}`,
		`null`,
	} {
		rr := do(h, "POST", path, body, nil)
		if e := decode(t, rr); rr.Code != http.StatusBadRequest || e.Error == nil || e.Error.Code != "bad_request" || calls != 1 {
			t.Errorf("with %q = %d %s, provider calls = %d", body, rr.Code, rr.Body, calls)
		}
	}
}
