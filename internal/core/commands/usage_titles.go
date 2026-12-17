package commands

import (
	"context"

	"github.com/alekzonder/tariboy/internal/core/aiproxy"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
)

func resolveUsageTitles(ctx context.Context, c *dispatch.Ctx, agent string, rows []aiproxy.GroupRow) map[string]string {
	if c.UsageTitles == nil || ctx.Err() != nil {
		return nil
	}
	// AggregateBy already groups and sorts the keys.
	keys := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.Key != "" {
			keys = append(keys, row.Key)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	return c.UsageTitles(ctx, agent, keys)
}
