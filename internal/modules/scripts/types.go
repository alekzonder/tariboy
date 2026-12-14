package scripts

// The result types of the operator commands. They moved here from
// internal/core/commands with their names, fields and JSON tags unchanged: the
// names are the OpenAPI component names, and the committed snapshot and the
// generated UI types depend on them.

// AgentScriptRun is one run of an agent's local script; PID and ExitCode appear
// once the run has them.
type AgentScriptRun struct {
	ID              string `json:"id"`
	ScriptID        string `json:"script_id"`
	Agent           string `json:"agent"`
	Status          string `json:"status"`
	CancelRequested bool   `json:"cancel_requested"`
	PID             *int   `json:"pid,omitempty"`
	ExitCode        *int   `json:"exit_code,omitempty"`
	CreatedAt       string `json:"created_at"`
	StartedAt       string `json:"started_at"`
	FinishedAt      string `json:"finished_at"`
	LogPath         string `json:"log_path"`
}

// AgentScript is an agent's local script with its latest run, if any.
type AgentScript struct {
	ID              string          `json:"id"`
	Agent           string          `json:"agent"`
	Name            string          `json:"name"`
	Description     string          `json:"description"`
	Command         string          `json:"command"`
	Mode            string          `json:"mode"`
	IntervalSeconds int             `json:"interval_seconds"`
	State           string          `json:"state"`
	CreatedAt       string          `json:"created_at"`
	NextRunAt       string          `json:"next_run_at"`
	LatestRun       *AgentScriptRun `json:"latest_run,omitempty"`
}

// AgentScriptList is the script.ls result.
type AgentScriptList struct {
	Scripts []AgentScript `json:"scripts"`
	Count   int           `json:"count"`
}

// AgentScriptStarted is a created script with its first run (script.run,
// script.schedule).
type AgentScriptStarted struct {
	Script AgentScript    `json:"script"`
	Run    AgentScriptRun `json:"run"`
}

// AgentScriptRunList is the script.runs result.
type AgentScriptRunList struct {
	Runs  []AgentScriptRun `json:"runs"`
	Count int              `json:"count"`
}

// AgentScriptRunLog is a run with the bounded tail of its log (script.logs).
type AgentScriptRunLog struct {
	Run AgentScriptRun `json:"run"`
	Log string         `json:"log"`
}

// AgentScriptCancelResult is the script.cancel result.
type AgentScriptCancelResult struct {
	ID        string `json:"id"`
	Cancelled bool   `json:"cancelled"`
}

// AgentScriptRemoveResult is the script.rm result.
type AgentScriptRemoveResult struct {
	ID      string `json:"id"`
	Removed bool   `json:"removed"`
}

func scriptRunFrom(run Run) AgentScriptRun {
	return AgentScriptRun(run)
}

func scriptDefinitionFrom(definition Definition) AgentScript {
	view := AgentScript{ID: definition.ID, Agent: definition.Agent, Name: definition.Name, Description: definition.Description,
		Command: definition.Command, Mode: definition.Mode, IntervalSeconds: definition.IntervalSeconds, State: definition.State,
		CreatedAt: definition.CreatedAt, NextRunAt: definition.NextRunAt}
	if definition.LatestRun != nil {
		latest := scriptRunFrom(*definition.LatestRun)
		view.LatestRun = &latest
	}
	return view
}
