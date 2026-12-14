package scripts

import (
	"context"
	"net/http"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

// The nine operator commands keep the paths, routes, arguments, summaries and
// result types of the daemon's internal/core/commands/scripts.go; the manifest
// test compares them with the daemon registry and the OpenAPI snapshot.

var agentNameArg = modproto.Arg{Name: "name", Type: modproto.ArgString, Required: true, Help: "agent name"}

func (m *Module) commands() []modkit.Command {
	return []modkit.Command{
		modkit.WithResult[AgentScriptList](modkit.Command{
			Command: modproto.Command{Path: "script.ls", Summary: "List an agent's local scripts",
				Args: []modproto.Arg{agentNameArg},
				HTTP: &modproto.HTTPRoute{Method: http.MethodGet, Path: "/api/agents/{name}/scripts"}},
			Handler: m.agentCommand(func(ctl control, name string, _ modkit.Request) (any, error) {
				definitions, err := ctl.ListScripts(name)
				if err != nil {
					return nil, err
				}
				rows := make([]AgentScript, 0, len(definitions))
				for _, definition := range definitions {
					rows = append(rows, scriptDefinitionFrom(definition))
				}
				return AgentScriptList{Scripts: rows, Count: len(rows)}, nil
			}),
		}),
		modkit.WithResult[AgentScriptStarted](modkit.Command{
			Command: modproto.Command{Path: "script.run", Summary: "Run a local command once",
				Args: scriptCreateArgs(false), HTTP: &modproto.HTTPRoute{Method: http.MethodPost, Path: "/api/agents/{name}/scripts/run"}},
			Handler: m.agentCommand(scriptRunOnce),
		}),
		modkit.WithResult[AgentScriptStarted](modkit.Command{
			Command: modproto.Command{Path: "script.schedule", Summary: "Schedule a fixed-interval local command",
				Args: scriptCreateArgs(true), HTTP: &modproto.HTTPRoute{Method: http.MethodPost, Path: "/api/agents/{name}/scripts/schedule"}},
			Handler: m.agentCommand(scriptSchedule),
		}),
		modkit.WithResult[AgentScriptRun](m.scriptRunAction("script.rerun", "Run a stored script now, resuming a stopped schedule", http.MethodPost, "/api/agents/{name}/scripts/{id}/rerun",
			func(ctl control, name, id string) (any, error) {
				run, err := ctl.RerunScript(name, id)
				return scriptRunFrom(run), err
			})),
		modkit.WithResult[AgentScriptRunList](m.scriptRunAction("script.runs", "List a script's runs", http.MethodGet, "/api/agents/{name}/scripts/{id}/runs",
			func(ctl control, name, id string) (any, error) {
				runs, err := ctl.ListScriptRuns(name, id)
				if err != nil {
					return nil, err
				}
				rows := make([]AgentScriptRun, 0, len(runs))
				for _, run := range runs {
					rows = append(rows, scriptRunFrom(run))
				}
				return AgentScriptRunList{Runs: rows, Count: len(rows)}, nil
			})),
		modkit.WithResult[AgentScriptRun](m.scriptRunAction("script.run-get", "Get one script run", http.MethodGet, "/api/agents/{name}/script-runs/{id}",
			func(ctl control, name, id string) (any, error) {
				run, err := ctl.GetScriptRun(name, id)
				return scriptRunFrom(run), err
			})),
		modkit.WithResult[AgentScriptRunLog](m.scriptRunAction("script.logs", "Read a bounded script run log tail", http.MethodGet, "/api/agents/{name}/script-runs/{id}/logs",
			func(ctl control, name, id string) (any, error) {
				run, err := ctl.GetScriptRun(name, id)
				if err != nil {
					return nil, err
				}
				logText, err := ctl.LogScriptRun(name, id)
				if err != nil {
					return nil, err
				}
				return AgentScriptRunLog{Run: scriptRunFrom(run), Log: logText}, nil
			})),
		modkit.WithResult[AgentScriptCancelResult](m.scriptRunAction("script.cancel", "Cancel a script or one run", http.MethodPost, "/api/agents/{name}/script-targets/{id}/cancel",
			func(ctl control, name, id string) (any, error) {
				if err := ctl.CancelScriptTarget(name, id); err != nil {
					return nil, err
				}
				return AgentScriptCancelResult{ID: id, Cancelled: true}, nil
			})),
		modkit.WithResult[AgentScriptRemoveResult](m.scriptRunAction("script.rm", "Remove an inactive script", http.MethodDelete, "/api/agents/{name}/scripts/{id}",
			func(ctl control, name, id string) (any, error) {
				if err := ctl.RemoveScript(name, id); err != nil {
					return nil, err
				}
				return AgentScriptRemoveResult{ID: id, Removed: true}, nil
			})),
	}
}

func scriptCreateArgs(schedule bool) []modproto.Arg {
	args := []modproto.Arg{
		agentNameArg,
		{Name: "script_name", Flag: "script-name", Type: modproto.ArgString, Required: true, Help: "script name"},
		{Name: "description", Type: modproto.ArgString, Required: true, Help: "description"},
		{Name: "command", Type: modproto.ArgString, Required: true, Help: "shell command"},
	}
	if schedule {
		args = append(args,
			modproto.Arg{Name: "interval_seconds", Flag: "interval-seconds", Type: modproto.ArgInt, Required: true, Help: "delay after each completion"},
			modproto.Arg{Name: "quiet_exit", Flag: "quiet-exit", Type: modproto.ArgInt, Help: "deprecated: the quiet exit code is always 111; another value wraps the command so that code is reported as 111"})
	}
	return args
}

func scriptRunOnce(ctl control, name string, r modkit.Request) (any, error) {
	in := CreateOnce{}
	for field, dst := range map[string]*string{"script_name": &in.Name, "description": &in.Description, "command": &in.Command} {
		v, _, err := r.OptString(field)
		if err != nil {
			return nil, err
		}
		*dst = v
	}
	definition, run, err := ctl.RunOnce(name, in)
	if err != nil {
		return nil, err
	}
	return AgentScriptStarted{Script: scriptDefinitionFrom(definition), Run: scriptRunFrom(run)}, nil
}

func scriptSchedule(ctl control, name string, r modkit.Request) (any, error) {
	in := CreateSchedule{}
	for field, dst := range map[string]*string{"script_name": &in.Name, "description": &in.Description, "command": &in.Command} {
		v, _, err := r.OptString(field)
		if err != nil {
			return nil, err
		}
		*dst = v
	}
	interval, _, err := r.OptInt("interval_seconds")
	if err != nil {
		return nil, err
	}
	in.IntervalSeconds = interval
	quiet, has, err := r.OptInt("quiet_exit")
	if err != nil {
		return nil, err
	}
	if has {
		in.QuietExit = &quiet
	}
	definition, run, err := ctl.ScheduleScript(name, in)
	if err != nil {
		return nil, err
	}
	return AgentScriptStarted{Script: scriptDefinitionFrom(definition), Run: scriptRunFrom(run)}, nil
}

// agentCommand is the handler of a command on one agent: the agent must be
// known to the core, as getAgent required, then action runs on the control.
func (m *Module) agentCommand(action func(ctl control, name string, r modkit.Request) (any, error)) func(context.Context, modkit.Request) (any, error) {
	return func(ctx context.Context, r modkit.Request) (any, error) {
		name, err := r.String("name")
		if err != nil {
			return nil, err
		}
		return m.with(func(s *state) (any, error) {
			if err := checkAgent(ctx, s.core, name); err != nil {
				return nil, err
			}
			result, err := action(s.ctl, name, r)
			return result, publicError(name, err)
		})
	}
}

func (m *Module) scriptRunAction(path, summary, method, route string, action func(ctl control, name, id string) (any, error)) modkit.Command {
	return modkit.Command{
		Command: modproto.Command{Path: path, Summary: summary,
			Args: []modproto.Arg{agentNameArg, {Name: "id", Type: modproto.ArgString, Required: true, Help: "script or run id"}},
			HTTP: &modproto.HTTPRoute{Method: method, Path: route}},
		Handler: m.agentCommand(func(ctl control, name string, r modkit.Request) (any, error) {
			id, err := r.String("id")
			if err != nil {
				return nil, err
			}
			return action(ctl, name, id)
		}),
	}
}
