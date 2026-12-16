package moduleapi

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/storesource"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

type workflowSourceLease struct {
	id    string
	owner <-chan struct{}
	ctx   context.Context
	held  *storesource.Source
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

func (a *API) sourceBody(w http.ResponseWriter, r *http.Request, id modulehost.Identity, dst any, keys ...string) bool {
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

func (a *API) postWorkflowSource(w http.ResponseWriter, r *http.Request, id modulehost.Identity) {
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
	held, err := a.cfg.Stores.OpenWorkflow(ctx, req.Selector)
	if err == nil {
		defer held.Close()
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

	// A replacement process may open a source before the old stream unwinds.
	lease := &workflowSourceLease{id: rand.Text(), owner: owner, ctx: ctx, held: held}
	a.sourceMu.Lock()
	if !lease.live() {
		a.sourceMu.Unlock()
		a.sourceError(w, modproto.ModuleUnavailable("stores"))
		return
	}
	a.source = lease
	a.sourceMu.Unlock()
	defer func() {
		a.sourceMu.Lock()
		if a.source == lease {
			a.source = nil
		}
		a.sourceMu.Unlock()
	}()
	w.Header().Set("Content-Type", "application/json")
	result := modproto.WorkflowSourceResponse{ID: lease.id, Path: held.Path}
	if err := json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result}); err != nil || ctrl.Flush() != nil {
		return
	}
	_ = ctrl.SetWriteDeadline(time.Time{})
	select {
	case <-ctx.Done():
	case <-held.Done():
	}
	_ = ctrl.SetWriteDeadline(time.Now().Add(operationIOTimeout))
}

func (a *API) sourceError(w http.ResponseWriter, err error) {
	se, ok := errors.AsType[*modproto.ServiceError](err)
	switch {
	case !ok:
		err = modproto.ModuleUnavailable("stores")
	case se.Status == http.StatusInternalServerError:
		// Preserve the masked error returned to Tasks.
		err = errors.New(se.Msg)
	}
	api.WriteError(w, a.cfg.Log, "open Store workflow source", err)
}

func (l *workflowSourceLease) live() bool {
	select {
	case <-l.owner:
	case <-l.ctx.Done():
	default:
		// Check the local pin even before withdrawal reaches Done.
		return l.held.Alive()
	}
	return false
}

// currentSource never holds sourceMu over the private Stores request.
func (a *API) currentSource(key string, owner <-chan struct{}) *workflowSourceLease {
	a.sourceMu.Lock()
	defer a.sourceMu.Unlock()
	l := a.source
	if l == nil || l.id != key || l.owner != owner || !l.live() || !a.sourcesAvailable() {
		return nil
	}
	return l
}

func (a *API) checkWorkflowSource(w http.ResponseWriter, r *http.Request, id modulehost.Identity) {
	if !a.sourceBody(w, r, id, &modproto.WorkflowSourceCheckRequest{}) {
		return
	}
	key := r.PathValue("id")
	owner := id.Lifetime()
	l := a.currentSource(key, owner)
	if l == nil || l.held.Check(r.Context()) != nil || a.currentSource(key, owner) != l {
		api.WriteErr(w, http.StatusNotFound, "not_found", "workflow source not found")
		return
	}
	api.WriteOK(w, modproto.WorkflowSourceCheckResponse{ID: key})
}
