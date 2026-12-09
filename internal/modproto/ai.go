package modproto

// AILimit is a spending limit over the values of a lease label: the AI proxy
// refuses a request whose label value is one of Values once the requests of
// all of Values cost LimitUSD or more. A module replaces its whole set of
// limits at once.
type AILimit struct {
	// ID names the limit in the module: ^[a-z0-9][a-z0-9:._-]{0,63}$.
	ID string `json:"id"`
	// Label is the lease label the values are of: "task_id" or "epic_id".
	Label string `json:"label"`
	// Values are 1 to 100 000 label values, each 1 to 128 bytes.
	Values []string `json:"values"`
	// LimitUSD is the limit in USD: finite and above 0.
	LimitUSD float64 `json:"limit_usd"`
	// Message is the text of the refusal: one line, 1 to 200 bytes.
	Message string `json:"message"`
	// Scope is the scope of the audit event: one line, 1 to 100 bytes.
	Scope string `json:"scope"`
}

// AILimitExhausted is the data of the event ai.limit.exhausted: the AI proxy
// refused a request of the event's agent because the limit of a module is
// spent. The proxy writes at most one event for each module, limit and value
// in 10 seconds.
type AILimitExhausted struct {
	// Module is the module that registered the limit.
	Module string `json:"module"`
	// Limit is the ID of the limit in the module.
	Limit string `json:"limit"`
	// Label is the lease label the proxy checked: "task_id".
	Label string `json:"label"`
	// Value is the label value of the refused request, as the lease
	// carries it.
	Value string `json:"value"`
	// LimitUSD is the limit in USD.
	LimitUSD float64 `json:"limit_usd"`
	// SpentUSD is what the limit's values spent, rounded to 6 decimals.
	SpentUSD float64 `json:"spent_usd"`
}

// AILimitsRequest is the body of PUT ai/limits: the whole set of the module's
// limits, which replaces the set it holds. An empty or missing list removes
// every limit of the module.
type AILimitsRequest struct {
	// Limits are at most 10 000 limits, each valid as AILimit describes.
	Limits []AILimit `json:"limits"`
}

// AILimitsResponse is the answer of PUT ai/limits.
type AILimitsResponse struct {
	// Limits is how many limits the module holds after the call.
	Limits int `json:"limits"`
	// Changed is how many limits the call added, changed or removed.
	Changed int `json:"changed"`
}

// AIUsageSet is one set of label values whose AI spending is summed.
type AIUsageSet struct {
	// ID names the set in the request: not empty, unique in the request.
	ID string `json:"id"`
	// Values are 0 to 100 000 label values, each 1 to 128 bytes; an empty
	// set sums to 0.
	Values []string `json:"values"`
}

// AIUsageSumRequest is the body of POST ai/usage/sum.
type AIUsageSumRequest struct {
	// Label is the lease label the values are of: "task_id" or "epic_id".
	Label string `json:"label"`
	// Sets are at most 1000 sets.
	Sets []AIUsageSet `json:"sets"`
}

// AIUsageSum is the AI spending of one set.
type AIUsageSum struct {
	// ID is the id of the set.
	ID string `json:"id"`
	// CostUSD is the cost of the requests whose label value is in the set,
	// rounded to 6 decimals.
	CostUSD float64 `json:"cost_usd"`
}

// AIUsageSumResponse is the answer of POST ai/usage/sum.
type AIUsageSumResponse struct {
	// Sums are the sums of the sets, in the order of the request.
	Sums []AIUsageSum `json:"sums"`
}

// AIUsageQuery is the query of GET ai/usage/by-label.
type AIUsageQuery struct {
	// Label is the lease label to group by; required, and only "task_id"
	// is accepted.
	Label string
	// Agent keeps the requests of one agent; empty keeps every agent.
	Agent string
	// Since is the inclusive lower bound of the request time, in the stored
	// time format; empty means no bound.
	Since string
	// Until is the exclusive upper bound of the request time, in the stored
	// time format; empty means no bound.
	Until string
}

// AIUsageRow is the AI work of one label value by one agent.
type AIUsageRow struct {
	// Value is the label value.
	Value string `json:"value"`
	// Agent is the agent that made the requests.
	Agent string `json:"agent"`
	// Iterations is the number of distinct iterations.
	Iterations int `json:"iterations"`
	// Requests is the number of requests.
	Requests int `json:"requests"`
	// Tokens is the sum of the four token kinds.
	Tokens int `json:"tokens"`
	// CostUSD is the cost of the requests.
	CostUSD float64 `json:"cost_usd"`
	// FirstTS and LastTS are the times of the first and the last request,
	// in the stored time format.
	FirstTS string `json:"first_ts"`
	LastTS  string `json:"last_ts"`
}

// AIUsageByLabelResponse is the answer of GET ai/usage/by-label.
type AIUsageByLabelResponse struct {
	// Rows are ordered by value, then agent.
	Rows []AIUsageRow `json:"rows"`
}
