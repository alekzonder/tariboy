package tasks

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/alekzonder/tariboy/internal/modules/tasks/taskwire"
)

// agentRun runs a decoded request of the agent tools socket.
type agentRun func(context.Context, *TaskService, Actor, any) (any, error)

func onAgent[T any](run func(*TaskService, context.Context, Actor, *T) (any, error)) agentRun {
	return func(ctx context.Context, s *TaskService, actor Actor, request any) (any, error) {
		input, ok := request.(*T)
		if !ok || input == nil {
			return nil, fmt.Errorf("unexpected task request type %T, expected %T", request, input)
		}
		return run(s, ctx, actor, input)
	}
}

var agentActions = map[string]agentRun{
	"list":             onAgent((*TaskService).agentList),
	"mine":             onAgent((*TaskService).agentList),
	"ready":            onAgent((*TaskService).agentReady),
	"show":             onAgent((*TaskService).agentShow),
	"create":           onAgent((*TaskService).agentCreate),
	"update":           onAgent((*TaskService).agentUpdate),
	"assign":           onAgent((*TaskService).agentAssign),
	"comment":          onAgent((*TaskService).agentComment),
	"ask":              onAgent((*TaskService).agentAsk),
	"move":             onAgent((*TaskService).agentMove),
	"relate":           onAgent((*TaskService).agentRelate),
	"block":            onAgent((*TaskService).agentBlock),
	"done":             onAgent((*TaskService).agentDone),
	"advance":          onAgent((*TaskService).agentAdvance),
	"artifact_set":     onAgent((*TaskService).agentArtifactSet),
	"artifact_ls":      onAgent((*TaskService).agentArtifactList),
	"artifact_show":    onAgent((*TaskService).agentArtifactShow),
	"workflow_get":     onAgent((*TaskService).agentWorkflowGet),
	"workflow_runs":    onAgent((*TaskService).agentRuns),
	"workflow_run_log": onAgent((*TaskService).agentRunLog),
	"request_get":      onAgent((*TaskService).agentRequestGet),
}

// AgentAction runs one action of the agent tools socket. The body is decoded
// into the action's request from the Specs table; an operator-only or unknown
// action is refused.
func (s *TaskService) AgentAction(ctx context.Context, actor Actor, action string, body map[string]any) (any, error) {
	if actor.IsCustomer || !strings.HasPrefix(actor.Principal, "agent:") {
		return nil, newError(http.StatusForbidden, "forbidden", "agent identity required")
	}
	spec, ok := taskwire.SpecFor(action)
	run := agentActions[action]
	if !ok || spec.OperatorOnly || run == nil {
		return nil, newError(http.StatusBadRequest, "invalid_action",
			fmt.Sprintf("unknown task action %q", action))
	}
	// Decode reads a malformed max_bytes as absent; the socket refuses it, as
	// the HTTP route does.
	if action == "workflow_run_log" {
		if _, err := ParseMaxBytes(body["max_bytes"]); err != nil {
			return nil, err
		}
	}
	request := spec.New()
	taskwire.Decode(body, request)
	return run(ctx, s, actor, request)
}

func (s *TaskService) agentList(ctx context.Context, actor Actor, in *taskwire.ListRequest) (any, error) {
	// An agent lists only what it sees itself, so scope_agent is never read.
	filter := ListFilterFromRequest(in)
	filter.Author, filter.Customer, filter.ScopeAgent = in.ByAuthor, in.ByCustomer, ""
	if filter.WaitingFor == "me" {
		filter.WaitingFor = actor.Principal
	}
	return s.ListTasks(ctx, actor, filter)
}

func (s *TaskService) agentReady(ctx context.Context, actor Actor, in *taskwire.ReadyRequest) (any, error) {
	filter := ReadyFilter{Queue: in.Queue, Limit: in.Limit}
	if in.Claim {
		return s.ClaimReady(ctx, actor, filter, in.IdempotencyKey)
	}
	return s.Ready(ctx, actor, filter)
}

func (s *TaskService) agentShow(ctx context.Context, actor Actor, in *taskwire.KeyRequest) (any, error) {
	return s.GetTask(ctx, actor, in.Key)
}

func (s *TaskService) agentCreate(ctx context.Context, actor Actor, in *taskwire.CreateRequest) (any, error) {
	return s.CreateTask(ctx, actor, CreateInputFromRequest(in))
}

func (s *TaskService) agentUpdate(ctx context.Context, actor Actor, in *taskwire.UpdateRequest) (any, error) {
	revision, err := s.actionRevision(ctx, actor, in.Key, in.Revision)
	if err != nil {
		return nil, err
	}
	update := UpdateInputFromRequest(in)
	update.Revision = revision
	return s.UpdateTask(ctx, actor, in.Key, update)
}

func (s *TaskService) agentAssign(ctx context.Context, actor Actor, in *taskwire.AssignRequest) (any, error) {
	revision, err := s.actionRevision(ctx, actor, in.Key, in.Revision)
	if err != nil {
		return nil, err
	}
	return s.UpdateTask(ctx, actor, in.Key, UpdateTaskInput{Assignee: &in.Assignee, Revision: revision})
}

func (s *TaskService) agentComment(ctx context.Context, actor Actor, in *taskwire.CommentRequest) (any, error) {
	return s.AddComment(ctx, actor, in.Key, CommentInputFromRequest(in))
}

