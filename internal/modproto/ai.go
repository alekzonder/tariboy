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
