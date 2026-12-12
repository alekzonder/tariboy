// Package tasks owns the native Tariboy task domain and is shared by customer
// HTTP routes and identity-bound agent tools.
package tasks

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

const (
	StatusOpen         = "open"
	StatusInProgress   = "in_progress"
	StatusWaitCustomer = "wait_customer"
	StatusDone         = "done"
	StatusCancelled    = "cancelled"
)

type Priority string

const (
	PriorityP0 Priority = "P0"
	PriorityP1 Priority = "P1"
	PriorityP2 Priority = "P2"
	PriorityP3 Priority = "P3"
)

func NormalizePriority(priority Priority) (Priority, error) {
	if priority == "" {
		return PriorityP2, nil
	}
	switch priority {
	case PriorityP0, PriorityP1, PriorityP2, PriorityP3:
		return priority, nil
	default:
		return "", newError(http.StatusBadRequest, "invalid_priority", "priority must be P0, P1, P2, or P3")
	}
}

func NormalizePullRequest(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() || (!strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https")) || u.Host == "" || u.User != nil {
		return "", newError(http.StatusBadRequest, "invalid_pull_request", "pull request must be an absolute http or https URL without credentials")
	}
	u.Scheme, u.Host = strings.ToLower(u.Scheme), strings.ToLower(u.Host)
	return u.String(), nil
}

type Actor struct {
	Principal  string
	IsCustomer bool
	// snapshot is the agent projection core.actor attached before any
	// transaction; repository code reads its pure group value only.
	snapshot *AgentSnapshot
}

// DefaultCustomerLogin is the customer principal every daemon uses unless an
// operator overrides it. It is deliberately not derived from $USER: the same
// customer name on every server keeps tasks, mentions and the customer channel
// interchangeable across hosts.
const DefaultCustomerLogin = "customer"

func CustomerActor(login string) Actor {
	return Actor{Principal: userPrincipal(login), IsCustomer: true}
}

func AgentActor(name string) Actor {
	return Actor{Principal: agentPrincipal(name)}
}

func userPrincipal(login string) string {
	login = strings.TrimSpace(login)
	if strings.HasPrefix(login, "user:") {
		return login
	}
	return "user:" + login
}

func agentPrincipal(name string) string {
	name = strings.TrimSpace(name)
	if name == "" || strings.HasPrefix(name, "agent:") {
		return name
	}
	return "agent:" + name
}

type Error struct {
	Status int
	Code   string
	Msg    string
	Data   map[string]any
}

func (e *Error) Error() string {
	if e.Msg != "" {
		return e.Msg
	}
	return e.Code
}

// PublicError returns the fields the daemon publishes in its error envelope.
func (e *Error) PublicError() (int, string, string, map[string]any) {
	return e.Status, e.Code, e.Msg, e.Data
}

func newError(status int, code, msg string) *Error {
	return &Error{Status: status, Code: code, Msg: msg}
}

// notFound is the 404 for a resource the request addresses. A resource the
// request only references (an unpublished image) is a 409 via newError.
func notFound(code, msg string) *Error {
	return newError(http.StatusNotFound, code, msg)
}

// WithData sets the structured details the HTTP layer returns with the error.
func (e *Error) WithData(data map[string]any) *Error {
	e.Data = data
	return e
}

