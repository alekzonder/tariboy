package moduleapi

import (
	"net/http"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// Focus sets and takes back the focus of an agent's running iteration: the
// labels of its AI lease and its focus key. The daemon fills it with the loop
// manager (loop.Manager).
type Focus interface {
	// SetIterationFocus sets the labels when the lease has none and, when
	// exactly one live lease matched, the key when the iteration has none.
	// It returns the live leases matched and what it set.
	SetIterationFocus(agent, iteration, key, taskID, epicID string) (int, modproto.IterationFocusParts)
	// ClearIterationFocus takes back the parts named and returns what it
	// cleared.
	ClearIterationFocus(agent, iteration string, parts modproto.IterationFocusParts) modproto.IterationFocusParts
}

// postIterationFocus is POST iterations/focus: it sets, or with clear takes
// back, the lease labels and the focus key of the agent's running iteration.
// A request for another iteration, or one without a live lease, changes
// nothing and answers what it set: nothing.
func (a *API) postIterationFocus(w http.ResponseWriter, r *http.Request, _ modulehost.Identity) {
	if a.cfg.Focus == nil {
		unavailable(w, "iteration focus")
		return
	}
	var body modproto.IterationFocusRequest
	if !api.DecodeJSONBody(w, r, maxBodyBytes, &body) {
		return
	}
	if body.Agent == "" || body.Iteration == "" {
		api.WriteErr(w, http.StatusBadRequest, "bad_request", "agent and iteration must not be empty")
		return
	}
	if body.Clear != nil {
		cleared := a.cfg.Focus.ClearIterationFocus(body.Agent, body.Iteration, *body.Clear)
		api.WriteOK(w, modproto.IterationFocusResponse{Set: cleared})
		return
	}
	value, parent := bundled.LeaseLabels(body.Labels)
	if value == "" {
		api.WriteErr(w, http.StatusBadRequest, "bad_request", "labels."+bundled.BudgetLabel+" must not be empty")
		return
	}
	leases, set := a.cfg.Focus.SetIterationFocus(body.Agent, body.Iteration, body.Key, value, parent)
	api.WriteOK(w, modproto.IterationFocusResponse{Leases: leases, Set: set})
}
