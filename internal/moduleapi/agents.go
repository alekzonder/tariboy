package moduleapi

import (
	"errors"
	"net/http"

	"github.com/alekzonder/tariboy/internal/agent"
	"github.com/alekzonder/tariboy/internal/api"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/plugins"
)

// listAgents is GET agents.
func (a *API) listAgents(w http.ResponseWriter, r *http.Request, id plugins.Identity) {
	if a.cfg.Agents == nil {
		unavailable(w, "agents")
		return
	}
	views, err := a.cfg.Agents.ListAgents()
	if err != nil {
		api.WriteError(w, a.cfg.Log, "module "+id.Name+" agents", err)
		return
	}
	if views == nil {
		views = []modproto.AgentView{}
	}
	api.WriteOK(w, views)
}

// getAgent is GET agents/{name}.
func (a *API) getAgent(w http.ResponseWriter, r *http.Request, id plugins.Identity) {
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
	api.WriteOK(w, view)
}

// storeReader adapts the agent store to AgentReader.
type storeReader struct{ store *agent.Store }

// NewStoreReader returns the AgentReader over the agent store. Group is
// agent.Agent.Group and Image is agent.Agent.ImageRef.
func NewStoreReader(s *agent.Store) AgentReader { return storeReader{store: s} }

func viewOf(a agent.Agent) modproto.AgentView {
	return modproto.AgentView{Name: a.Name, Enabled: a.Enabled, Group: a.Group, Image: a.ImageRef}
}

func (s storeReader) ListAgents() ([]modproto.AgentView, error) {
	list, err := s.store.List()
	if err != nil {
		return nil, err
	}
	views := make([]modproto.AgentView, 0, len(list))
	for _, a := range list {
		views = append(views, viewOf(a))
	}
	return views, nil
}

func (s storeReader) GetAgent(name string) (modproto.AgentView, bool, error) {
	a, err := s.store.Get(name)
	if errors.Is(err, agent.ErrNotFound) {
		return modproto.AgentView{}, false, nil
	}
	if err != nil {
		return modproto.AgentView{}, false, err
	}
	return viewOf(a), true, nil
}
