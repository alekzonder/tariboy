package modkit

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/alekzonder/tariboy/internal/modproto"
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
