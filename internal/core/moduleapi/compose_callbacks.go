package moduleapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/plugins"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func badComposeCallback(w http.ResponseWriter) {
	api.WriteErr(w, http.StatusBadRequest, "bad_request", "invalid Compose callback")
}

// composeRoute describes the same request and result types to the router and OpenAPI.
func composeRoute[Req, Res any](path, operation, summary string, call func(context.Context, *Config, Req) (Res, error)) route {
	return route{
		method: http.MethodPost, path: path, permission: modproto.PermComposeCallbacks,
		operation: operation, summary: summary, request: *new(Req), result: *new(Res),
		handler: func(a *API, w http.ResponseWriter, r *http.Request, id plugins.Identity) {
			body := readBoundedJSON(w, r)
			if body == nil {
				return
			}
			var req Req
			dec := json.NewDecoder(bytes.NewReader(body))
			dec.DisallowUnknownFields()
			if r.URL.RawQuery != "" || bytes.TrimSpace(body)[0] != '{' || dec.Decode(&req) != nil {
				badComposeCallback(w)
				return
			}
			if _, err := a.liveIdentity(r, id); err != nil {
				api.WriteError(w, a.cfg.Log, "Compose callback", err)
				return
			}
			if r.Context().Err() != nil {
				unavailable(w, "Compose callback")
				return
			}
			// Registration and image builds can outlast the socket I/O timeout.
			ctrl := http.NewResponseController(w)
			_ = ctrl.SetWriteDeadline(time.Time{})
			result, err := call(r.Context(), &a.cfg, req)
			_ = ctrl.SetWriteDeadline(time.Now().Add(operationIOTimeout))
			if status, code, msg, data, ok := api.ErrorResponse(err); ok {
				err = &modproto.ServiceError{Status: status, Code: code, Msg: msg, Data: data}
			}
			a.writeServiceResult(w, result, err)
		},
	}
}
