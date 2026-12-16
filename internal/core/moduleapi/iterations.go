package moduleapi

import (
	"net/http"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// recentAgentIterations is GET agents/{name}/iterations.
func (a *API) recentAgentIterations(w http.ResponseWriter, r *http.Request, id modulehost.Identity) {
	a.agentIterations(w, r, id, false)
}

// terminalAgentIterations is GET agents/{name}/iterations/terminal.
func (a *API) terminalAgentIterations(w http.ResponseWriter, r *http.Request, id modulehost.Identity) {
	a.agentIterations(w, r, id, true)
}

func (a *API) agentIterations(w http.ResponseWriter, r *http.Request, id modulehost.Identity, terminal bool) {
	if a.cfg.Agents == nil {
		unavailable(w, "agents")
		return
	}
	name := r.PathValue("name")
	_, ok, err := a.cfg.Agents.GetAgent(name)
	if err != nil {
		api.WriteError(w, a.cfg.Log, "module "+id.Name+" agent", err)
		return
	}
	if !ok {
		api.WriteErr(w, http.StatusNotFound, "not_found", "agent "+name+" does not exist")
		return
	}
	var views []modproto.IterationView
	if terminal {
		views, err = a.cfg.Agents.TerminalIterations(name)
	} else {
		views, err = a.cfg.Agents.RecentIterations(name)
	}
	if err != nil {
		api.WriteError(w, a.cfg.Log, "module "+id.Name+" iteration history", err)
		return
	}
	if views == nil {
		views = []modproto.IterationView{}
	}
	api.WriteOK(w, views)
}
