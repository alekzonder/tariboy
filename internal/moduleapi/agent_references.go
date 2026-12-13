package moduleapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/alekzonder/tariboy/internal/api"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/plugins"
	"github.com/alekzonder/tariboy/internal/store"
)

// AgentReferences serves one module's set. Patch must call admit after
// acquiring the writer and before reading or changing the set.
type AgentReferences interface {
	Page(ctx context.Context, module string, offset int64, limit int, version string) (modproto.AgentReferencePage, error)
	Patch(ctx context.Context, module string, req modproto.AgentReferencePatch, admit func() error) (modproto.AgentReferenceResult, error)
}

var referenceQuery = []queryParam{
	{"offset", "integer", "Number of references to skip, starting at 0. Advance by the number returned, including on short pages."},
	{"limit", "integer", "Most references to return, 1 to 500. Default 500. A page may end earlier at 2 MiB."},
	{"version", "string", "Expected set version, required for a nonzero offset."},
}

func (a *API) admitReferences(r *http.Request, id plugins.Identity) error {
	// Resolve releases its lock before returning. Compare the original
	// lifetime even if a later registration has reused the token string.
	current, ok := a.cfg.Tokens.Resolve(token(r))
	if !ok || current.Lifetime() != id.Lifetime() {
		return api.UserError{Status: http.StatusUnauthorized, Code: "unauthorized", Msg: "invalid module token"}
	}
	if !current.CanReferenceAgents() {
		return api.UserError{Status: http.StatusForbidden, Code: "forbidden", Msg: "module may not hold agent references"}
	}
	select {
	case <-a.operationsStopped:
	case <-a.cfg.DaemonDone:
	case <-r.Context().Done():
	default:
		if a.cfg.References != nil {
			return nil
		}
	}
	return api.UserError{Status: http.StatusServiceUnavailable, Code: "unavailable", Msg: "agent references are not available"}
}

func (a *API) referenceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, modproto.ErrInvalidAgentReference):
		api.WriteErr(w, http.StatusBadRequest, "bad_request", "invalid agent reference request")
	case errors.Is(err, modproto.ErrAgentReferenceTooLarge):
		api.WriteErr(w, http.StatusRequestEntityTooLarge, "too_large", "agent reference exceeds the size limit")
	case errors.Is(err, store.ErrReferenceConflict):
		api.WriteErr(w, http.StatusConflict, modproto.CodeReferenceConflict, "agent reference version changed")
	case errors.Is(err, store.ErrAgentChanged):
		api.WriteErr(w, http.StatusConflict, modproto.CodeAgentChanged, "agent missing or incarnation changed")
	case errors.Is(err, store.ErrAgentRemoving):
		api.WriteErr(w, http.StatusConflict, modproto.CodeAgentRemoving, "agent removal in progress")
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		unavailable(w, "agent references")
	default:
		api.WriteError(w, a.cfg.Log, "agent references", err)
	}
}

func parseReferenceQuery(raw string) (offset int64, limit int, version string, err error) {
	q, err := url.ParseQuery(raw)
	if err != nil {
		return 0, 0, "", modproto.ErrInvalidAgentReference
	}
	limit = modproto.MaxAgentReferences
	for key, values := range q {
		if len(values) != 1 {
			return 0, 0, "", modproto.ErrInvalidAgentReference
		}
		switch key {
		case "offset":
			n, e := strconv.ParseUint(values[0], 10, 63)
			if e != nil {
				return 0, 0, "", modproto.ErrInvalidAgentReference
			}
			offset = int64(n)
		case "limit":
			n, e := strconv.ParseUint(values[0], 10, 32)
			if e != nil || n < 1 || n > modproto.MaxAgentReferences {
				return 0, 0, "", modproto.ErrInvalidAgentReference
			}
			limit = int(n)
		case "version":
			version = values[0]
			if !modproto.ValidAgentReferenceVersion(version) {
				return 0, 0, "", modproto.ErrInvalidAgentReference
			}
		default:
			return 0, 0, "", modproto.ErrInvalidAgentReference
		}
	}
	if offset > 0 && version == "" {
		return 0, 0, "", modproto.ErrInvalidAgentReference
	}
	return offset, limit, version, nil
}

func (a *API) getAgentReferences(w http.ResponseWriter, r *http.Request, id plugins.Identity) {
	if err := a.admitReferences(r, id); err != nil {
		a.referenceError(w, err)
		return
	}
	offset, limit, version, err := parseReferenceQuery(r.URL.RawQuery)
	if err != nil {
		a.referenceError(w, err)
		return
	}
	page, err := a.cfg.References.Page(r.Context(), id.Name, offset, limit, version)
	if err != nil {
		a.referenceError(w, err)
		return
	}
	api.WriteOK(w, page)
}

// Decode one pair at a time to bound allocations even for a request filled
// with empty objects. readJSONLimit has checked the whole document's syntax.
func referencePairs(data []byte) ([]modproto.AgentReference, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('[') {
		return nil, modproto.ErrInvalidAgentReference
	}
	pairs := []modproto.AgentReference{}
	for dec.More() {
		var raw json.RawMessage
		if len(pairs) == modproto.MaxAgentReferences || dec.Decode(&raw) != nil {
			return nil, modproto.ErrInvalidAgentReference
		}
		var pair modproto.AgentReference
		fields := operationFields(raw, "name", "incarnation")
		if len(fields) != 2 || json.Unmarshal(fields["name"], &pair.Name) != nil || json.Unmarshal(fields["incarnation"], &pair.Incarnation) != nil {
			return nil, modproto.ErrInvalidAgentReference
		}
		pairs = append(pairs, pair)
	}
	return pairs, nil
}

func parseReferencePatch(data []byte) (modproto.AgentReferencePatch, error) {
	var req modproto.AgentReferencePatch
	fields := operationFields(data, "version", "hold", "release")
	if len(fields) != 3 || json.Unmarshal(fields["version"], &req.Version) != nil {
		return req, modproto.ErrInvalidAgentReference
	}
	var err error
	if req.Hold, err = referencePairs(fields["hold"]); err != nil {
		return req, err
	}
	if req.Release, err = referencePairs(fields["release"]); err != nil {
		return req, err
	}
	return req, req.Validate()
}

func (a *API) patchAgentReferences(w http.ResponseWriter, r *http.Request, id plugins.Identity) {
	admit := func() error { return a.admitReferences(r, id) }
	if err := admit(); err != nil {
		a.referenceError(w, err)
		return
	}
	if r.URL.RawQuery != "" {
		a.referenceError(w, modproto.ErrInvalidAgentReference)
		return
	}
	data := readJSONLimit(w, r, modproto.MaxAgentReferenceBytes)
	if data == nil {
		return
	}
	req, err := parseReferencePatch(data)
	if err != nil {
		a.referenceError(w, err)
		return
	}
	result, err := a.cfg.References.Patch(r.Context(), id.Name, req, admit)
	if err != nil {
		a.referenceError(w, err)
		return
	}
	api.WriteOK(w, result)
}
