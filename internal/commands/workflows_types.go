package commands

import (
	"encoding/json"

	"github.com/alekzonder/tariboy/internal/schedule"
	"github.com/alekzonder/tariboy/internal/workflowfile"
	"github.com/alekzonder/tariboy/internal/workflowimage"
)

// Response types of the workflow image and schedule.ls commands.
// Each command declares its type with registry.WithResult, which derives the
// OpenAPI result schema from it. The workflow manifest types mirror the
// workflowimage and workflowfile types field for field, so their components
// carry a WorkflowImage prefix instead of generic names such as Status.

// WorkflowImageValidationError is one problem workflow.validate found in a source.
type WorkflowImageValidationError struct {
	Code    string `json:"code"`
	Path    string `json:"path"`
	Message string `json:"message"`
}

// WorkflowImageValidation is the workflow.validate result: the source's name,
// version, pools and files, and every error a build would refuse.
type WorkflowImageValidation struct {
	Valid   bool                           `json:"valid"`
	Name    string                         `json:"name"`
	Version string                         `json:"version"`
	Pools   []string                       `json:"pools"`
	Files   []string                       `json:"files"`
	Errors  []WorkflowImageValidationError `json:"errors"`
}

// WorkflowImageBuildResult is the workflow.build result; Created is false when
// the same content was already published.
type WorkflowImageBuildResult struct {
	Name    string   `json:"name"`
	Version string   `json:"version"`
	Digest  string   `json:"digest"`
	Tags    []string `json:"tags"`
	Created bool     `json:"created"`
}

// WorkflowImageListing is one tag of a built workflow image in workflow.ls.
type WorkflowImageListing struct {
	Name    string `json:"name"`
	Tag     string `json:"tag"`
	Version string `json:"version"`
	Digest  string `json:"digest"`
	BuiltAt string `json:"built_at"`
}

// WorkflowImageList is the workflow.ls result.
type WorkflowImageList struct {
	Workflows []WorkflowImageListing `json:"workflows"`
	Count     int                    `json:"count"`
}

// WorkflowImageRemoveResult is the workflow.rm result; ContentRemoved is true when
// the removed tag was the content's last one.
type WorkflowImageRemoveResult struct {
	Name           string `json:"name"`
	Tag            string `json:"tag"`
	Removed        bool   `json:"removed"`
	ContentRemoved bool   `json:"content_removed"`
}

// WorkflowImageFile is one stored file of a workflow image.
type WorkflowImageFile struct {
	Path       string `json:"path"`
	SHA256     string `json:"sha256"`
	Executable bool   `json:"executable"`
	Size       int64  `json:"size"`
}

// WorkflowImageLimits are the idle, rejection, failure and availability limits of
// a workflow or one of its statuses.
type WorkflowImageLimits struct {
	IdleIterations   *int   `json:"idle_iterations,omitempty"`
	RejectedRequests *int   `json:"rejected_requests,omitempty"`
	ScriptFailures   *int   `json:"script_failures,omitempty"`
	UnavailableGrace string `json:"unavailable_grace,omitempty"`
}

// WorkflowImageArtifact is a named artifact a workflow's tasks record.
type WorkflowImageArtifact struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// WorkflowImageSource is a script that creates tasks on an interval.
type WorkflowImageSource struct {
	Name        string `json:"name"`
	Script      string `json:"script"`
	Every       string `json:"every"`
	Timeout     string `json:"timeout,omitempty"`
	Description string `json:"description,omitempty"`
}

// WorkflowImageOwner owns a status: a pool, the customer, a script, or nobody
// (empty kind).
type WorkflowImageOwner struct {
	Kind string `json:"kind"`
	Pool string `json:"pool,omitempty"`
}

// WorkflowImageWatch is the script that drives a script-owned status.
type WorkflowImageWatch struct {
	Script      string `json:"script"`
	Every       string `json:"every"`
	Timeout     string `json:"timeout,omitempty"`
	Description string `json:"description,omitempty"`
}

// WorkflowImageCheck is a script a transition runs before it is taken.
type WorkflowImageCheck struct {
	Script      string `json:"script"`
	RunAs       string `json:"run_as,omitempty"`
	Timeout     string `json:"timeout,omitempty"`
	Description string `json:"description,omitempty"`
}

