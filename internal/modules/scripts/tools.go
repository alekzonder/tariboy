package scripts

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

// The eight agent tool routes of internal/core/agentapi, served for the agent the
// gateway names in X-Tariboy-Agent. The gateway checks the capability; the
// module takes the agent only from that header, never from the body or the
// query. The views and the body handling are those of agentapi.

// maxBodyBytes bounds an agent route body, as agentapi.maxBodyBytes.
const maxBodyBytes = 1 << 20

// agentRoute is one agent route: its method, path and handler.
type agentRoute struct {
	method, path string
	handle       func(ctl control, agent string, w http.ResponseWriter, r *http.Request) (any, error)
}

func agentRouteTable() []agentRoute {
	return []agentRoute{
		{http.MethodPost, "/tools/script/run", toolRunOnce},
		{http.MethodPost, "/tools/script/schedule", toolSchedule},
		{http.MethodPost, "/tools/script/rerun", toolRerun},
		{http.MethodGet, "/tools/script/ls", toolList},
		{http.MethodGet, "/tools/script/runs/{id}", toolRuns},
		{http.MethodGet, "/tools/script/logs/{id}", toolLogs},
		{http.MethodPost, "/tools/script/cancel", toolCancel},
		{http.MethodPost, "/tools/script/rm", toolRemove},
	}
}

// agentRoutes are the agent routes of the manifest.
func agentRoutes() []modproto.AgentRoute {
	var out []modproto.AgentRoute
	for _, r := range agentRouteTable() {
		out = append(out, modproto.AgentRoute{Method: r.method, Path: r.path, Capability: capability})
	}
	return out
}

// routes registers the agent routes and the raw download route.
func (m *Module) routes(mux *http.ServeMux) {
	for _, rt := range agentRouteTable() {
		mux.HandleFunc(rt.method+" "+rt.path, m.agentHandler(rt.handle))
	}
	mux.HandleFunc(http.MethodGet+" "+downloadRoute, m.serveDownload)
}

// errBodyWritten tells agentHandler that the handler has answered already.
var errBodyWritten = errors.New("answer written")

func (m *Module) agentHandler(handle func(ctl control, agent string, w http.ResponseWriter, r *http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_, _, agent, _ := modkit.Identity(r)
		if agent == "" {
			modkit.WriteError(w, modkit.Error{Status: http.StatusBadRequest, Code: "bad_request", Msg: "missing agent identity"})
			return
		}
		// The body is read before the state is taken: a client that stalls
		// mid-upload must not hold the read lock that module.stop waits for.
		if bufferBody(w, r) != nil {
			return
		}
		result, err := m.with(func(s *state) (any, error) {
			result, err := handle(s.ctl, agent, w, r)
			return result, publicError(agent, err)
		})
		switch {
		case errors.Is(err, errBodyWritten):
		case err != nil:
			modkit.WriteError(w, err)
		default:
			modkit.WriteOK(w, result)
		}
	}
}

