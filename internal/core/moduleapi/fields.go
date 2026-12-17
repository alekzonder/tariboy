package moduleapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// AgentFieldWriter projects one declared module-owned field of an agent.
type AgentFieldWriter interface {
	ProjectAgentField(name, field string, req modproto.AgentFieldProjectionRequest) (modproto.AgentView, error)
}

// projectAgentField is PUT agents/{name}/fields/{field}. The field must be
// both statically known and declared by the calling module's manifest.
func (a *API) projectAgentField(w http.ResponseWriter, r *http.Request, id modulehost.Identity) {
	if a.cfg.Fields == nil {
		unavailable(w, "agent fields")
		return
	}
	name, field := r.PathValue("name"), r.PathValue("field")
	if field != bundled.GoalField {
		api.WriteErr(w, http.StatusNotFound, "not_found", "unknown agent field "+field)
		return
	}
	if !slices.Contains(id.AgentFields, field) {
		api.WriteErr(w, http.StatusForbidden, "forbidden", "module "+id.Name+" does not declare agent field "+field)
		return
	}
	raw := readBoundedJSON(w, r)
	if raw == nil {
		return
	}
	// Preserve the v1 bad_json response for wrong root and field types.
	var req modproto.AgentFieldProjectionRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		api.WriteErr(w, http.StatusBadRequest, "bad_json", "request body is not valid JSON")
		return
	}
	// Check exact keys as struct decoding folds case and merges duplicates.
	fields := modproto.ExactJSONFields(raw, "value", "last_delivery_at", "goal_config_revision", "incarnation")
	if fields == nil {
		badProjection(w)
		return
	}
	if _, present := fields["incarnation"]; present || id.RequiresAgentIncarnation() {
		// An explicit clear and revision zero must be distinguishable from omitted fields.
		if !modproto.ValidAgentIncarnation(req.Incarnation) || fields["value"] == nil ||
			fields["last_delivery_at"] == nil || fields["goal_config_revision"] == nil {
			badProjection(w)
			return
		}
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

func badProjection(w http.ResponseWriter) {
	api.WriteErr(w, http.StatusBadRequest, "bad_request", "invalid agent field projection")
}