// WorkflowImageTransition leads from a status to another on an outcome.
type WorkflowImageTransition struct {
	On       string               `json:"on"`
	To       string               `json:"to"`
	Requires []string             `json:"requires,omitempty"`
	Checks   []WorkflowImageCheck `json:"checks,omitempty"`
}

// WorkflowImageStatus is one status of a workflow definition.
type WorkflowImageStatus struct {
	ID           string                    `json:"id"`
	Owner        WorkflowImageOwner        `json:"owner"`
	Instructions string                    `json:"instructions,omitempty"`
	Watch        *WorkflowImageWatch       `json:"watch,omitempty"`
	Transitions  []WorkflowImageTransition `json:"transitions,omitempty"`
	Limits       *WorkflowImageLimits      `json:"limits,omitempty"`
	StickyHolder *bool                     `json:"sticky_holder,omitempty" jsonschema:"description=Overrides the workflow sticky_holder for this pool status"`
	Terminal     bool                      `json:"terminal,omitempty"`
	Cancelled    bool                      `json:"cancelled,omitempty"`
}

// WorkflowImageDefinition is the parsed Workflowfile.yaml of a workflow image.
type WorkflowImageDefinition struct {
	SchemaVersion   int                     `json:"schema_version"`
	Name            string                  `json:"name"`
	WorkflowVersion string                  `json:"workflow_version"`
	InitialStatus   string                  `json:"initial_status"`
	RequiresSecrets []string                `json:"requires_secrets,omitempty"`
	Env             map[string]string       `json:"env,omitempty"`
	Limits          *WorkflowImageLimits    `json:"limits,omitempty"`
	WatchSpacing    string                  `json:"watch_spacing,omitempty"`
	StickyHolder    bool                    `json:"sticky_holder,omitempty" jsonschema:"description=The previous holder of a pool gets the task back however busy it is; a status may override it"`
	Artifacts       []WorkflowImageArtifact `json:"artifacts,omitempty"`
	Sources         []WorkflowImageSource   `json:"sources,omitempty"`
	Statuses        []WorkflowImageStatus   `json:"statuses"`
}

// WorkflowImageManifest is a built workflow image (workflow.inspect).
type WorkflowImageManifest struct {
	SchemaVersion int                     `json:"schema_version"`
	Name          string                  `json:"name"`
	Version       string                  `json:"version"`
	Digest        string                  `json:"digest"`
	BuiltAt       string                  `json:"built_at"`
	Definition    WorkflowImageDefinition `json:"definition"`
	Files         []WorkflowImageFile     `json:"files"`
	Role          *ManifestRole           `json:"role,omitempty"`
}

// workflowManifestFrom copies m through its JSON encoding: the mirror types
// carry the same JSON tags, so the encoding is unchanged.
func workflowManifestFrom(m workflowimage.Manifest) (WorkflowImageManifest, error) {
	var view WorkflowImageManifest
	data, err := json.Marshal(m)
	if err == nil {
		err = json.Unmarshal(data, &view)
	}
	return view, err
}

func workflowValidationErrors(errs []workflowfile.ValidationError) []WorkflowImageValidationError {
	out := make([]WorkflowImageValidationError, 0, len(errs))
	for _, e := range errs {
		out = append(out, WorkflowImageValidationError(e))
	}
	return out
}

// AgentSchedule is one of an agent's schedules in schedule.ls.
type AgentSchedule struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	Spec       string `json:"spec"`
	To         string `json:"to"`
	NextFireAt string `json:"next_fire_at"`
	Enabled    bool   `json:"enabled"`
}

// AgentScheduleList is the schedule.ls result.
type AgentScheduleList struct {
	Schedules []AgentSchedule `json:"schedules"`
	Count     int             `json:"count"`
}

func agentScheduleFrom(s schedule.Schedule) AgentSchedule {
	return AgentSchedule{ID: s.ID, Kind: s.Kind, Spec: s.Spec, To: s.Recipient, NextFireAt: s.NextFireAt, Enabled: s.Enabled}
}
