package tasksmodule

import (
	"context"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
)

// The shared outbox predates iteration.finished. Even one exact match could
// come from a later restoration. Only absence in the complete registry
// (including disabled agents) proves that a close can be retired safely.
func legacyCloseResolver(core *modkit.Client) func(context.Context, map[int64]modproto.MailCloseRequest) map[int64]tasks.LegacyCloseEvidence {
	return func(ctx context.Context, batch map[int64]modproto.MailCloseRequest) map[int64]tasks.LegacyCloseEvidence {
		agents, err := core.Agents(ctx)
		if err != nil && !tasks.MailUnreachable(err) {
			return nil
		}
		present := make(map[string]bool, len(agents))
		for _, agent := range agents {
			if !modproto.ValidAgentName(agent.Name) || !validProjectionView(agent) || agent.EventAfter < 0 {
				return nil
			}
			present["agent:"+agent.Name] = true
		}
		out := make(map[int64]tasks.LegacyCloseEvidence, len(batch))
		for id, req := range batch {
			if !present[req.To] {
				out[id] = tasks.LegacyCloseEvidence{Err: err}
			}
		}
		return out
	}
}
