package taskproto

import "context"

// MaxTaskTitleKeys is the maximum number of keys in a title lookup.
const MaxTaskTitleKeys = 500

// TaskTitles reads titles of tasks visible to the requested agent.
type TaskTitles interface {
	TaskTitles(context.Context, TaskTitlesRequest) (TaskTitlesResponse, error)
}

type TaskTitlesRequest struct {
	Agent string   `json:"agent"`
	Keys  []string `json:"keys"`
}

type TaskTitlesResponse struct {
	// Titles is indexed by the original keys, including aliases.
	Titles map[string]string `json:"titles"`
}
