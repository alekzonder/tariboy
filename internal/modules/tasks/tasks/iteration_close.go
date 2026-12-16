package tasks

import (
	"fmt"
	"slices"
	"strings"
	"time"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// IterationClose builds the same bounded request for the inline close and
// every retry. Only the original event sequence identifies its recipient,
// even when the projection could not be read. An empty request is a no-op.
func IterationClose(end IterationEnd) (modproto.MailCloseRequest, error) {
	agent, key := strings.TrimSpace(end.Agent), strings.TrimSpace(end.GoalTaskKey)
	if agent == "" || key == "" || end.FinishedAt.IsZero() {
		return modproto.MailCloseRequest{}, nil
	}
	if end.SourceSeq <= 0 {
		return modproto.MailCloseRequest{}, fmt.Errorf("iteration %s has no positive event sequence", end.IterationID)
	}
	kinds := staleNoticeKinds
	if end.HarnessError {
		kinds = []string{"task.goal"}
	}
	return modproto.MailCloseRequest{
		Kinds:         kinds,
		To:            "agent:" + agent,
		Data:          map[string]string{"task_key": key},
		CreatedBefore: end.FinishedAt.UTC().Format(time.RFC3339Nano),
		Note:          "iteration-end:" + end.IterationID,
		IfRecipient:   &modproto.RecipientCondition{SourceSeq: end.SourceSeq},
	}, nil
}

// IsLegacyIterationClose identifies the two requests produced at iteration
// end before the outbox carried a source sequence.
func IsLegacyIterationClose(req modproto.MailCloseRequest) bool {
	return req.IfRecipient == nil && iterationCloseShape(req)
}

func iterationCloseShape(req modproto.MailCloseRequest) bool {
	name, agent := strings.CutPrefix(req.To, "agent:")
	id, iteration := strings.CutPrefix(req.Note, "iteration-end:")
	if req.IDs != nil || req.Author != nil ||
		!agent || !modproto.ValidAgentName(name) || !iteration || strings.TrimSpace(id) == "" {
		return false
	}
	key := req.Data["task_key"]
	if len(req.Data) != 1 || key == "" || key != strings.TrimSpace(key) ||
		(!slices.Equal(req.Kinds, staleNoticeKinds) && !slices.Equal(req.Kinds, []string{"task.goal"})) {
		return false
	}
	at, err := time.Parse(time.RFC3339Nano, req.CreatedBefore)
	return err == nil && !at.IsZero() && at.UTC().Format(time.RFC3339Nano) == req.CreatedBefore
}
