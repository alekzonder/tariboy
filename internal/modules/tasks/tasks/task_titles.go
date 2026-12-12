package tasks

import (
	"context"
	"fmt"
	"net/http"

	"github.com/alekzonder/tariboy/internal/taskproto"
)

// TaskTitles looks up each key as the requesting agent.
func (s *Service) TaskTitles(ctx context.Context, req taskproto.TaskTitlesRequest) (taskproto.TaskTitlesResponse, error) {
	if len(req.Keys) > taskproto.MaxTaskTitleKeys {
		return taskproto.TaskTitlesResponse{}, newError(http.StatusBadRequest, "bad_request",
			fmt.Sprintf("title lookup accepts at most %d keys", taskproto.MaxTaskTitleKeys))
	}
	out := taskproto.TaskTitlesResponse{Titles: make(map[string]string, len(req.Keys))}
	if len(req.Keys) == 0 {
		return out, nil
	}
	actor, err := s.actor(ctx, AgentActor(req.Agent))
	if err != nil {
		return out, nil
	}
	for _, key := range req.Keys {
		detail, err := s.GetTask(ctx, actor, key)
		if err == nil && detail.Task.Title != "" {
			out.Titles[key] = detail.Task.Title
		}
	}
	return out, nil
}
