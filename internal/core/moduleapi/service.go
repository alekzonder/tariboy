package moduleapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func (a *API) postModuleCall(w http.ResponseWriter, r *http.Request, id modulehost.Identity) {
	target := r.PathValue("module")
	if !modulehost.ValidName(target) || target == id.Name {
		api.WriteErr(w, http.StatusForbidden, "forbidden", "invalid service target")
		return
	}
	service := r.PathValue("service")
	call := a.cfg.CallPublicService
	if id.TrustedModule() && slices.Contains(id.Permissions, modproto.PermModulesCallPrefix+target) {
		call = a.cfg.CallModuleService
	} else if !id.Approved(modproto.PermServicesCallPrefix + target + ":" + service) {
		api.WriteErr(w, http.StatusForbidden, "forbidden", "missing service permission")
		return
	}
	body := readJSONLimit(w, r, modproto.MaxServiceRequestBody)
	if body == nil {
		return
	}
	if bytes.TrimSpace(body)[0] != '{' {
		api.WriteErr(w, http.StatusBadRequest, "bad_request", "service request must be an object")
		return
	}
	if call == nil {
		unavailable(w, "module service gateway")
		return
	}
	a.serveRead(w, r, id, func() (any, error) {
		var result json.RawMessage
		if err := call(r.Context(), id.Name, target, service, json.RawMessage(body), &result); err != nil {
			return nil, err
		}
		result = bytes.TrimSpace(result)
		if len(result) == 0 || result[0] != '{' || !utf8.Valid(result) {
			return nil, errors.New("invalid service result")
		}
		return result, nil
	})
}

// A token may have been revoked or replaced while the caller uploaded its body.
func (a *API) serveRead(w http.ResponseWriter, r *http.Request, id modulehost.Identity, read func() (any, error)) {
	if _, err := a.liveIdentity(r, id); err != nil {
		api.WriteError(w, a.cfg.Log, "module read", err)
		return
	}
	if !a.toolCallbackAllowed(r, id) {
		unavailable(w, "module read")
		return
	}

	// The upload and response get separate deadlines around the read itself.
	ctrl := http.NewResponseController(w)
	_ = ctrl.SetWriteDeadline(time.Time{})
	result, err := read()
	_ = ctrl.SetWriteDeadline(time.Now().Add(operationIOTimeout))
	a.writeServiceResult(w, result, err)
}

func (a *API) writeServiceResult(w http.ResponseWriter, result any, err error) {
	if err != nil {
		a.writeReadError(w, err)
		return
	}
	// Measure the entire encoded envelope before sending any bytes.
	data, err := json.Marshal(map[string]any{"ok": true, "result": result})
	if err != nil || len(data) > modproto.MaxServiceResponseBody {
		api.WriteError(w, a.cfg.Log, "module read", errors.New("invalid or oversized module result"))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

func (a *API) writeReadError(w http.ResponseWriter, err error) {
	var service *modproto.ServiceError
	if !errors.As(err, &service) {
		api.WriteError(w, a.cfg.Log, "module read", err)
		return
	}
	body := map[string]any{"code": service.Code, "message": service.Msg}
	if service.Data != nil {
		body["details"] = service.Data
	}
	data, encErr := json.Marshal(map[string]any{"ok": false, "error": body})
	if encErr != nil || service.Status < 300 || service.Status > 599 || service.Code == "" || len(data) > modproto.MaxServiceErrorBody {
		api.WriteError(w, a.cfg.Log, "module call", errors.New("invalid or oversized service error"))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(service.Status)
	_, _ = w.Write(data)
}
