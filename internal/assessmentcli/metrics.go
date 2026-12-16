package assessmentcli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/modules/assessments/metrics"
)

// DecorateMetricsCLI adds local table rendering to the module's operator commands.
func DecorateMetricsCLI(cmd *dispatch.Command) {
	switch cmd.Path {
	case "metrics.task":
		cmd.Local = metricsTaskLocal
	case "metrics.server":
		cmd.Local = metricsServerLocal
	}
}

func metricsTaskLocal(c *dispatch.Ctx, p registry.Request) (any, error) {
	return nil, metricsGet(c, "/api/metrics/tasks/"+url.PathEscape(p.Trimmed("key")), nil, printTaskMetrics)
}

func metricsServerLocal(c *dispatch.Ctx, p registry.Request) (any, error) {
	query := map[string]string{}
	for _, name := range []string{"agent", "image", "workflow", "since", "until"} {
		if v := p.Trimmed(name); v != "" {
			query[name] = v
		}
	}
	return nil, metricsGet(c, "/api/metrics", query, printReport)
}

func metricsGet[T any](c *dispatch.Ctx, route string, query map[string]string, printTable func(io.Writer, T) error) error {
	raw, err := newCaller(c.Socket).Call(http.MethodGet, route, query)
	if err != nil {
		return err
	}
	var result T
	if err := json.Unmarshal(raw, &result); err != nil {
		return err
	}
	if c.JSON {
		data, err := json.Marshal(result)
		if err != nil {
			return err
		}
		fmt.Fprintln(c.Out, string(data))
		return nil
	}
	return printTable(c.Out, result)
}

// formatDuration prints whole seconds as hours and minutes, "-" for null.
func formatDuration(s metrics.MetricsNullSeconds) string {
	if !s.Valid {
		return "-"
	}
	return fmt.Sprintf("%dh %02dm", s.Value/3600, s.Value%3600/60)
}

func seconds(v int64) string {
	return formatDuration(metrics.MetricsNullSeconds{Value: v, Valid: true})
}

func axisCell(a metrics.MetricsAxisScore) string {
	if a.Count == 0 {
		return "-"
	}
	return strconv.FormatFloat(a.Avg, 'f', -1, 64)
}

// qualityCell prints the average scores image_process/role/task_fit, "-"
// without scores.
func qualityCell(q metrics.MetricsQuality) string {
	if q.ImageProcess.Count+q.Role.Count+q.TaskFit.Count == 0 {
		return "-"
	}
	return axisCell(q.ImageProcess) + "/" + axisCell(q.Role) + "/" + axisCell(q.TaskFit)
}

func tokensTotal(t metrics.MetricsTokens) int64 {
	return t.Input + t.Output + t.CacheWrite + t.CacheRead
}

func printTaskMetrics(out io.Writer, m metrics.TaskMetrics) error {
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	workflows := make([]string, 0, len(m.Workflows))
	for _, v := range m.Workflows {
		workflows = append(workflows, v.Name+":"+v.Version)
	}
	if len(workflows) == 0 {
		workflows = append(workflows, "none")
	}
	u := m.Usage
	fmt.Fprintf(w, "task\t%s %s\n", m.Key, m.Title)
	fmt.Fprintf(w, "status\t%s\n", m.Status)
	fmt.Fprintf(w, "workflow\t%s\n", strings.Join(workflows, ", "))
	fmt.Fprintf(w, "lead time\t%s\n", formatDuration(m.LeadTimeS))
	fmt.Fprintf(w, "iterations\t%d\n", u.Iterations)
	fmt.Fprintf(w, "tokens\tinput %d, output %d, cache write %d, cache read %d\n", u.Tokens.Input, u.Tokens.Output, u.Tokens.CacheWrite, u.Tokens.CacheRead)
	fmt.Fprintf(w, "cost usd\t%.6g\n", u.CostUSD)
	r := m.ReworkByOutcome
	fmt.Fprintf(w, "rework rounds\t%d (changes_requested %d, rework %d, conflict %d)\n", m.ReworkRounds, r.ChangesRequested, r.Rework, r.Conflict)
	fmt.Fprintf(w, "rejected advances\t%d\n", m.RejectedAdvances)
	fmt.Fprintf(w, "customer questions\t%d\n", m.CustomerQuestions)
	fmt.Fprintf(w, "quality\t%s\t(image_process/role/task_fit)\n", qualityCell(m.Quality))
	fmt.Fprintln(w)
	fmt.Fprintln(w, "STATUS\tTIME")
	for _, status := range sortedKeys(m.StatusTimeS) {
		fmt.Fprintf(w, "%s\t%s\n", status, seconds(m.StatusTimeS[status]))
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "AGENT\tIMAGE\tVERSION\tDIGEST\tITERATIONS\tTOKENS\tCOST_USD")
	for _, a := range m.Agents {
		for _, img := range a.Images {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d\t%d\t%.6g\n", a.Agent, img.ImageRef, img.ImageVersion, shortDigest(img.ImageDigest),
				img.Iterations, tokensTotal(img.Tokens), img.CostUSD)
		}
	}
	return w.Flush()
}

func shortDigest(d string) string {
	if len(d) > 12 {
		return d[:12]
	}
	return d
}

func sortedKeys(m map[string]int64) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func printReport(out io.Writer, r metrics.MetricsReport) error {
	fmt.Fprintf(out, "period %s .. %s\n", r.Since, r.Until)
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "SLICE\tNAME\tVERSION\tITERATIONS\tTOKENS\tCOST_USD\tNO_TASK_COST_USD\tDONE\tMIXED\tLEAD_MEDIAN\tLEAD_AVG\tREWORK\tREJECTED\tQUESTIONS\tQUALITY")
	row := func(kind string, s metrics.MetricsSlice) {
		t := s.Tasks
		fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%d\t%.6g\t%.6g\t%d\t%d\t%s\t%s\t%d\t%d\t%d\t%s\n", kind, cellOr(s.Name), cellOr(s.Version),
			s.Usage.Iterations, tokensTotal(s.Usage.Tokens), s.Usage.CostUSD, s.UsageWithoutTask.CostUSD, t.Done, t.Mixed,
			formatDuration(t.LeadTimeMedianS), formatDuration(t.LeadTimeAvgS), t.Sum.ReworkRounds, t.Sum.RejectedAdvances,
			t.Sum.CustomerQuestions, qualityCell(t.Quality))
	}
	row("total", r.Total)
	for _, s := range r.Agents {
		row("agent", s)
	}
	for _, s := range r.Images {
		row("image", s)
	}
	for _, s := range r.Workflows {
		row("workflow", s)
	}
	return w.Flush()
}

func cellOr(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
