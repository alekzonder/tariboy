package assessmentcli

import (
	"bytes"
	"strings"
	"testing"

	metrics "github.com/alekzonder/tariboy/internal/modules/assessments/assessmentwire"
)

func TestMetricsPrintsHoursAndMinutes(t *testing.T) {
	t.Parallel()
	if got := formatDuration(metrics.MetricsNullSeconds{Value: 12*3600 + 5*60 + 59, Valid: true}); got != "12h 05m" {
		t.Fatalf("duration = %q", got)
	}
	if got := formatDuration(metrics.MetricsNullSeconds{}); got != "-" {
		t.Fatalf("null duration = %q", got)
	}
}

func TestMetricsReportPrintsCostWithoutTask(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	rep := metrics.MetricsReport{Total: metrics.MetricsSlice{Usage: metrics.MetricsUsage{Iterations: 3, CostUSD: 2.5},
		UsageWithoutTask: metrics.MetricsUsage{Iterations: 1, CostUSD: 0.75}}}
	if err := printReport(&out, rep); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(out.String(), "\n")
	header, total := strings.Fields(lines[1]), strings.Fields(lines[2])
	at := -1
	for i, h := range header {
		if h == "NO_TASK_COST_USD" {
			at = i
		}
	}
	if at < 1 || header[at-1] != "COST_USD" || len(total) != len(header) || total[at-1] != "2.5" || total[at] != "0.75" {
		t.Fatalf("report output:\n%s", out.String())
	}
}