// agentAsk posts the question as a comment that mentions the asked principal;
// a bare name is an agent.
func (s *TaskService) agentAsk(ctx context.Context, actor Actor, in *taskwire.AskRequest) (any, error) {
	principal := in.Principal
	if principal != "" && !strings.Contains(principal, ":") {
		principal = agentPrincipal(principal)
	}
	if principal == "" {
		return nil, newError(http.StatusBadRequest, "missing_principal", "question principal is required")
	}
	return s.AddComment(ctx, actor, in.Key, AddCommentInput{
		Body: "@" + principal + "\n\n" + in.Body, IdempotencyKey: in.IdempotencyKey,
		askPrincipal: principal,
	})
}

func (s *TaskService) agentMove(ctx context.Context, actor Actor, in *taskwire.MoveRequest) (any, error) {
	revision, err := s.actionRevision(ctx, actor, in.Key, in.Revision)
	if err != nil {
		return nil, err
	}
	move := MoveInputFromRequest(in)
	move.Revision = revision
	return s.MoveTask(ctx, actor, in.Key, move)
}

func (s *TaskService) agentBlock(ctx context.Context, actor Actor, in *taskwire.BlockRequest) (any, error) {
	revision, err := s.actionRevision(ctx, actor, in.BlockerKey, in.Revision)
	if err != nil {
		return nil, err
	}
	return s.AddRelation(ctx, actor, in.BlockerKey, RelationInput{
		TargetKey: in.Key, Type: "blocks", Revision: revision, IdempotencyKey: in.IdempotencyKey,
	})
}

func (s *TaskService) agentRelate(ctx context.Context, actor Actor, in *taskwire.RelateRequest) (any, error) {
	revision, err := s.actionRevision(ctx, actor, in.Key, in.Revision)
	if err != nil {
		return nil, err
	}
	relation := RelateInputFromRequest(in)
	relation.Type, relation.Revision = "related", revision
	return s.AddRelation(ctx, actor, in.Key, relation)
}

func (s *TaskService) agentDone(ctx context.Context, actor Actor, in *taskwire.DoneRequest) (any, error) {
	revision, err := s.actionRevision(ctx, actor, in.Key, in.Revision)
	if err != nil {
		return nil, err
	}
	complete := DoneInputFromRequest(in)
	complete.Revision = revision
	return s.CompleteTask(ctx, actor, in.Key, complete)
}

func (s *TaskService) agentAdvance(ctx context.Context, actor Actor, in *taskwire.AdvanceRequest) (any, error) {
	return s.engine.Advance(ctx, actor, in.Key, AdvanceInputFromRequest(in))
}

func (s *TaskService) agentArtifactSet(ctx context.Context, actor Actor, in *taskwire.ArtifactSetRequest) (any, error) {
	return s.engine.SetArtifact(ctx, actor, in.Key, in.Name, in.Text())
}

func (s *TaskService) agentArtifactList(ctx context.Context, actor Actor, in *taskwire.KeyRequest) (any, error) {
	artifacts, err := s.engine.ListArtifacts(ctx, actor, in.Key)
	return map[string]any{"artifacts": artifacts, "count": len(artifacts)}, err
}

func (s *TaskService) agentArtifactShow(ctx context.Context, actor Actor, in *taskwire.ArtifactRequest) (any, error) {
	artifact, history, err := s.engine.GetArtifact(ctx, actor, in.Key, in.Name)
	return map[string]any{"artifact": artifact, "history": history}, err
}

func (s *TaskService) agentWorkflowGet(ctx context.Context, actor Actor, in *taskwire.KeyRequest) (any, error) {
	return s.engine.GetWorkflow(ctx, actor, in.Key)
}

func (s *TaskService) agentRequestGet(ctx context.Context, actor Actor, in *taskwire.RequestRef) (any, error) {
	if err := positiveID(in.ID); err != nil {
		return nil, err
	}
	return s.engine.GetTransitionRequest(ctx, actor, in.Key, in.ID)
}

func (s *TaskService) agentRuns(ctx context.Context, actor Actor, in *taskwire.KeyRequest) (any, error) {
	runs, err := s.runs.ListScriptRuns(ctx, actor, in.Key)
	return map[string]any{"runs": runs, "count": len(runs)}, err
}

func (s *TaskService) agentRunLog(ctx context.Context, actor Actor, in *taskwire.RunLogRequest) (any, error) {
	if err := positiveID(in.ID); err != nil {
		return nil, err
	}
	maxBytes, err := ParseMaxBytes(in.MaxBytes)
	if err != nil {
		return nil, err
	}
	text, truncated, err := s.runs.ScriptRunLog(ctx, actor, in.Key, in.ID, maxBytes)
	return map[string]any{"run_id": in.ID, "text": text, "truncated": truncated}, err
}

// positiveID refuses a request or run id that is not a positive number.
func positiveID(id int64) error {
	if id <= 0 {
		return newError(http.StatusBadRequest, "invalid_id", "a positive numeric id is required")
	}
	return nil
}

// actionRevision is the given revision, or the task's current one.
func (s *TaskService) actionRevision(ctx context.Context, actor Actor, key string, revision int64) (int64, error) {
	if revision > 0 {
		return revision, nil
	}
	detail, err := s.GetTask(ctx, actor, key)
	return detail.Task.Revision, err
}
