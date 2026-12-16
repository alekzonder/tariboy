package moduleapi

import (
	"net/http"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/plugins"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// listGroups is GET groups.
func (a *API) listGroups(w http.ResponseWriter, r *http.Request, id plugins.Identity) {
	if a.cfg.Agents == nil {
		unavailable(w, "agents")
		return
	}
	views, err := a.cfg.Agents.ListGroups()
	if err != nil {
		api.WriteError(w, a.cfg.Log, "module "+id.Name+" groups", err)
		return
	}
	if views == nil {
		views = []modproto.GroupView{}
	}
	api.WriteOK(w, views)
}
