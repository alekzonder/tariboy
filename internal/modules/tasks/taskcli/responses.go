package taskcli

// Only the fields used for text output, polling and retries are decoded.
// JSON output passes the full response through unchanged.
type workflowView struct {
	Name, Version, Status, Category, Owner, Holder string
	WaitingOn                                      string `json:"waiting_on"`
	PausedReason                                   string `json:"paused_reason"`
	Outcomes                                       []outcomeView
	Artifacts                                      []artifact
	Visits                                         []struct {
		Status, Outcome, Message string
		EnteredBy                string `json:"entered_by"`
	}
	LastRequest *transitionRequest `json:"last_request"`
}

type artifact struct{ Name, Author, Value string }

type outcomeView struct {
	On, To                    string
	Requires, Missing, Checks []string
	CheckDetails              []struct{ Description string } `json:"check_details"`
}

type transitionRequest struct {
	ID                    int64
	Outcome, State, Actor string
	ResultMessage         string `json:"result_message"`
	WaitSeconds           int    `json:"wait_seconds"`
}

type scriptRun struct {
	ID                           int64
	Kind, Script, State, Verdict string
	ExitCode                     *int   `json:"exit_code"`
	StartedAt                    string `json:"started_at"`
	FinishedAt                   string `json:"finished_at"`
}
