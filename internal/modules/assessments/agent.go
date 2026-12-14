package assessments

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

const toolPrefix = "/tools/assessment/"

func agentRoutes() []modproto.AgentRoute {
	return []modproto.AgentRoute{
		{Method: http.MethodPost, Path: toolPrefix + "add", Capability: Name},
		{Method: http.MethodGet, Path: toolPrefix + "ls", Capability: Name},
		{Method: http.MethodGet, Path: toolPrefix + "show/{id}", Capability: Name},
	}
}

func (m *Module) routes(mux *http.ServeMux) {
	for _, route := range agentRoutes() {
		action, _, _ := strings.Cut(strings.TrimPrefix(route.Path, toolPrefix), "/")
		mux.HandleFunc(route.Method+" "+route.Path, func(w http.ResponseWriter, r *http.Request) {
			_, _, agent, iteration := modkit.Identity(r)
			if agent == "" {
				modkit.WriteError(w, modkit.Error{Code: "bad_request", Msg: "missing agent identity"})
				return
			}
			// Finish reading the upload before admission so a stalled client cannot hold the store open.
			body, err := agentInput(action, r)
			if err != nil {
				modkit.WriteError(w, err)
				return
			}
			result, err := m.with(func(s *state) (any, error) {
				return s.assessments.AgentAction(r.Context(), agent, iteration, action, body)
			})
			if err != nil {
				modkit.WriteError(w, err)
				return
			}
			modkit.WriteOK(w, result)
		})
	}
}

func agentInput(action string, r *http.Request) (map[string]any, error) {
	const limit = 1 << 20
	tooLarge := modkit.Error{Status: http.StatusRequestEntityTooLarge, Code: "too_large", Msg: "request body exceeds the size limit"}
	badJSON := modkit.Error{Code: "bad_json", Msg: "request body is not valid JSON"}
	if r.ContentLength > limit {
		return nil, tooLarge
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return nil, badJSON
	}
	if len(raw) > limit {
		return nil, tooLarge
	}
	switch action {
	case "show":
		return map[string]any{"id": r.PathValue("id")}, nil
	case "ls":
		return listParams(r)
	}
	body := map[string]any{}
	if err := json.NewDecoder(bytes.NewReader(raw)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		return nil, badJSON
	}
	// The gateway supplies the caller. The service fills the snapshots.
	for _, key := range []string{"id", "created_at", "assessor_agent", "assessor_image_ref", "assessor_image_version", "assessor_image_digest",
		"subject_agent", "image_ref", "image_version", "image_digest", "workflow_digest", "workflow_version"} {
		delete(body, key)
	}
	return body, nil
}

func listParams(r *http.Request) (map[string]any, error) {
	q := r.URL.Query()
	body := map[string]any{}
	for _, key := range []string{"iteration", "task", "agent", "assessor", "image", "image_version"} {
		if v := q.Get(key); v != "" {
			body[key] = v
		}
	}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return nil, modkit.Error{Code: "invalid_assessment", Msg: "limit must be a number"}
		}
		body["limit"] = n
	}
	if v := q.Get("history"); v != "" {
		history, err := strconv.ParseBool(v)
		if err != nil {
			return nil, modkit.Error{Code: "invalid_assessment", Msg: "history must be true or false"}
		}
		body["history"] = history
	}
	return body, nil
}
