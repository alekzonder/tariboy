package moduleapi

import (
	"net/http"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// listGroups is GET groups.
func (a *API) listGroups(w http.ResponseWriter, r *http.Request, id modulehost.Identity) {
	snapshot, err := a.cfg.GroupServices.Snapshot(r.Context())
	if err != nil {
		api.WriteError(w, a.cfg.Log, "module "+id.Name+" groups", err)
		return
	}
	views := make([]modproto.GroupView, 0, len(snapshot.Groups))
	for _, g := range snapshot.Groups {
		views = append(views, modproto.GroupView{Name: g.Name})
	}
	api.WriteOK(w, views)
}
