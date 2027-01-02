package core

import (
	"context"

	"github.com/alekzonder/tariboy/next/core/internal/thread"
)

type ThreadPageParams = thread.PageParams

type ThreadPage struct {
	Items    []Thread `json:"items"`
	Total    int      `json:"total"`
	Offset   int      `json:"offset"`
	Rank     int      `json:"rank"`
	Projects []string `json:"projects"`
}

// SessionPage returns observed metadata only. Get provides the live request and permissions.
func (s *Threads) SessionPage(ctx context.Context, p ThreadPageParams) (ThreadPage, error) {
	page, err := s.store.Page(ctx, p)
	if err != nil {
		return ThreadPage{}, err
	}
	out := ThreadPage{Items: make([]Thread, len(page.Items)), Total: page.Total, Offset: page.Offset, Rank: page.Rank, Projects: page.Projects}
	for i, m := range page.Items {
		out.Items[i] = Thread{Metadata: m}.withActions()
	}
	return out, nil
}

// Pending refreshes approvals across all pages, independent of the current search.
func (s *Threads) Pending(ctx context.Context) ([]Thread, error) {
	list, err := s.store.AwaitingApproval(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Thread, 0, len(list))
	for _, m := range list {
		t := Thread{Metadata: m}
		if err := s.snapshot(ctx, &t); err != nil {
			return nil, err
		}
		if len(t.Permissions) > 0 {
			out = append(out, t.withActions())
		}
	}
	return out, nil
}
