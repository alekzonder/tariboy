package tasks

import "github.com/alekzonder/tariboy/internal/modules/tasks/taskwire"

func ListFilterFromRequest(r *taskwire.ListRequest) ListFilter {
	filter := ListFilter{
		Queue: r.Queue, Statuses: r.Status, Categories: r.Category, StatusView: r.View,
		Assignee: r.Assignee, Author: r.Author, Customer: r.Customer, Group: r.Group,
		Text: r.Text, WaitingFor: r.WaitingFor, ScopeAgent: r.ScopeAgent,
		ParentKey: r.Parent, SubtreeKey: r.Subtree, Sort: r.Sort, Blocked: r.Blocked,
		Limit: r.Limit, AfterKey: r.After,
	}
	for _, priority := range r.Priority {
		filter.Priorities = append(filter.Priorities, Priority(priority))
	}
	return filter
}

func CreateInputFromRequest(r *taskwire.CreateRequest) CreateTaskInput {
	return CreateTaskInput{
		Queue: r.Queue, ParentKey: r.ParentKey, Title: r.Title, Description: r.Description,
		PullRequest: r.PullRequest, Assignee: r.Assignee, Group: r.Group,
		Priority: Priority(r.Priority), IdempotencyKey: r.IdempotencyKey,
	}
}

func UpdateInputFromRequest(r *taskwire.UpdateRequest) UpdateTaskInput {
	return UpdateTaskInput{
		Title: r.Title, Description: r.Description, Status: r.Status, PullRequest: r.PullRequest,
		Assignee: r.Assignee, ManualBlockReason: r.ManualBlockReason,
		Priority: (*Priority)(r.Priority), BudgetUSD: r.BudgetUSD, Revision: r.Revision,
	}
}

func CommentInputFromRequest(r *taskwire.CommentRequest) AddCommentInput {
	return AddCommentInput{Body: r.Body, IdempotencyKey: r.IdempotencyKey}
}

func MoveInputFromRequest(r *taskwire.MoveRequest) MoveInput {
	in := MoveInput{BeforeKey: r.BeforeKey, Revision: r.Revision}
	if r.ParentKey != nil {
		in.ParentKey = *r.ParentKey
	}
	return in
}

func RelateInputFromRequest(r *taskwire.RelateRequest) RelationInput {
	return RelationInput{TargetKey: r.TargetKey, Type: r.Type, Revision: r.Revision, IdempotencyKey: r.IdempotencyKey}
}

func DoneInputFromRequest(r *taskwire.DoneRequest) CompleteInput {
	return CompleteInput{Revision: r.Revision, CompleteAnyway: r.CompleteAnyway}
}

func AdvanceInputFromRequest(r *taskwire.AdvanceRequest) AdvanceInput {
	return AdvanceInput{Outcome: r.Outcome, Message: r.Message, From: r.From}
}

func RequeueInputFromRequest(r *taskwire.RequeueRequest) RequeueInput {
	return RequeueInput{Queue: r.Queue, Revision: r.Revision}
}
