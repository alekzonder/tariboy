package core

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/next/core/internal/execution"
	"github.com/alekzonder/tariboy/next/core/internal/service"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/alekzonder/tariboy/next/libs/rpckit/observe"
	"go.opentelemetry.io/otel/attribute"
)

func (r *Runtime) observeTool(id string) func(context.Context, string) (context.Context, func(error)) {
	return func(ctx context.Context, method string) (context.Context, func(error)) {
		switch method {
		case "core.mail.current", "core.mail.ack", "core.mail.send", "core.mail.reply", "core.mail.read", "core.mail.list", "core.tool.list", "core.tool.call":
			if r.opts.ProcessPolicy.Tracing {
				ctx = observe.Extract(ctx, rpckit.Traceparent(ctx))
			}
			return r.begin(rpckit.WithTraceparent(ctx, ""), method, attribute.String("iteration_id", id))
		}
		return ctx, nil
	}
}

func (r *Runtime) allowedTool(ctx context.Context, name, id, grant string) string {
	a, err := r.agentSnapshot(ctx, agentName{name})
	if err != nil || !a.Active || a.LatestID != id {
		return ""
	}
	if active, err := execution.Active(r.spec(name, id)); err != nil || !active {
		return ""
	}
	if grant == "core.tool.list" {
		return "tool.rpc.call"
	}
	if !slices.Contains(a.Capabilities, grant) {
		return ""
	}
	if grant == "mail" {
		return "tool.rpc.mail"
	}
	if strings.Contains(grant, ".") {
		return "tool.rpc.invoke"
	}
	return ""
}

// The host validates the full wire schema. First restrict this batch to
// the operation permitted by the current iteration grant.
func matchesTool(data []byte, action string) bool {
	var rows []struct{ Name, Message string }
	if json.Unmarshal(data, &rows) != nil || len(rows) == 0 || len(rows) > 64 {
		return false
	}
	for _, r := range rows {
		if !(r.Name == action && r.Message == "" || r.Name == "" && r.Message == action) {
			return false
		}
	}
	return true
}

func (r *Runtime) toolTelemetry(w http.ResponseWriter, q *http.Request, name, id string, limit *service.BatchLimit) {
	if r.opts.Collect == nil || (!r.opts.ProcessPolicy.Tracing && !r.opts.ProcessPolicy.Logs) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var data []byte
	switch q.Method {
	case http.MethodGet:
	case http.MethodPost:
		if q.Header.Get("Content-Type") != "application/json" {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			return
		}
		if !limit.Allow() {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		var err error
		data, err = io.ReadAll(http.MaxBytesReader(w, q.Body, 64<<10))
		if err != nil {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	action := r.allowedTool(q.Context(), name, id, q.Header.Get("X-Tariboy-Grant"))
	if action == "" || q.Context().Err() != nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if q.Method == http.MethodGet {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(r.opts.ProcessPolicy)
		return
	}
	if !matchesTool(data, action) || r.opts.Collect(data, "tool") != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