func ErrorCode(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func ErrorStatus(err error) int {
	var e *Error
	if errors.As(err, &e) && e.Status != 0 {
		return e.Status
	}
	return http.StatusInternalServerError
}

type Queue struct {
	Prefix           string   `json:"prefix"`
	Name             string   `json:"name"`
	Description      string   `json:"description"`
	Owners           []string `json:"owners"`
	ResponsibleAgent string   `json:"responsible_agent"`
	Revision         int64    `json:"revision"`
	CreatedAt        string   `json:"created_at"`
	UpdatedAt        string   `json:"updated_at"`
}

type Task struct {
	ID                int64    `json:"-"`
	Key               string   `json:"key"`
	Queue             string   `json:"queue"`
	ParentKey         string   `json:"parent_key"`
	Position          int64    `json:"position"`
	Priority          Priority `json:"priority"`
	Title             string   `json:"title"`
	Description       string   `json:"description"`
	Status            string   `json:"status" jsonschema:"description=The flexible status\\, or the workflow status for a workflow task"`
	PullRequest       string   `json:"pull_request"`
	Author            string   `json:"author"`
	Customer          string   `json:"customer"`
	Group             string   `json:"group"`
	Assignee          string   `json:"assignee"`
	ManualBlockReason string   `json:"manual_block_reason"`
	Blocked           bool     `json:"blocked"`
	BudgetUSD         float64  `json:"budget_usd" jsonschema:"description=The AI spending limit in USD for the task and its subtree; 0 means no limit"`
	Revision          int64    `json:"revision"`
	CreatedAt         string   `json:"created_at"`
	StartedAt         string   `json:"started_at"`
	UpdatedAt         string   `json:"updated_at"`
	CompletedAt       string   `json:"completed_at"`
	Access            string   `json:"access,omitempty"`
	// Workflow fields. A task with WorkflowDigest set follows a published workflow image;
	// Status keeps holding the stored category for every task, and MarshalJSON reports the
	// workflow status as "status" for a task that has one.
	WorkflowDigest       string `json:"workflow_digest,omitempty"`
	WorkflowName         string `json:"workflow_name,omitempty"`
	WorkflowVersion      string `json:"workflow_version,omitempty"`
	WorkflowStatus       string `json:"-"`
	WorkflowPausedReason string `json:"workflow_paused_reason,omitempty"`
	// Category and WaitingOn are not stored: scanTask derives them.
	Category  string `json:"category"`
	WaitingOn string `json:"waiting_on,omitempty"`
	// WorkflowAttention and WorkflowStep summarize an open workflow task for a
	// list row: what needs a person, and where the task is in its workflow.
	// Both are derived by scanTask and absent on a flexible or closed task.
	WorkflowAttention *WorkflowAttention `json:"workflow_attention,omitempty"`
	WorkflowStep      *WorkflowStep      `json:"workflow_step,omitempty"`
	// WorkflowInitial marks an open workflow task that is in its workflow's
	// initial status; scanTask derives it with WorkflowStep.
	WorkflowInitial bool `json:"workflow_initial,omitempty" jsonschema:"description=True when an open workflow task is in its workflow's initial status"`
	// WorkflowOutcomes lists the outcomes of the current status when the
	// customer owns it and the task is open; scanTask derives it with
	// WorkflowStep.
	WorkflowOutcomes []WorkflowOutcomeRef `json:"workflow_outcomes,omitempty" jsonschema:"description=The outcomes of the current status when the customer owns it and the task is open"`
	// Filed marks a task that was just created as a report into a queue its author does not
	// own: unassigned, ungrouped, and no longer visible to that author. Set only on the
	// create response, so the caller can say so instead of leaving the agent to discover it
	// as a not_found on its own key.
	Filed bool `json:"filed,omitempty"`
	// workflowOwnerPool is the pool the open visit recorded in place of the
	// customer of a customer status; taskStatus reads it.
	workflowOwnerPool string
}

const (
	WaitingOnCustomer = "customer"
	WaitingOnScript   = "script"
	WaitingOnPause    = "pause"
)

// plainTask has Task's fields but not its JSON methods, so MarshalJSON and
// UnmarshalJSON can reuse the default encoding without recursing.
type plainTask Task

// MarshalJSON reports the workflow status as "status" and the stored status as
// "category" for a task with a workflow; for a flexible task both are the stored
// status.
func (t Task) MarshalJSON() ([]byte, error) {
	status := t.Status
	if t.WorkflowDigest != "" {
		status = t.WorkflowStatus
	}
	return json.Marshal(struct {
		plainTask
		Status   string `json:"status"`
		Category string `json:"category"`
	}{plainTask: plainTask(t), Status: status, Category: t.Status})
}

// UnmarshalJSON reverses MarshalJSON. Whether the payload is a workflow task
// is decided from the payload alone: the receiver's workflow fields are cleared
// first, so decoding into a reused Task never inherits the previous value's
// workflow. A payload with neither "status" nor "category" leaves Status as it
// was.
func (t *Task) UnmarshalJSON(data []byte) error {
	next := *t
	next.WorkflowDigest, next.WorkflowName, next.WorkflowVersion = "", "", ""
	next.WorkflowStatus, next.WorkflowPausedReason, next.WaitingOn = "", "", ""
	next.WorkflowAttention, next.WorkflowStep, next.WorkflowInitial = nil, nil, false
	next.WorkflowOutcomes = nil
	aux := struct {
		*plainTask
		Status   *string `json:"status"`
		Category *string `json:"category"`
	}{plainTask: (*plainTask)(&next)}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	switch {
	case next.WorkflowDigest != "":
		// A workflow payload carries both fields; an absent one is empty, never
		// the receiver's previous value.
		next.Status, next.Category = "", ""
		if aux.Status != nil {
			next.WorkflowStatus = *aux.Status
		}
		if aux.Category != nil {
			next.Status = *aux.Category
		}
	case aux.Status != nil:
		next.Status = *aux.Status
	case aux.Category != nil:
		next.Status = *aux.Category
	}
	if aux.Category != nil {
		next.Category = *aux.Category
	} else if aux.Status != nil && next.WorkflowDigest == "" {
		next.Category = next.Status
	}
	*t = next
	return nil
}

type Comment struct {
	ID        int64  `json:"id"`
	TaskKey   string `json:"task_key"`
	Author    string `json:"author"`
	Body      string `json:"body"`
	Revision  int64  `json:"revision"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

type WaitingFor struct {
	ID                  int64  `json:"id"`
	TaskKey             string `json:"task_key"`
	ExpectedPrincipal   string `json:"expected_principal"`
	RequestingPrincipal string `json:"requesting_principal"`
	RequestingCommentID int64  `json:"requesting_comment_id"`
	RequestedAt         string `json:"requested_at"`
	ResolvingCommentID  int64  `json:"resolving_comment_id,omitempty"`
	ResolvedAt          string `json:"resolved_at,omitempty"`
}

type Relation struct {
	ID           int64  `json:"id"`
	SourceKey    string `json:"source_key"`
	SourceTitle  string `json:"source_title"`
	SourceStatus string `json:"source_status"`
	TargetKey    string `json:"target_key"`
	TargetTitle  string `json:"target_title"`
	TargetStatus string `json:"target_status"`
	Type         string `json:"type"`
	CreatedBy    string `json:"created_by"`
	CreatedAt    string `json:"created_at"`
}

type Event struct {
	Sequence     int64          `json:"sequence"`
	EventID      string         `json:"event_id"`
	TaskKey      string         `json:"task_key,omitempty"`
	Queue        string         `json:"queue"`
	Kind         string         `json:"kind"`
	Actor        string         `json:"actor"`
	TaskRevision int64          `json:"task_revision"`
	Payload      map[string]any `json:"payload"`
	CreatedAt    string         `json:"created_at"`
}

type TaskDetail struct {
	Task     Task      `json:"task"`
	Comments []Comment `json:"comments"`
	// Descendants and ActiveDescendants count the whole subtree, not just direct children.
	// A root cannot be completed while ActiveDescendants > 0, so showing both is what lets
	// the reader notice a tree that keeps growing instead of closing.
	Descendants       int          `json:"descendants"`
	ActiveDescendants int          `json:"active_descendants"`
	WaitingFor        []WaitingFor `json:"waiting_for"`
	Relations         []Relation   `json:"relations"`
	// Parent is the parent the reader can see; nil for a root or a hidden parent.
	Parent *TaskParent `json:"parent,omitempty"`
	// Children are the direct children the reader can see, of every category
	// and queue, in tree order. HiddenChildren counts the direct children the
	// reader cannot see.
	Children       []Task `json:"children"`
	HiddenChildren int    `json:"hidden_children"`
	// HolderReadOnly is true when the reader sees the task only through its
	// workflow holder row, as a former holder; it is never marshalled.
	HolderReadOnly bool `json:"-"`
}

// TaskParent names a task's parent in TaskDetail.
type TaskParent struct {
	Key    string `json:"key"`
	Title  string `json:"title"`
	Queue  string `json:"queue"`
	Access string `json:"access"`
}

type CreateQueueInput struct {
	Prefix           string   `json:"prefix"`
	Name             string   `json:"name"`
	Description      string   `json:"description"`
	Owners           []string `json:"owners"`
	ResponsibleAgent string   `json:"responsible_agent"`
}

type UpdateQueueInput struct {
	Name             *string   `json:"name"`
	Description      *string   `json:"description"`
	Owners           *[]string `json:"owners"`
	ResponsibleAgent *string   `json:"responsible_agent"`
	Revision         int64     `json:"revision"`
}

type CreateTaskInput struct {
	Queue          string   `json:"queue"`
	ParentKey      string   `json:"parent_key"`
	Title          string   `json:"title"`
	Description    string   `json:"description"`
	PullRequest    string   `json:"pull_request"`
	Assignee       string   `json:"assignee"`
	Group          string   `json:"group"`
	Priority       Priority `json:"priority"`
	IdempotencyKey string   `json:"idempotency_key"`
}

type ListFilter struct {
	Queue  string
	Status string
	// Statuses match the status a task shows: its workflow status, or the stored
	// status of a flexible task. A category value still finds workflow tasks in it.
	Statuses   []string
	Categories []string
	Priorities []Priority
	StatusView string
	Assignee   string
	Author     string
	Customer   string
	Group      string
	Text       string
	WaitingFor string
	ScopeAgent string
	// ParentKey selects direct children and SubtreeKey every descendant, both
	// inside the actor's visible tasks.
	ParentKey  string
	SubtreeKey string
	// Sort is tree (the default), updated, created, or priority.
	Sort     string
	Blocked  *bool
	Limit    int
	AfterKey string
}

type TaskPage struct {
	Tasks      []Task `json:"tasks"`
	NextCursor string `json:"next_cursor,omitempty"`
	Sequence   int64  `json:"sequence"`
}

type MoveInput struct {
	ParentKey string `json:"parent_key"`
	BeforeKey string `json:"before_key"`
	Revision  int64  `json:"revision"`
}

type ReadyFilter struct {
	Queue string `json:"queue"`
	Limit int    `json:"limit"`
}

type UpdateTaskInput struct {
	Title             *string   `json:"title"`
	Description       *string   `json:"description"`
	Status            *string   `json:"status"`
	PullRequest       *string   `json:"pull_request"`
	Assignee          *string   `json:"assignee"`
	ManualBlockReason *string   `json:"manual_block_reason"`
	Priority          *Priority `json:"priority"`
	BudgetUSD         *float64  `json:"budget_usd"`
	Revision          int64     `json:"revision"`
}

type CompleteInput struct {
	Revision       int64 `json:"revision"`
	CompleteAnyway bool  `json:"complete_anyway"`
}

type RelationInput struct {
	TargetKey      string `json:"target_key"`
	Type           string `json:"type"`
	Revision       int64  `json:"revision"`
	IdempotencyKey string `json:"idempotency_key"`
}

type DeleteRelationInput struct {
	RelationID     int64  `json:"relation_id"`
	Revision       int64  `json:"revision"`
	IdempotencyKey string `json:"idempotency_key"`
}

type AddCommentInput struct {
	Body           string `json:"body"`
	IdempotencyKey string `json:"idempotency_key"`
	// askPrincipal is the principal an explicit question asks. It must exist;
	// the comment then waits on it whatever its body mentions.
	askPrincipal string
}

type CommentResult struct {
	Comment       Comment      `json:"comment"`
	CreatedWaits  []WaitingFor `json:"created_waits"`
	ResolvedWaits []WaitingFor `json:"resolved_waits"`
}

type PrincipalInfo struct {
	Customer string   `json:"customer"`
	Agents   []string `json:"agents"`
	Groups   []string `json:"groups"`
}

func normalizeAssignee(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || strings.Contains(value, ":") {
		return value
	}
	return agentPrincipal(value)
}

// validateActor is the pure identity check: it loads nothing. The
// customer-only require helpers authorize with it alone; agent-facing
// operations go through core.actor, which validates and then snapshots.
func validateActor(actor Actor) error {
	if strings.TrimSpace(actor.Principal) == "" {
		return newError(http.StatusForbidden, "forbidden", "actor identity is required")
	}
	return nil
}

func taskNotFound(key string) *Error {
	return notFound("not_found", fmt.Sprintf("task %q not found", key))
}
