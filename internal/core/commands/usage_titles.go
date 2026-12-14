package commands

import (
	"context"
	"maps"
	"slices"

	"github.com/alekzonder/tariboy/internal/core/aiproxy"
	"github.com/alekzonder/tariboy/internal/taskproto"
)

func resolveUsageTitles(ctx context.Context, services taskproto.TaskTitles, agent string, rows []aiproxy.GroupRow) map[string]string {
	keys := map[string]struct{}{}
	for _, row := range rows {
		if row.Key != "" {
			keys[row.Key] = struct{}{}
		}
	}
	titles := make(map[string]string, len(keys))
	for batch := range slices.Chunk(slices.Sorted(maps.Keys(keys)), taskproto.MaxTaskTitleKeys) {
		resp, err := services.TaskTitles(ctx, taskproto.TaskTitlesRequest{Agent: agent, Keys: batch})
		if err != nil {
			continue
		}
		for _, key := range batch {
			if title := resp.Titles[key]; title != "" {
				titles[key] = title
			}
		}
	}
	return titles
}
