package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/assessment"
	"github.com/alekzonder/tariboy/internal/mail"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/registry"
	"github.com/alekzonder/tariboy/internal/schedule"
)

func TestErrorResponseMapsDomainErrors(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		code   string
		msg    string
	}{
		{"user error default", UserError{Code: "bad", Msg: "bad input"}, 400, "bad", "bad input"},
		{"user error status", UserError{Code: "forbidden", Msg: "no", Status: 403}, 403, "forbidden", "no"},
		{"wrapped user error", fmt.Errorf("ctx: %w", UserError{Code: "bad", Msg: "m"}), 400, "bad", "m"},
		{"tasks error", &tasks.Error{Status: 409, Code: "stale", Msg: "revision changed"}, 409, "stale", "revision changed"},
		{"param error", &registry.ParamError{Name: "x", Code: "missing_param", Msg: "missing required argument: x"}, 400, "missing_param", "missing required argument: x"},
		{"schedule not found", schedule.ErrNotFound, 404, "not_found", "schedule not found"},
		{"schedule invalid", fmt.Errorf("%w: bad cron", schedule.ErrInvalid), 400, "invalid_schedule", "invalid schedule: bad cron"},
		{"mail not found", fmt.Errorf("show: %w", &mail.Error{Status: 404, Code: "not_found", Msg: "letter m-1 not found"}), 404, "not_found", "letter m-1 not found"},
		{"mail answer on task", &mail.Error{Status: 409, Code: "answer_on_task", Msg: "answer it on the task"}, 409, "answer_on_task", "answer it on the task"},
		{"assessment invalid", fmt.Errorf("add: %w", &assessment.Error{Status: 400, Code: "invalid_assessment", Msg: "summary is required"}), 400, "invalid_assessment", "summary is required"},
		{"assessment not found", &assessment.Error{Status: 404, Code: "not_found", Msg: "assessment \"as-1\" not found"}, 404, "not_found", "assessment \"as-1\" not found"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, code, msg, _, ok := ErrorResponse(tc.err)
			if !ok || status != tc.status || code != tc.code || msg != tc.msg {
				t.Fatalf("ErrorResponse = %d %q %q ok=%v; want %d %q %q", status, code, msg, ok, tc.status, tc.code, tc.msg)
			}
		})
	}
	if _, _, _, _, ok := ErrorResponse(errors.New("disk on fire")); ok {
		t.Fatal("a plain error must not have a public mapping")
	}
	_, _, _, data, _ := ErrorResponse(&tasks.Error{Status: 409, Code: "c", Data: map[string]any{"k": "v"}})
	if data["k"] != "v" {
		t.Fatalf("tasks error data = %v", data)
	}
}

func TestErrorResponseMapsPublicServiceErrors(t *testing.T) {
	t.Parallel()
	details := map[string]any{"revision": 2}
	for _, tc := range []struct {
		name      string
		err       error
		status    int
		code, msg string
		data      map[string]any
	}{
		{"wrapped remote", fmt.Errorf("outer: %w", &modproto.ServiceError{Status: 409, Code: "stale", Msg: "revision changed", Data: details}), 409, "stale", "revision changed", details},
		{"empty remote message", &modproto.ServiceError{Code: "invalid"}, 400, "invalid", "", nil},
		{"empty task message", fmt.Errorf("outer: %w", &tasks.Error{Code: "invalid", Data: details}), 400, "invalid", "", details},
		{"user error priority", errors.Join(&modproto.ServiceError{Status: 409, Code: "stale"}, UserError{Status: 403, Code: "forbidden", Msg: "no", Data: details}), 403, "forbidden", "no", details},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			status, code, msg, data, ok := ErrorResponse(tc.err)
			if !ok || status != tc.status || code != tc.code || msg != tc.msg || !reflect.DeepEqual(data, tc.data) {
				t.Errorf("ErrorResponse = %d %q %q %v ok=%v; want %d %q %q %v", status, code, msg, data, ok, tc.status, tc.code, tc.msg, tc.data)
			}
		})
	}
}

func TestWriteErrorHidesInternalDetail(t *testing.T) {
	var logs bytes.Buffer
	rec := httptest.NewRecorder()
	WriteError(rec, slog.New(slog.NewTextHandler(&logs, nil)), "loop.done", errors.New("secret internal detail"))
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "secret internal detail") {
		t.Fatalf("response = %d %s", rec.Code, rec.Body.String())
	}
	if code, msg := errorBody(t, rec); code != "internal" || msg != "internal error, see daemon log" {
		t.Fatalf("envelope = %q %q", code, msg)
	}
	if !strings.Contains(logs.String(), "secret internal detail") || !strings.Contains(logs.String(), "loop.done") {
		t.Fatalf("log = %q", logs.String())
	}
	// A nil logger is safe.
	rec = httptest.NewRecorder()
	WriteError(rec, nil, "x", errors.New("boom"))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("nil logger status = %d", rec.Code)
	}
}

func TestDecodeJSONBody(t *testing.T) {
	decode := func(r *http.Request) (*httptest.ResponseRecorder, bool, map[string]any) {
		rec := httptest.NewRecorder()
		v := map[string]any{}
		ok := DecodeJSONBody(rec, r, 16, &v)
		return rec, ok, v
	}
	if _, ok, v := decode(httptest.NewRequest("POST", "/", strings.NewReader(`{"a":1}`))); !ok || v["a"] != float64(1) {
		t.Fatalf("valid body ok=%v v=%v", ok, v)
	}
	if _, ok, _ := decode(httptest.NewRequest("POST", "/", nil)); !ok {
		t.Fatal("an empty body means no params")
	}
	rec, ok, _ := decode(httptest.NewRequest("POST", "/", strings.NewReader(`{"a":`)))
	if code, msg := errorBody(t, rec); ok || rec.Code != 400 || code != "bad_json" || msg != "request body is not valid JSON" {
		t.Fatalf("bad json = %v %d %q %q", ok, rec.Code, code, msg)
	}
	rec, ok, _ = decode(httptest.NewRequest("POST", "/", strings.NewReader(`{"a":"0123456789abcdef"}`)))
	if code, _ := errorBody(t, rec); ok || rec.Code != http.StatusRequestEntityTooLarge || code != "too_large" {
		t.Fatalf("declared oversize = %v %d %q", ok, rec.Code, code)
	}
	req := httptest.NewRequest("POST", "/", strings.NewReader(`{"a":"0123456789abcdef"}`))
	req.ContentLength = -1
	rec, ok, _ = decode(req)
	if code, _ := errorBody(t, rec); ok || rec.Code != http.StatusRequestEntityTooLarge || code != "too_large" {
		t.Fatalf("streamed oversize = %v %d %q", ok, rec.Code, code)
	}
}

func errorBody(t *testing.T, rec *httptest.ResponseRecorder) (string, string) {
	t.Helper()
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return env.Error.Code, env.Error.Message
}
