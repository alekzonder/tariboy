package metrics

import (
	"net/http"

	"github.com/alekzonder/tariboy/internal/modules/assessments/assessmentwire"
)

// Error is a metrics request error with its HTTP status.
type Error struct {
	Status int
	Code   string
	Msg    string
}

func (e *Error) Error() string { return e.Msg }

func errInvalid(msg string) error {
	return &Error{Status: http.StatusBadRequest, Code: "invalid_param", Msg: msg}
}

type (
	MetricsTokens            = assessmentwire.MetricsTokens
	MetricsUsage             = assessmentwire.MetricsUsage
	MetricsNullSeconds       = assessmentwire.MetricsNullSeconds
	MetricsAxisScore         = assessmentwire.MetricsAxisScore
	MetricsQuality           = assessmentwire.MetricsQuality
	MetricsReworkByOutcome   = assessmentwire.MetricsReworkByOutcome
	MetricsImageVersionUsage = assessmentwire.MetricsImageVersionUsage
	MetricsTaskAgentUsage    = assessmentwire.MetricsTaskAgentUsage
	MetricsWorkflowRef       = assessmentwire.MetricsWorkflowRef
	TaskMetrics              = assessmentwire.TaskMetrics
	MetricsTaskSums          = assessmentwire.MetricsTaskSums
	MetricsTaskAverages      = assessmentwire.MetricsTaskAverages
	MetricsTaskStats         = assessmentwire.MetricsTaskStats
	MetricsSlice             = assessmentwire.MetricsSlice
	MetricsReport            = assessmentwire.MetricsReport
)

func addTokens(t *MetricsTokens, o MetricsTokens) {
	t.Input += o.Input
	t.Output += o.Output
	t.CacheWrite += o.CacheWrite
	t.CacheRead += o.CacheRead
}
