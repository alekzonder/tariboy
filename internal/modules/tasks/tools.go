package tasksmodule

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
)

// toolRoute is the agent tool route of the task actions.
const toolRoute = "/tools/tasks/{action}"

// maxToolBody bounds the body of a task action, as agentapi.maxBodyBytes.
const maxToolBody = 1 << 20

// identityKeys are the body keys that name a caller; the caller is the agent
// of the identity header, never the body. principal is an argument of ask and
// is removed for every other action.
var identityKeys = []string{"author", "actor", "customer", "principal_identity", "iteration", "iteration_id"}

// errNoAgent is the answer of the agent route to a request without the agent
// header.
var errNoAgent = modkit.Error{Status: http.StatusForbidden, Code: "forbidden", Msg: "agent identity required"}

// serveTool runs one task action of an agent's tools socket, the handler the
// daemon served as POST /tools/tasks/{action}. The gateway has checked the
// tasks capability of the agent.
func (m *Module) serveTool(w http.ResponseWriter, r *http.Request) {
	_, _, agent, iteration := modkit.Identity(r)
	if agent == "" {
		modkit.WriteError(w, errNoAgent)
		return
	}
	if m.cfg.Control == nil {
		modkit.WriteError(w, errUnavailable)
		return
	}
	body := map[string]any{}
	if !decodeJSONBody(w, r, maxToolBody, &body) {
		return
	}
	if body == nil { // a literal null body
		body = map[string]any{}
	}
	for _, key := range identityKeys {
		delete(body, key)
	}
	action := r.PathValue("action")
	if action != "ask" {
		delete(body, "principal")
	}
	body["iteration_id"] = iteration
	// The daemon ran the action with context.Background(): a caller that goes
	// away must not cancel a task change half way.
	result, err := m.cfg.Control.AgentAction(context.WithoutCancel(r.Context()), tasks.AgentActor(agent), action, body)
	if err != nil {
		modkit.WriteError(w, m.answer("agent "+agent+" "+r.Method+" /tools/tasks/"+action, err))
		return
	}
	modkit.WriteOK(w, result)
}

// decodeJSONBody decodes a JSON body of at most limit bytes into v, as
// api.DecodeJSONBody does: an absent or empty body leaves v unchanged; a body
// over the limit is 413 too_large and any other failure 400 bad_json with a
// fixed text. On failure it writes the answer and returns false.
func decodeJSONBody(w http.ResponseWriter, r *http.Request, limit int64, v any) bool {
	if r.Body == nil {
		return true
	}
	defer r.Body.Close()
	tooLarge := modkit.Error{Status: http.StatusRequestEntityTooLarge, Code: "too_large", Msg: "request body exceeds the size limit"}
	if r.ContentLength > limit {
		modkit.WriteError(w, tooLarge)
		return false
	}
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit)).Decode(v)
	var maxErr *http.MaxBytesError
	switch {
	case err == nil || errors.Is(err, io.EOF):
		return true
	case errors.As(err, &maxErr):
		modkit.WriteError(w, tooLarge)
	default:
		modkit.WriteError(w, modkit.Error{Status: http.StatusBadRequest, Code: "bad_json", Msg: "request body is not valid JSON"})
	}
	return false
}

// routes serves the event stream, workflow archives and agent tools.
func (m *Module) routes(mux *http.ServeMux) {
	mux.HandleFunc(http.MethodGet+" "+streamRoute, m.serveStream)
	m.workflowArchiveRoutes(mux)
	mux.HandleFunc(http.MethodPost+" "+toolRoute, m.serveTool)
	mux.HandleFunc(http.MethodPost+" "+goalRoute, m.serveGoalSet)
}

// rawRoutes and agentRoutes are the routes of the manifest.
func rawRoutes() []modproto.Route {
	return []modproto.Route{
		{Method: http.MethodGet, Path: streamRoute, Stream: true},
		{Method: http.MethodGet, Path: "/api/workflow-images/{name}/{tag}/export"},
		{Method: http.MethodPost, Path: "/api/workflow-image-imports"},
	}
}

func agentRoutes() []modproto.AgentRoute {
	return []modproto.AgentRoute{
		{Method: http.MethodPost, Path: toolRoute, Capability: capability},
		{Method: http.MethodPost, Path: goalRoute, Capability: goalCapability},
	}
}
