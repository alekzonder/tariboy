package moduleapi

import (
	"errors"
	"net/http"
	"slices"

	"github.com/alekzonder/tariboy/internal/agent"
	"github.com/alekzonder/tariboy/internal/api"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/plugins"
	"github.com/alekzonder/tariboy/internal/store"
)

// AgentFieldWriter projects one declared module-owned field of an agent.
type AgentFieldWriter interface {
	ProjectAgentField(name, field string, req modproto.AgentFieldProjectionRequest) (modproto.AgentView, error)
}

// projectAgentField is PUT agents/{name}/fields/{field}. The field must be
// both statically known and declared by the calling module's manifest.
func (a *API) projectAgentField(w http.ResponseWriter, r *http.Request, id plugins.Identity) {
	if a.cfg.Fields == nil {
		unavailable(w, "agent fields")
		return
	}
	name, field := r.PathValue("name"), r.PathValue("field")
	switch field {
	case modproto.AgentFieldCurrentGoalTaskKey:
		if !slices.Contains(id.AgentFields, field) {
			api.WriteErr(w, http.StatusForbidden, "forbidden", "module "+id.Name+" does not declare agent field "+field)
			return
		}
	default:
		api.WriteErr(w, http.StatusNotFound, "not_found", "unknown agent field "+field)
		return
	}
	var req modproto.AgentFieldProjectionRequest
	if !api.DecodeJSONBody(w, r, maxBodyBytes, &req) {
		return
	}
	view, err := a.cfg.Fields.ProjectAgentField(name, field, req)
	switch {
	case errors.Is(err, agent.ErrNotFound):
		api.WriteErr(w, http.StatusNotFound, "not_found", "agent "+name+" does not exist")
	case errors.Is(err, agent.ErrProjectionConflict):
		api.WriteErr(w, http.StatusConflict, "projection_conflict", "agent "+name+" Goal configuration changed; reload and retry")
	case errors.Is(err, agent.ErrGoalDisabled):
		api.WriteErr(w, http.StatusConflict, "goal_disabled", "Goal is disabled for agent "+name)
	case errors.Is(err, store.ErrBadTime):
		api.WriteErr(w, http.StatusBadRequest, "bad_request", "last_delivery_at must be empty or canonical store time")
	case err != nil:
		api.WriteError(w, a.cfg.Log, "module "+id.Name+" agent field", err)
	default:
		api.WriteOK(w, view)
	}
}
