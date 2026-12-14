package tasksmodule

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
)

// failingControl answers tasks.queue.get with err; every other method is
// absent and panics.
type failingControl struct {
	Control
	err error
}

func (c failingControl) GetQueue(context.Context, tasks.Actor, string) (tasks.Queue, error) {
	return tasks.Queue{}, c.err
}

// moduleAnswer calls tasks.queue.get on a module whose control fails with err.
func moduleAnswer(t *testing.T, err error, log *slog.Logger) *httptest.ResponseRecorder {
	t.Helper()
	h := New(Config{Version: "0.200.0", Control: failingControl{err: err}, Log: log}).Handler()
	req := httptest.NewRequest(http.MethodPost, "/commands/tasks.queue.get",
		strings.NewReader(`{"params":{"prefix":"ABC"}}`))
	req.Header.Set("X-Tariboy-Principal", "user:customer")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestTaskErrorKeepsStatusCodeMessageAndDetails(t *testing.T) {
	t.Parallel()
	for _, err := range []error{
		(&tasks.Error{Status: http.StatusConflict, Code: "revision_conflict", Msg: "queue changed"}).
			WithData(map[string]any{"current_revision": 4, "queue": map[string]any{"prefix": "ABC"}}),
		&tasks.Error{Code: "invalid_request", Msg: "no status means 400"},
		&tasks.Error{Status: http.StatusNotFound, Code: "queue_not_found"},
		modkit.Error{Status: http.StatusTeapot, Code: "own", Msg: "passes", Data: map[string]any{"a": "b"}},
	} {
		got := moduleAnswer(t, err, nil)
		want := httptest.NewRecorder()
		if me, ok := err.(modkit.Error); ok {
			api.WriteError(want, nil, "x", api.UserError{Status: me.Status, Code: me.Code, Msg: me.Msg, Data: me.Data})
		} else {
			api.WriteError(want, nil, "x", err)
		}
		if got.Code != want.Code || got.Body.String() != want.Body.String() {
			t.Errorf("%v:\nmodule %d %s\ncore   %d %s", err, got.Code, got.Body, want.Code, want.Body)
		}
	}
}

func TestUnexpectedErrorIsInternalAndLogged(t *testing.T) {
	t.Parallel()
	var logged bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logged, nil))
	got := moduleAnswer(t, errors.New("boom"), log)
	want := httptest.NewRecorder()
	api.WriteError(want, nil, "x", errors.New("boom"))
	if got.Code != http.StatusInternalServerError || got.Body.String() != want.Body.String() {
		t.Fatalf("module %d %s\ncore   %d %s", got.Code, got.Body, want.Code, want.Body)
	}
	if !strings.Contains(got.Body.String(), `"message":"internal error, see daemon log"`) || strings.Contains(got.Body.String(), "boom") {
		t.Fatalf("body = %s", got.Body)
	}
	line := logged.String()
	for _, part := range []string{`msg="request failed"`, "scope=tasks.queue.get", "err=boom"} {
		if !strings.Contains(line, part) {
			t.Fatalf("log %q lacks %q", line, part)
		}
	}
}
