package moduleapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"time"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/api"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func badPrivateRequest(w http.ResponseWriter, label string) {
	api.WriteErr(w, http.StatusBadRequest, "bad_request", "invalid "+label)
}

func privateRoutes() []route {
	var out []route
	for _, op := range bundled.PrivateOperations() {
		out = append(out, route{
			method: http.MethodPost, path: op.Path, permission: op.Permission, private: &op,
			operation: op.Operation, summary: op.Summary, request: op.Request, result: op.Result,
			handler: func(a *API, w http.ResponseWriter, r *http.Request, id moduleIdentity) {
				a.servePrivate(w, r, id, &op)
			},
		})
	}
	return out
}

func (a *API) privateLive(w http.ResponseWriter, r *http.Request, id moduleIdentity, op *bundled.PrivateOperation) bool {
	current, err := a.liveIdentity(r, id)
	if err != nil {
		api.WriteError(w, a.cfg.Log, op.Label, err)
		return false
	}
	if !current.CanUsePrivate(op.Permission) {
		api.WriteErr(w, http.StatusForbidden, "forbidden", op.Label+" requires trusted "+op.Owner)
		return false
	}
	if r.Context().Err() != nil {
		unavailable(w, op.Label)
		return false
	}
	return true
}

func (a *API) servePrivate(w http.ResponseWriter, r *http.Request, id moduleIdentity, op *bundled.PrivateOperation) {
	body := readBoundedJSON(w, r)
	if body == nil {
		return
	}
	req, call := op.Bind(a.cfg.Private)
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if r.URL.RawQuery != "" || bytes.TrimSpace(body)[0] != '{' || dec.Decode(req) != nil {
		badPrivateRequest(w, op.Label)
		return
	}
	if !a.privateLive(w, r, id, op) {
		return
	}
	// Registration and image builds can outlast the socket I/O timeout.
	ctrl := http.NewResponseController(w)
	_ = ctrl.SetWriteDeadline(time.Time{})
	result, err := call(r.Context())
	_ = ctrl.SetWriteDeadline(time.Now().Add(operationIOTimeout))
	// A committed change must remain acknowledged even if its caller stopped.
	if (err != nil || !op.Mutation) && !a.privateLive(w, r, id, op) {
		return
	}
	if status, code, msg, data, ok := api.ErrorResponse(err); ok {
		err = &modproto.ServiceError{Status: status, Code: code, Msg: msg, Data: data}
	}
	a.writeServiceResult(w, result, err)
}
