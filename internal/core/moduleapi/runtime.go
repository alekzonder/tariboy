package moduleapi

import (
	"errors"
	"net/http"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// agentRuntime is POST agents/{name}/runtime: the environment, argv and
// directory a module starts a process with "as the agent". An unknown agent is
// answered 404, an empty argv 400.
func (a *API) agentRuntime(w http.ResponseWriter, r *http.Request, id modulehost.Identity) {
	if a.cfg.Runtime == nil {
		unavailable(w, "agent runtime")
		return
	}
	var body modproto.RuntimeRequest
	if !api.DecodeJSONBody(w, r, maxBodyBytes, &body) {
		return
	}
	if len(body.Argv) == 0 {
		api.WriteErr(w, http.StatusBadRequest, "bad_request", "argv must not be empty")
		return
	}
	name := r.PathValue("name")
	resp, err := a.cfg.Runtime(name, body.Argv, body.ToolsSocket)
	if errors.Is(err, agent.ErrNotFound) {
		api.WriteErr(w, http.StatusNotFound, "not_found", "agent "+name+" does not exist")
		return
	}
	var launchErr *modproto.LaunchError
	if errors.As(err, &launchErr) {
		api.WriteErrData(w, http.StatusUnprocessableEntity, modproto.CodeLaunchFailed, launchErr.Msg,
			map[string]any{"agent_dir": launchErr.AgentDir})
		return
	}
	if err != nil {
		api.WriteError(w, a.cfg.Log, "module "+id.Name+" agent runtime", err)
		return
	}
	api.WriteOK(w, resp)
}
