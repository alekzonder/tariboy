package moduleapi

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/alekzonder/tariboy/internal/core/ailimits"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/plugins"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// Bounds of the AI routes.
const (
	// maxAILimits bounds the set of PUT ai/limits.
	maxAILimits = 10000
	// maxAILimitsBody bounds the body of PUT ai/limits and of POST
	// ai/usage/sum: room for one limit, or one set, of 100 000 values of 128
	// bytes. Tasks sums the same subtree key sets it registers as limits.
	maxAILimitsBody = 16 << 20
	// maxAIUsageSets bounds the sets of POST ai/usage/sum.
	maxAIUsageSets = 1000
	// usageLabelTaskID is the only label GET ai/usage/by-label groups by.
	usageLabelTaskID = "task_id"
)

// AI is the AI spending the module API serves: the limits a module registers
// (ailimits.Store) and the usage recorded by the AI proxy. An error wrapping
// ailimits.ErrInvalid refuses what the caller sent and is answered 400.
// NewAI builds the one the daemon and the moduleapitest harness use.
type AI interface {
	// ReplaceGuarded checks admission under the writer, replaces the
	// module's limits and returns how many it added, changed or removed.
	ReplaceGuarded(module string, limits []modproto.AILimit, admit func() error) (changed int, err error)
	// Sum returns the cost of the requests whose label value is in values,
	// rounded to 6 decimals; 0 for no values.
	Sum(label string, values []string) (float64, error)
	// UsageByLabel returns the AI work per value of q.Label and agent. The
	// route has checked the label: it is task_id.
	UsageByLabel(q modproto.AIUsageQuery) ([]modproto.AIUsageRow, error)
}

// TaskUsageReader reads the AI work per task and agent
// (aiproxy.Store.TaskUsageRows).
type TaskUsageReader interface {
	TaskUsageRows(q modproto.AIUsageQuery) ([]modproto.AIUsageRow, error)
}

// NewAI is the AI over the limits store limits and the AI proxy's request
// log usage.
func NewAI(limits *ailimits.Store, usage TaskUsageReader) AI {
	return storeAI{Store: limits, usage: usage}
}

type storeAI struct {
	*ailimits.Store
	usage TaskUsageReader
}

// UsageByLabel implements AI.
func (a storeAI) UsageByLabel(q modproto.AIUsageQuery) ([]modproto.AIUsageRow, error) {
	return a.usage.TaskUsageRows(q)
}

// putAILimits is PUT ai/limits: the set replaces the module's limits.
func (a *API) putAILimits(w http.ResponseWriter, r *http.Request, id plugins.Identity) {
	if a.cfg.AI == nil {
		unavailable(w, "AI limits")
		return
	}
	var body modproto.AILimitsRequest
	if !decodeWholeBody(w, r, maxAILimitsBody, &body) {
		return
	}
	if len(body.Limits) > maxAILimits {
		api.WriteErr(w, http.StatusBadRequest, "invalid_argument", "at most "+strconv.Itoa(maxAILimits)+" limits")
		return
	}
	changed, err := a.cfg.AI.ReplaceGuarded(id.Name, body.Limits, a.admitRegistration(r, id))
	if err != nil {
		a.aiError(w, id, "AI limits", err)
		return
	}
	api.WriteOK(w, modproto.AILimitsResponse{Limits: len(body.Limits), Changed: changed})
}

// postAIUsageSum is POST ai/usage/sum: the AI spending of each set, in the
// order of the request.
func (a *API) postAIUsageSum(w http.ResponseWriter, r *http.Request, id plugins.Identity) {
	if a.cfg.AI == nil {
		unavailable(w, "AI usage")
		return
	}
	var body modproto.AIUsageSumRequest
	if !api.DecodeJSONBody(w, r, maxAILimitsBody, &body) {
		return
	}
	if msg := checkUsageSets(body.Sets); msg != "" {
		api.WriteErr(w, http.StatusBadRequest, "invalid_argument", msg)
		return
	}
	if len(body.Sets) == 0 {
		// No set reaches Sum, which checks the label: check it with none.
		if _, err := a.cfg.AI.Sum(body.Label, nil); err != nil {
			a.aiError(w, id, "AI usage sum", err)
			return
		}
	}
	sums := make([]modproto.AIUsageSum, 0, len(body.Sets))
	for _, set := range body.Sets {
		cost, err := a.cfg.AI.Sum(body.Label, set.Values)
		if err != nil {
			a.aiError(w, id, "AI usage sum", err)
			return
		}
		sums = append(sums, modproto.AIUsageSum{ID: set.ID, CostUSD: cost})
	}
	api.WriteOK(w, modproto.AIUsageSumResponse{Sums: sums})
}

// checkUsageSets returns why sets are refused, or "".
func checkUsageSets(sets []modproto.AIUsageSet) string {
	if len(sets) > maxAIUsageSets {
		return "at most " + strconv.Itoa(maxAIUsageSets) + " sets"
	}
	seen := make(map[string]bool, len(sets))
	for i, set := range sets {
		switch {
		case set.ID == "":
			return "sets[" + strconv.Itoa(i) + "].id is empty"
		case seen[set.ID]:
			return "set id " + strconv.Quote(set.ID) + " is repeated"
		case len(set.Values) > ailimits.MaxValues:
			return "set " + set.ID + ": values: " + strconv.Itoa(len(set.Values)) + " values; want at most " + strconv.Itoa(ailimits.MaxValues)
		}
		seen[set.ID] = true
		for j, v := range set.Values {
			if len(v) < 1 || len(v) > ailimits.MaxValueBytes {
				return "set " + set.ID + ": values[" + strconv.Itoa(j) + "]: " + strconv.Itoa(len(v)) +
					" bytes; want 1 to " + strconv.Itoa(ailimits.MaxValueBytes)
			}
		}
	}
	return ""
}

// getAIUsageByLabel is GET ai/usage/by-label: the AI work per task and agent.
func (a *API) getAIUsageByLabel(w http.ResponseWriter, r *http.Request, id plugins.Identity) {
	if a.cfg.AI == nil {
		unavailable(w, "AI usage")
		return
	}
	query := r.URL.Query()
	q := modproto.AIUsageQuery{Label: query.Get("label"), Agent: query.Get("agent"),
		Since: query.Get("since"), Until: query.Get("until")}
	if q.Label != usageLabelTaskID {
		api.WriteErr(w, http.StatusBadRequest, "invalid_argument",
			"label "+strconv.Quote(q.Label)+" is not "+usageLabelTaskID)
		return
	}
	rows, err := a.cfg.AI.UsageByLabel(q)
	if err != nil {
		a.aiError(w, id, "AI usage by label", err)
		return
	}
	if rows == nil {
		rows = []modproto.AIUsageRow{}
	}
	api.WriteOK(w, modproto.AIUsageByLabelResponse{Rows: rows})
}

// aiError answers an error of the AI dependency: a refusal of what the caller
// sent is 400 invalid_argument with its text, anything else is internal.
func (a *API) aiError(w http.ResponseWriter, id plugins.Identity, what string, err error) {
	if errors.Is(err, ailimits.ErrInvalid) {
		api.WriteErr(w, http.StatusBadRequest, "invalid_argument", err.Error())
		return
	}
	api.WriteError(w, a.cfg.Log, "module "+id.Name+" "+what, err)
}
