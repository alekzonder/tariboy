package moduleapi

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/alekzonder/tariboy/internal/api"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/plugins"
	"github.com/alekzonder/tariboy/internal/stores"
)

type workflowSourceLease struct {
	id    string
	owner <-chan struct{}
	ctx   context.Context
}

func (a *API) sourcesAvailable() bool {
	select {
	case <-a.operationsStopped:
		return false
	case <-a.cfg.DaemonDone:
		return false
	default:
		return a.cfg.Stores != nil
	}
}

func badSourceRequest(w http.ResponseWriter) {
	api.WriteErr(w, http.StatusBadRequest, "bad_request", "invalid workflow source request")
}

func (a *API) sourceBody(w http.ResponseWriter, r *http.Request, id plugins.Identity, dst any, keys ...string) bool {
	if !id.Bundled {
		api.WriteErr(w, http.StatusForbidden, "forbidden", "workflow sources require a bundled module")
		return false
	}
	if !a.sourcesAvailable() {
		unavailable(w, "workflow sources")
		return false
	}
	fields := strictBody(w, r, dst, badSourceRequest, keys...)
	if fields == nil {
		return false
	}
	if len(fields) != len(keys) {
		badSourceRequest(w)
		return false
	}
	return true
}

func (a *API) postWorkflowSource(w http.ResponseWriter, r *http.Request, id plugins.Identity) {
	var req modproto.WorkflowSourceRequest
	if !a.sourceBody(w, r, id, &req, "selector") {
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	owner := id.Lifetime()
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-owner:
		case <-a.cfg.DaemonDone:
		case <-a.operationsStopped:
		}
		cancel()
	}()

	ctrl := http.NewResponseController(w)
	_ = ctrl.SetWriteDeadline(time.Time{})
	prepared, release, err := a.cfg.Stores.PrepareWorkflowBuildContext(ctx, req.Selector, 10*time.Second)
	if err == nil {
		defer release()
	}
	_ = ctrl.SetWriteDeadline(time.Now().Add(operationIOTimeout))
	if !a.sourcesAvailable() {
		unavailable(w, "workflow sources")
		return
	}
	select {
	case <-owner:
		api.WriteErr(w, http.StatusUnauthorized, "unauthorized", "invalid module token")
		return
	case <-r.Context().Done():
		return
	default:
	}
	if err != nil {
		a.sourceError(w, err)
		return
	}

	// The catalog lock guarantees that at most one lease is active.
	lease := workflowSourceLease{id: rand.Text(), owner: owner, ctx: ctx}
	a.sourceMu.Lock()
	a.source = lease
	a.sourceMu.Unlock()
	defer func() {
		a.sourceMu.Lock()
		a.source = workflowSourceLease{}
		a.sourceMu.Unlock()
	}()
	w.Header().Set("Content-Type", "application/json")
	result := modproto.WorkflowSourceResponse{ID: lease.id, Path: prepared.Path}
	if err := json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result}); err != nil || ctrl.Flush() != nil {
		return
	}
	_ = ctrl.SetWriteDeadline(time.Time{})
	<-ctx.Done()
	_ = ctrl.SetWriteDeadline(time.Now().Add(operationIOTimeout))
}

func (a *API) sourceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, stores.ErrCatalogBusy):
		api.WriteErr(w, http.StatusConflict, "store_busy", err.Error())
	case errors.Is(err, stores.ErrInvalid), errors.Is(err, stores.ErrUnsafe):
		api.WriteErr(w, http.StatusBadRequest, "bad_store", err.Error())
	case errors.Is(err, stores.ErrNotFound):
		api.WriteErr(w, http.StatusNotFound, "store_not_found", err.Error())
	default:
		api.WriteError(w, a.cfg.Log, "open Store workflow source", err)
	}
}

func (a *API) checkWorkflowSource(w http.ResponseWriter, r *http.Request, id plugins.Identity) {
	if !a.sourceBody(w, r, id, &modproto.WorkflowSourceCheckRequest{}) {
		return
	}
	key := r.PathValue("id")
	a.sourceMu.Lock()
	l := a.source
	live := l.id == key && l.owner == id.Lifetime() && l.ctx.Err() == nil && a.sourcesAvailable()
	select {
	case <-l.owner:
		live = false
	default:
	}
	a.sourceMu.Unlock()
	if !live {
		api.WriteErr(w, http.StatusNotFound, "not_found", "workflow source not found")
		return
	}
	api.WriteOK(w, modproto.WorkflowSourceCheckResponse{ID: key})
}
