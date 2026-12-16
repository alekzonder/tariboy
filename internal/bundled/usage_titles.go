package bundled

import (
	"context"
	"slices"

	"github.com/alekzonder/tariboy/internal/taskproto"
)

// UsageTitles resolves visible titles, retaining successful batches on partial failure.
func UsageTitles(call taskproto.ServiceCallFunc) func(context.Context, string, []string) map[string]string {
	services := taskproto.Services{Call: call}
	return func(ctx context.Context, agent string, keys []string) map[string]string {
		titles := make(map[string]string, len(keys))
		for batch := range slices.Chunk(keys, taskproto.MaxTaskTitleKeys) {
			if ctx.Err() != nil {
				break
			}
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
}
