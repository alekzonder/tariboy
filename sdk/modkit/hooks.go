package modkit

import (
	"context"
	"encoding/json"
	"net/http"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// IterationPrepareHook serves iteration.prepare with f. A body that does not
// decode is answered 400 bad_request.
func IterationPrepareHook(f func(context.Context, modproto.IterationPrepareRequest) (modproto.IterationPrepareResponse, error)) HookFunc {
	return typedHook(f)
}

// MailTidyHook serves mail.tidy with f. A body that does not decode is
// answered 400 bad_request.
func MailTidyHook(f func(context.Context, modproto.MailTidyRequest) (modproto.MailTidyResponse, error)) HookFunc {
	return typedHook(f)
}

// AgentRemoveCheckHook serves agent.remove.check with f. A body that does
// not decode is answered 400 bad_request.
func AgentRemoveCheckHook(f func(context.Context, modproto.AgentRemoveCheckRequest) (modproto.AgentRemoveCheckResponse, error)) HookFunc {
	return typedHook(f)
}

// MaintenanceNightlyHook rejects an absent cutoff or disabled retention before cleanup.
func MaintenanceNightlyHook(f func(context.Context, modproto.MaintenanceNightlyRequest) (modproto.MaintenanceNightlyResponse, error)) HookFunc {
	return typedHook(func(ctx context.Context, req modproto.MaintenanceNightlyRequest) (modproto.MaintenanceNightlyResponse, error) {
		if req.RetentionDays <= 0 || req.Cutoff.IsZero() {
			return modproto.MaintenanceNightlyResponse{}, Error{
				Status: http.StatusBadRequest, Code: "bad_request", Msg: "positive retention_days and nonzero cutoff required",
			}
		}
		return f(ctx, req)
	})
}

// typedHook decodes the hook body into Req and calls f.
func typedHook[Req, Resp any](f func(context.Context, Req) (Resp, error)) HookFunc {
	return func(ctx context.Context, body json.RawMessage) (any, error) {
		var req Req
		if err := json.Unmarshal(body, &req); err != nil {
			return nil, Error{Status: http.StatusBadRequest, Code: "bad_request", Msg: "invalid hook body: " + err.Error()}
		}
		resp, err := f(ctx, req)
		if err != nil {
			return nil, err
		}
		return resp, nil
	}
}
