package moduleapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/imagecontract"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// StoreCallbacks runs the core actions available to Stores on the private socket.
type StoreCallbacks interface {
	BuildAgentImage(context.Context, modproto.AgentImageBuildRequest) (modproto.AgentImageBuildResult, error)
	BuildAutoImage(context.Context, string) error
	StoreRemoved(context.Context, modproto.StoreRemovedRequest) error
}

func badStoreCallback(w http.ResponseWriter) {
	api.WriteErr(w, http.StatusBadRequest, "bad_request", "invalid Store callback")
}

// The protocol types enforce the exact fields, including an explicit empty tag.
func callbackBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	body := readBoundedJSON(w, r)
	if body == nil {
		return false
	}
	if json.Unmarshal(body, dst) != nil || r.URL.RawQuery != "" {
		badStoreCallback(w)
		return false
	}
	return true
}

func (a *API) postAgentImageBuild(w http.ResponseWriter, r *http.Request, id modulehost.Identity) {
	var req modproto.AgentImageBuildRequest
	if !callbackBody(w, r, &req) {
		return
	}
	if !modproto.ValidAgentName(req.Agent) || strings.ContainsRune(req.Path, '\x00') {
		badStoreCallback(w)
		return
	}
	// Match the tool's argument errors. The builder diagnoses invalid refs.
	if strings.TrimSpace(req.Name) == "" || strings.TrimSpace(req.Path) == "" {
		api.WriteErr(w, http.StatusBadRequest, "missing_args", "name and path are required")
		return
	}
	a.serveStoreCallback(w, r, id, func() (any, error) {
		return a.cfg.StoreCallbacks.BuildAgentImage(r.Context(), req)
	})
}

func (a *API) postAutoImageBuild(w http.ResponseWriter, r *http.Request, id modulehost.Identity) {
	var req modproto.AutoImageBuildRequest
	if !callbackBody(w, r, &req) {
		return
	}
	store, name, ok := strings.Cut(req.Selector, "/")
	if !ok || !imagecontract.ValidName(store) || !imagecontract.ValidName(name) {
		badStoreCallback(w)
		return
	}
	a.serveStoreCallback(w, r, id, func() (any, error) {
		return modproto.StoreCallbackResult{Completed: true}, a.cfg.StoreCallbacks.BuildAutoImage(r.Context(), req.Selector)
	})
}

func (a *API) postStoreRemoved(w http.ResponseWriter, r *http.Request, id modulehost.Identity) {
	var req modproto.StoreRemovedRequest
	if !callbackBody(w, r, &req) {
		return
	}
	if !imagecontract.ValidName(req.Name) {
		badStoreCallback(w)
		return
	}
	a.serveStoreCallback(w, r, id, func() (any, error) {
		return modproto.StoreCallbackResult{Completed: true}, a.cfg.StoreCallbacks.StoreRemoved(r.Context(), req)
	})
}

func (a *API) storeCallbackLive(w http.ResponseWriter, r *http.Request, id modulehost.Identity) bool {
	current, err := a.liveIdentity(r, id)
	if err != nil {
		api.WriteError(w, a.cfg.Log, "Store callback", err)
		return false
	}
	if !current.CanUsePrivate(modproto.PermStoresCallbacks) {
		api.WriteErr(w, http.StatusForbidden, "forbidden", "Store callback requires trusted Stores")
		return false
	}
	if r.Context().Err() != nil || !a.toolCallbackAllowed(r, id) {
		unavailable(w, "Store callback")
		return false
	}
	return true
}

func (a *API) serveStoreCallback(w http.ResponseWriter, r *http.Request, id modulehost.Identity, call func() (any, error)) {
	if !a.storeCallbackLive(w, r, id) {
		return
	}
	ctrl := http.NewResponseController(w)
	_ = ctrl.SetWriteDeadline(time.Time{})
	result, err := call()
	_ = ctrl.SetWriteDeadline(time.Now().Add(operationIOTimeout))
	// A revocation racing with publication must not turn a commit into a refusal.
	if err != nil && !a.storeCallbackLive(w, r, id) {
		return
	}
	a.writeServiceResult(w, result, err)
}
