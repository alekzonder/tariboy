package moduleapi

import (
	"errors"
	"net/http"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/groups"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/groupproto"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// listAgents is GET agents.
func (a *API) listAgents(w http.ResponseWriter, r *http.Request, id modulehost.Identity) {
	if a.cfg.Agents == nil {
		unavailable(w, "agents")
		return
	}
	views, err := a.cfg.Agents.ListAgents()
	if err != nil {
		api.WriteError(w, a.cfg.Log, "module "+id.Name+" agents", err)
		return
	}
	a.projectGroups(r, id, views)
	if views == nil {
		views = []modproto.AgentView{}
	}
	if a.cfg.RestoreRevision != nil {
		for i, view := range views {
			views[i].RestoreRevision = a.cfg.RestoreRevision(view.Name, view.Incarnation)
		}
	}
	api.WriteOK(w, views)
}

// getAgent is GET agents/{name}.
func (a *API) getAgent(w http.ResponseWriter, r *http.Request, id modulehost.Identity) {
	if a.cfg.Agents == nil {
		unavailable(w, "agents")
		return
	}
	name := r.PathValue("name")
	view, ok, err := a.cfg.Agents.GetAgent(name)
	if err != nil {
		api.WriteError(w, a.cfg.Log, "module "+id.Name+" agent", err)
		return
	}
	if !ok {
		api.WriteErr(w, http.StatusNotFound, "not_found", "agent "+name+" does not exist")
		return
	}
	if a.cfg.RestoreRevision != nil {
		view.RestoreRevision = a.cfg.RestoreRevision(view.Name, view.Incarnation)
	}
	views := []modproto.AgentView{view}
	a.projectGroups(r, id, views)
	api.WriteOK(w, views[0])
}

type storeReader struct{ agents *agent.Store }

func NewStoreReader(agents *agent.Store) AgentReader { return storeReader{agents: agents} }

func (s storeReader) ListAgents() ([]modproto.AgentView, error) {
	list, err := s.agents.List()
	if err != nil {
		return nil, err
	}
	views := make([]modproto.AgentView, 0, len(list))
	for _, a := range list {
		views = append(views, a.ModuleView())
	}
	return views, nil
}

func (s storeReader) GetAgent(name string) (modproto.AgentView, bool, error) {
	a, err := s.agents.ModuleAgent(name)
	if errors.Is(err, agent.ErrNotFound) {
		return modproto.AgentView{}, false, nil
	}
	if err != nil {
		return modproto.AgentView{}, false, err
	}
	return a.ModuleView(), true, nil
}

func (s storeReader) RecentIterations(name string) ([]modproto.IterationView, error) {
	return s.agents.RecentModuleIterations(name)
}

func (s storeReader) TerminalIterations(name string) ([]modproto.IterationView, error) {
	return s.agents.TerminalModuleIterations(name)
}

// Groups reconciles through this endpoint. Scheduler also needs only raw identities.
func (a *API) projectGroups(r *http.Request, id moduleIdentity, views []modproto.AgentView) {
	if len(views) == 0 || id.TrustedModule() && (id.Name == "groups" || id.Name == "scheduler") {
		return
	}
	snapshot, err := a.cfg.GroupServices.Snapshot(r.Context())
	var index map[groupproto.Member]string
	if err == nil {
		index = groups.Memberships(snapshot)
	}
	for i, v := range views {
		views[i].Group = index[groupproto.Member{Name: v.Name, Incarnation: v.Incarnation}]
	}
}
