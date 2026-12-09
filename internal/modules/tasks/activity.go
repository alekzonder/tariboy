package tasksmodule

import (
	"context"
	"math"
	"net/http"
	"slices"
	"sort"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/tasks"
)

// maxActivityTasks bounds one response; totals still cover every task.
const maxActivityTasks = 500

// usageLabel is the lease label of the AI proxy that names the task of a
// request: tasks.activity reads the usage per value of it.
const usageLabel = "task_id"

// TaskActivityRow is the work done on one task in the window.
type TaskActivityRow struct {
	Key             string   `json:"key"`
	Title           string   `json:"title"`
	Queue           string   `json:"queue"`
	Status          string   `json:"status"`
	Category        string   `json:"category"`
	Assignee        string   `json:"assignee"`
	Completed       bool     `json:"completed"`
	Iterations      int      `json:"iterations"`
	Requests        int      `json:"requests"`
	Tokens          int      `json:"tokens"`
	CostUSD         float64  `json:"cost_usd"`
	Comments        int      `json:"comments"`
	Outcomes        []string `json:"outcomes"`
	EnteredStatuses []string `json:"entered_statuses"`
	Agents          []string `json:"agents"`
	FirstAt         string   `json:"first_at"`
	LastAt          string   `json:"last_at"`
}

// TaskActivityTotals sums the work on every task in the window, including
// the rows a truncated report leaves out.
type TaskActivityTotals struct {
	Tasks       int     `json:"tasks"`
	Completed   int     `json:"completed"`
	Transitions int     `json:"transitions"`
	Comments    int     `json:"comments"`
	Iterations  int     `json:"iterations"`
	Requests    int     `json:"requests"`
	Tokens      int     `json:"tokens"`
	CostUSD     float64 `json:"cost_usd"`
}

// TaskActivityAgent is one agent's share of the work in the window.
type TaskActivityAgent struct {
	Agent      string  `json:"agent"`
	Tasks      int     `json:"tasks"`
	Completed  int     `json:"completed"`
	Iterations int     `json:"iterations"`
	Requests   int     `json:"requests"`
	CostUSD    float64 `json:"cost_usd"`
}

// TaskActivityReport is the work on tasks in a time window (tasks.activity);
// Agents is present only without an agent filter.
type TaskActivityReport struct {
	Since     string              `json:"since"`
	Until     string              `json:"until"`
	Agent     string              `json:"agent,omitempty"`
	Truncated bool                `json:"truncated"`
	Totals    TaskActivityTotals  `json:"totals"`
	Tasks     []TaskActivityRow   `json:"tasks"`
	Agents    []TaskActivityAgent `json:"agents,omitempty"`
}

func roundUSD(v float64) float64 { return math.Round(v*1e6) / 1e6 }

// taskActivity summarizes the work done on tasks in a time window: AI requests
// tagged with a task plus the task events, per task and, server-wide, per agent.
func (m *Module) taskActivity() modkit.Command {
	return modkit.WithResult[TaskActivityReport](modkit.Command{
		Command: modproto.Command{
			Path: "tasks.activity",
			// tariboy tasks runs taskcli; this command is only its HTTP route.
			CLIHidden: true,
			Summary:   "Summarize work on tasks in a time window",
			Args: []modproto.Arg{
				{Name: "since", Flag: "since", Short: "s", Type: modproto.ArgString, Help: "RFC 3339 time (inclusive lower bound)"},
				{Name: "until", Flag: "until", Short: "u", Type: modproto.ArgString, Help: "RFC 3339 time (exclusive upper bound)"},
				{Name: "agent", Flag: "agent", Short: "a", Type: modproto.ArgString, Help: "only this agent's work"},
			},
			HTTP: &modproto.HTTPRoute{Method: http.MethodGet, Path: "/api/task-activity"},
		},
		Handler: m.serve("tasks.activity", m.taskActivityHandler),
	})
}

func (m *Module) taskActivityHandler(ctx context.Context, actor tasks.Actor, r modkit.Request) (any, error) {
	p := modkit.Params(r.Params)
	since, err := activityBound(p.String("since"))
	if err != nil {
		return nil, err
	}
	until, err := activityBound(p.String("until"))
	if err != nil {
		return nil, err
	}
	agentName := p.String("agent")

	// The bounds are stored-format time strings, as the usage filter of the
	// core takes them; "" is an open bound.
	var usage []modproto.AIUsageRow
	if m.cfg.Ledger != nil {
		usage, err = m.cfg.Ledger.AIUsageByLabel(ctx, modproto.AIUsageQuery{
			Label: usageLabel, Agent: agentName, Since: since, Until: until})
		if err != nil {
			return nil, err
		}
	}
	keys := []string{}
	for _, u := range usage {
		if !slices.Contains(keys, u.Value) {
			keys = append(keys, u.Value)
		}
	}
	activity, err := m.cfg.Control.TaskActivity(ctx, actor,
		tasks.ActivityFilter{Since: since, Until: until, Agent: agentName, Keys: keys})
	if err != nil {
		return nil, err
	}

	rows, byKey := taskActivityRows(activity)
	perAgent := mergeTaskUsage(byKey, usage)
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].LastAt != rows[j].LastAt {
			return rows[i].LastAt > rows[j].LastAt
		}
		return rows[i].Key < rows[j].Key
	})

	report := TaskActivityReport{Since: since, Until: until, Agent: agentName, Tasks: []TaskActivityRow{}}
	addTaskActivityRows(&report, rows, perAgent)
	if agentName == "" {
		report.Agents = []TaskActivityAgent{}
		for _, a := range perAgent {
			report.Agents = append(report.Agents, *a)
		}
		sort.Slice(report.Agents, func(i, j int) bool { return report.Agents[i].Agent < report.Agents[j].Agent })
	}
	return report, nil
}

