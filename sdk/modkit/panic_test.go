package modkit

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// A handler panic answers 500 internal, as any unknown error does, and its
// log record carries the panic and the stack of the goroutine that panicked.
//
// Not parallel: modkit logs to the process default logger, which the test
// replaces for its duration; a parallel test would log into it meanwhile.
func TestHandlerPanicLogsItsStack(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	m := &Module{Name: "demo", Version: "1.0.0", Commands: []Command{{
		Command: modproto.Command{Path: "demo.panic", Summary: "Panics"},
		Handler: func(context.Context, Request) (any, error) { panicInHandler(); return nil, nil },
	}}}
	rr := do(m.Handler(), "POST", "/commands/demo.panic", `{}`, nil)
	e := decode(t, rr)
	if rr.Code != http.StatusInternalServerError || e.OK || e.Error == nil || e.Error.Code != "internal" ||
		e.Error.Message != "internal error" {
		t.Fatalf("answer = %d %s, want 500 internal", rr.Code, rr.Body)
	}
	var rec map[string]any
	if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
		t.Fatalf("log = %q: %v", buf.String(), err)
	}
	if rec["level"] != "ERROR" || !strings.Contains(rec["err"].(string), "handler panic: kaboom") {
		t.Fatalf("log record = %v, want the panic as an error", rec)
	}
	stack, _ := rec["stack"].(string)
	if !strings.Contains(stack, "panicInHandler") || !strings.Contains(stack, "goroutine") {
		t.Fatalf("log record stack = %q, want the stack of the panic", stack)
	}
}

// panicInHandler panics; its name shows in the logged stack.
func panicInHandler() { panic("kaboom") }
