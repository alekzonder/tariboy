package assessment

import "github.com/alekzonder/tariboy/internal/modules/assessments/assessmentwire"

const (
	AxisImageProcess     = assessmentwire.AxisImageProcess
	AxisRole             = assessmentwire.AxisRole
	AxisTaskFit          = assessmentwire.AxisTaskFit
	VerdictScored        = assessmentwire.VerdictScored
	VerdictNotApplicable = assessmentwire.VerdictNotApplicable
	EvidenceTranscript   = assessmentwire.EvidenceTranscript
	EvidenceTaskEvent    = assessmentwire.EvidenceTaskEvent
	EvidenceScriptRun    = assessmentwire.EvidenceScriptRun
)

// Axes lists the three axes in their display order.
var Axes = []string{AxisImageProcess, AxisRole, AxisTaskFit}

type (
	AssessmentAxis       = assessmentwire.AssessmentAxis
	AssessmentEvidence   = assessmentwire.AssessmentEvidence
	AssessmentViolation  = assessmentwire.AssessmentViolation
	AssessmentRecord     = assessmentwire.AssessmentRecord
	AssessmentSummary    = assessmentwire.AssessmentSummary
	Assessment           = assessmentwire.Assessment
	AssessmentList       = assessmentwire.AssessmentList
	AssessmentShowResult = assessmentwire.AssessmentShowResult
)

// AssessmentInput is the body of a write. The assessor and the snapshots
// are not part of it: the module takes them from the socket identity and the
// iteration and task snapshots.
type AssessmentInput struct {
	RubricVersion string                `json:"rubric_version"`
	IterationID   string                `json:"iteration_id"`
	TaskKey       string                `json:"task_key"`
	Summary       string                `json:"summary"`
	Axes          []AssessmentAxis      `json:"axes"`
	Violations    []AssessmentViolation `json:"violations"`
}

// AssessmentFilter selects the assessments of List. Empty fields match
// everything; Limit defaults to 100 and is at most 1000. Without History,
// List takes only the latest assessment of each iteration and task
// (IsLatest) and then applies the other fields.
type AssessmentFilter struct {
	Iteration    string
	Task         string
	Agent        string
	Assessor     string
	Image        string
	ImageVersion string
	Limit        int
	History      bool
}
