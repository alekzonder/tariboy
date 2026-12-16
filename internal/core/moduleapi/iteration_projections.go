package moduleapi

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"slices"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func badIterationSelector(w http.ResponseWriter) {
	api.WriteErr(w, http.StatusBadRequest, "bad_request", "invalid iteration selector")
}

func (a *API) postIterationImages(w http.ResponseWriter, r *http.Request, id modulehost.Identity) {
	var req modproto.IterationImagesRequest
	if strictBody(w, r, &req, badIterationSelector, "ids") == nil {
		return
	}
	ids := req.IDs
	if len(ids) < 1 || len(ids) > 2 || slices.Contains(ids, "") || len(ids) == 2 && ids[0] == ids[1] {
		badIterationSelector(w)
		return
	}
	a.readProjection(w, r, id, func(tx *sql.Tx) (any, error) {
		return store.IterationImages(r.Context(), tx, req)
	})
}

func (a *API) postAIUsageByIteration(w http.ResponseWriter, r *http.Request, id modulehost.Identity) {
	body := readJSONLimit(w, r, modproto.MaxServiceRequestBody)
	if body == nil {
		return
	}
	var req modproto.AIUsageByIterationRequest
	fields := modproto.ExactJSONFields(body, "since", "until", "task_keys", "include_fallback_versions")
	if fields == nil || json.Unmarshal(body, &req) != nil || !validUsageSelector(req, fields) {
		badIterationSelector(w)
		return
	}
	a.readProjection(w, r, id, func(tx *sql.Tx) (any, error) {
		return store.AIUsageByIteration(r.Context(), tx, req)
	})
}

func validUsageSelector(req modproto.AIUsageByIterationRequest, fields map[string]json.RawMessage) bool {
	if fields["task_keys"] != nil {
		return fields["since"] == nil && fields["until"] == nil && len(req.TaskKeys) > 0 && !slices.Contains(req.TaskKeys, "")
	}
	since, err := store.ParseTime(req.Since)
	until, endErr := store.ParseTime(req.Until)
	return err == nil && endErr == nil && since.Before(until) &&
		store.FormatTime(since) == req.Since && store.FormatTime(until) == req.Until
}

func (a *API) readProjection(w http.ResponseWriter, r *http.Request, id modulehost.Identity, read func(*sql.Tx) (any, error)) {
	if a.cfg.Reader == nil {
		unavailable(w, "iteration reader")
		return
	}
	a.serveRead(w, r, id, func() (any, error) {
		tx, err := a.cfg.Reader.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return nil, err
		}
		defer tx.Rollback()
		result, err := read(tx)
		if err != nil {
			return nil, err
		}
		return result, tx.Commit()
	})
}