// bufferBody reads the request body into memory, at most maxBodyBytes, and
// puts it back as r.Body for decodeBody. A larger body is 413 too_large and a
// failed read 400 bad_json, the answers decodeBody gives; it then returns
// errBodyWritten.
func bufferBody(w http.ResponseWriter, r *http.Request) error {
	if r.Body == nil || r.Body == http.NoBody {
		return nil
	}
	defer r.Body.Close()
	tooLarge := modkit.Error{Status: http.StatusRequestEntityTooLarge, Code: "too_large", Msg: "request body exceeds the size limit"}
	if r.ContentLength > maxBodyBytes {
		modkit.WriteError(w, tooLarge)
		return errBodyWritten
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	switch {
	case err != nil:
		modkit.WriteError(w, modkit.Error{Status: http.StatusBadRequest, Code: "bad_json", Msg: "request body is not valid JSON"})
		return errBodyWritten
	case int64(len(raw)) > maxBodyBytes:
		modkit.WriteError(w, tooLarge)
		return errBodyWritten
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	r.ContentLength = int64(len(raw))
	return nil
}

// decodeBody decodes a JSON body as api.DecodeJSONBody does: an empty body
// leaves v unchanged; a body over the limit is 413 too_large, any other
// failure 400 bad_json with a fixed text. On failure it answers and returns
// errBodyWritten.
func decodeBody(w http.ResponseWriter, r *http.Request, v any) error {
	if r.Body == nil {
		return nil
	}
	defer r.Body.Close()
	tooLarge := modkit.Error{Status: http.StatusRequestEntityTooLarge, Code: "too_large", Msg: "request body exceeds the size limit"}
	if r.ContentLength > maxBodyBytes {
		modkit.WriteError(w, tooLarge)
		return errBodyWritten
	}
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(v)
	var maxErr *http.MaxBytesError
	switch {
	case err == nil || errors.Is(err, io.EOF):
		return nil
	case errors.As(err, &maxErr):
		modkit.WriteError(w, tooLarge)
	default:
		modkit.WriteError(w, modkit.Error{Status: http.StatusBadRequest, Code: "bad_json", Msg: "request body is not valid JSON"})
	}
	return errBodyWritten
}

func toolRunOnce(ctl control, agent string, w http.ResponseWriter, r *http.Request) (any, error) {
	var body CreateOnce
	if err := decodeBody(w, r, &body); err != nil {
		return nil, err
	}
	if body.Description == "" {
		body.Description = body.Name
	}
	definition, run, err := ctl.RunOnce(agent, body)
	if err != nil {
		return nil, err
	}
	return map[string]any{"script": scriptView(definition), "run": scriptRunView(run)}, nil
}

func toolSchedule(ctl control, agent string, w http.ResponseWriter, r *http.Request) (any, error) {
	var body CreateSchedule
	if err := decodeBody(w, r, &body); err != nil {
		return nil, err
	}
	if body.Description == "" {
		body.Description = body.Name
	}
	definition, run, err := ctl.ScheduleScript(agent, body)
	if err != nil {
		return nil, err
	}
	return map[string]any{"script": scriptView(definition), "run": scriptRunView(run)}, nil
}

func toolList(ctl control, agent string, _ http.ResponseWriter, _ *http.Request) (any, error) {
	records, err := ctl.ListScripts(agent)
	if err != nil {
		return nil, err
	}
	rows := make([]map[string]any, 0, len(records))
	for _, definition := range records {
		rows = append(rows, scriptView(definition))
	}
	return map[string]any{"scripts": rows, "count": len(rows)}, nil
}

func toolRerun(ctl control, agent string, w http.ResponseWriter, r *http.Request) (any, error) {
	var body struct {
		ID string `json:"id"`
	}
	if err := decodeBody(w, r, &body); err != nil {
		return nil, err
	}
	run, err := ctl.RerunScript(agent, body.ID)
	if err != nil {
		return nil, err
	}
	return scriptRunView(run), nil
}

func toolRuns(ctl control, agent string, _ http.ResponseWriter, r *http.Request) (any, error) {
	runs, err := ctl.ListScriptRuns(agent, r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	rows := make([]map[string]any, 0, len(runs))
	for _, run := range runs {
		rows = append(rows, scriptRunView(run))
	}
	return map[string]any{"runs": rows, "count": len(rows)}, nil
}

func toolLogs(ctl control, agent string, _ http.ResponseWriter, r *http.Request) (any, error) {
	run, err := ctl.GetScriptRun(agent, r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	logText, err := ctl.LogScriptRun(agent, run.ID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"run": scriptRunView(run), "log": logText}, nil
}

func toolCancel(ctl control, agent string, w http.ResponseWriter, r *http.Request) (any, error) {
	var body struct{ ID string }
	if err := decodeBody(w, r, &body); err != nil {
		return nil, err
	}
	if err := ctl.CancelScriptTarget(agent, body.ID); err != nil {
		return nil, err
	}
	return map[string]any{"id": body.ID, "cancelled": true}, nil
}

func toolRemove(ctl control, agent string, w http.ResponseWriter, r *http.Request) (any, error) {
	var body struct{ ID string }
	if err := decodeBody(w, r, &body); err != nil {
		return nil, err
	}
	if err := ctl.RemoveScript(agent, body.ID); err != nil {
		return nil, err
	}
	return map[string]any{"id": body.ID, "removed": true}, nil
}

// scriptView is agentapi.scriptView.
func scriptView(definition Definition) map[string]any {
	row := map[string]any{"id": definition.ID, "agent": definition.Agent, "name": definition.Name, "description": definition.Description,
		"command": definition.Command, "mode": definition.Mode, "interval_seconds": definition.IntervalSeconds, "state": definition.State,
		"created_at": definition.CreatedAt, "next_run_at": definition.NextRunAt}
	if definition.LatestRun != nil {
		row["latest_run"] = scriptRunView(*definition.LatestRun)
	}
	return row
}

// scriptRunView is agentapi.scriptRunView: no cancel_requested, and pid and
// exit_code only when set.
func scriptRunView(run Run) map[string]any {
	row := map[string]any{"id": run.ID, "script_id": run.ScriptID, "agent": run.Agent, "status": run.Status,
		"created_at": run.CreatedAt, "started_at": run.StartedAt, "finished_at": run.FinishedAt, "log_path": run.LogPath}
	if run.PID != nil {
		row["pid"] = *run.PID
	}
	if run.ExitCode != nil {
		row["exit_code"] = *run.ExitCode
	}
	return row
}