// taskActivityRows returns one row per task with task events, in activity
// order and by task key.
func taskActivityRows(activity []tasks.TaskActivity) ([]*TaskActivityRow, map[string]*TaskActivityRow) {
	byKey := map[string]*TaskActivityRow{}
	rows := make([]*TaskActivityRow, 0, len(activity))
	for _, a := range activity {
		status := a.Task.Status
		if a.Task.WorkflowStatus != "" {
			status = a.Task.WorkflowStatus
		}
		row := &TaskActivityRow{
			Key: a.Task.Key, Title: a.Task.Title, Queue: a.Task.Queue, Status: status,
			Category: a.Task.Category, Assignee: a.Task.Assignee, Completed: a.Completed,
			Comments: a.Comments, Outcomes: a.Outcomes, EnteredStatuses: a.EnteredStatuses,
			Agents: a.Agents, FirstAt: a.FirstAt, LastAt: a.LastAt,
		}
		byKey[row.Key] = row
		rows = append(rows, row)
	}
	return rows, byKey
}

// mergeTaskUsage adds the AI usage to the task rows and returns each agent's
// usage on those tasks.
func mergeTaskUsage(byKey map[string]*TaskActivityRow, usage []modproto.AIUsageRow) map[string]*TaskActivityAgent {
	perAgent := map[string]*TaskActivityAgent{}
	for _, u := range usage {
		row := byKey[u.Value]
		if row == nil {
			continue // deleted or not visible
		}
		// shortcut: an iteration that switched tasks counts once per task.
		row.Iterations += u.Iterations
		row.Requests += u.Requests
		row.Tokens += u.Tokens
		row.CostUSD = roundUSD(row.CostUSD + u.CostUSD)
		if !slices.Contains(row.Agents, u.Agent) {
			row.Agents = append(row.Agents, u.Agent)
		}
		if row.FirstAt == "" || u.FirstTS < row.FirstAt {
			row.FirstAt = u.FirstTS
		}
		if u.LastTS > row.LastAt {
			row.LastAt = u.LastTS
		}
		if perAgent[u.Agent] == nil {
			perAgent[u.Agent] = &TaskActivityAgent{Agent: u.Agent}
		}
		a := perAgent[u.Agent]
		a.Iterations += u.Iterations
		a.Requests += u.Requests
		a.CostUSD = roundUSD(a.CostUSD + u.CostUSD)
	}
	return perAgent
}

// addTaskActivityRows adds the sorted rows to the totals and the agents' task
// counts, and keeps the first maxActivityTasks of them in the report.
func addTaskActivityRows(report *TaskActivityReport, rows []*TaskActivityRow, perAgent map[string]*TaskActivityAgent) {
	for _, row := range rows {
		report.Totals.Tasks++
		if row.Completed {
			report.Totals.Completed++
		}
		report.Totals.Transitions += len(row.EnteredStatuses)
		report.Totals.Comments += row.Comments
		report.Totals.Iterations += row.Iterations
		report.Totals.Requests += row.Requests
		report.Totals.Tokens += row.Tokens
		report.Totals.CostUSD = roundUSD(report.Totals.CostUSD + row.CostUSD)
		for _, name := range row.Agents {
			if perAgent[name] == nil {
				perAgent[name] = &TaskActivityAgent{Agent: name}
			}
			perAgent[name].Tasks++
			if row.Completed {
				perAgent[name].Completed++
			}
		}
		if len(report.Tasks) < maxActivityTasks {
			report.Tasks = append(report.Tasks, *row)
		} else {
			report.Truncated = true
		}
	}
}

// storedTimeLayout is the daemon's one stored time format (store.TimeLayout):
// UTC with exactly nine fractional digits.
const storedTimeLayout = "2006-01-02T15:04:05.000000000Z"

// parseInputTime reads an RFC 3339 time with an optional fraction and any
// offset and returns it in UTC, as store.ParseInputTime does.
func parseInputTime(s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

// formatStoredTime returns t in the stored time format, as store.FormatTime
// does.
func formatStoredTime(t time.Time) string { return t.UTC().Format(storedTimeLayout) }

// activityBound validates an optional RFC 3339 bound with any offset and
// returns it in the stored time format; an empty value is "".
func activityBound(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	t, err := parseInputTime(value)
	if err != nil {
		return "", modkit.Error{Code: "bad_time", Msg: "since and until must be RFC 3339 times"}
	}
	return formatStoredTime(t), nil
}
