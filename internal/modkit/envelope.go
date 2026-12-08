// Package modkit is the SDK every module binary is written with: it serves the
// module protocol (health, commands, routes, hooks), takes the single-instance
// lock, prints the handshake, talks to the daemon's module API and opens the
// module's database. A package under internal/modules/ imports only this
// package, modproto, scriptproto, apischema, migrate and version from the
// repository; importguard_test.go enforces it. The module socket is protected
// by the private plugin directory and its file mode (0600), as for protocol 1
// plugins; Run refuses a socket directory open to group or other.
package modkit

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"reflect"

	"github.com/alekzonder/tariboy/internal/modproto"
)

// Error is a handler error with the HTTP status and the error code the caller
// sees. Any other error a handler returns is answered as 500 internal.
type Error struct {
	// Status is the HTTP status; 0 means 400.
	Status int
	// Code is the machine-readable error code.
	Code string
	// Msg is the human-readable message.
	Msg string
	// Data is written as error.details when it is not empty.
	Data map[string]any
}

func (e Error) Error() string { return e.Code + ": " + e.Msg }

// Is makes errors.Is match an Error that equals target field for field. Data
// makes Error non-comparable, which would otherwise end the matching of a
// package-level sentinel Error.
func (e Error) Is(target error) bool {
	t, ok := target.(Error)
	return ok && e.Status == t.Status && e.Code == t.Code && e.Msg == t.Msg &&
		(len(e.Data) == 0 && len(t.Data) == 0 || reflect.DeepEqual(e.Data, t.Data))
}

// WriteOK writes {"ok":true,"result":v} with status 200, the operator envelope.
func WriteOK(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": v})
}

// WriteError writes {"ok":false,"error":{"code","message"[,"details"]}}. An Error (or
// *Error) keeps its status, code and message; any other error is 500 internal
// with a generic message, and is logged.
func WriteError(w http.ResponseWriter, err error) {
	var me Error
	var mp *Error
	switch {
	case errors.As(err, &me):
	case errors.As(err, &mp) && mp != nil:
		me = *mp
	default:
		if pe := (*panicError)(nil); errors.As(err, &pe) {
			slog.Error("module handler failed", "err", err, "stack", string(pe.stack))
		} else {
			slog.Error("module handler failed", "err", err)
		}
		me = Error{Status: http.StatusInternalServerError, Code: "internal", Msg: "internal error"}
	}
	if me.Status == 0 {
		me.Status = http.StatusBadRequest
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(me.Status)
	errBody := map[string]any{"code": me.Code, "message": me.Msg}
	if len(me.Data) > 0 {
		errBody["details"] = me.Data
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": errBody})
}

// Identity returns the identity headers the daemon sets on a proxied request:
// the kind of caller (operator or agent), the principal, the agent and the
// iteration. A field the daemon did not set is empty.
func Identity(r *http.Request) (caller, principal, agent, iteration string) {
	h := r.Header
	return h.Get(modproto.HeaderCaller), h.Get(modproto.HeaderPrincipal),
		h.Get(modproto.HeaderAgent), h.Get(modproto.HeaderIteration)
}
