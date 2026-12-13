package tasks

import (
	"fmt"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/internal/modproto"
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
