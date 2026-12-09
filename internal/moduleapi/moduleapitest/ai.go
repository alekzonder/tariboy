package moduleapitest

import (
	"fmt"
	"slices"
	"testing"

	"github.com/alekzonder/tariboy/internal/ailimits"
	"github.com/alekzonder/tariboy/internal/aiproxy"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/store"
)

// harnessAI is the moduleapi.AI of the harness, built as the daemon builds
// its own: the real AI limits store and the AI proxy's request log of st.
type harnessAI struct {
	*ailimits.Store
	usage *aiproxy.Store
}

func newAI(st *store.Store) harnessAI {
	return harnessAI{Store: ailimits.New(st), usage: aiproxy.NewStore(st, nil)}
}

// UsageByLabel implements moduleapi.AI; the route accepts only task_id.
func (a harnessAI) UsageByLabel(q modproto.AIUsageQuery) ([]modproto.AIUsageRow, error) {
	if q.Label != "task_id" {
		return nil, fmt.Errorf("%w: label %q is not task_id", ailimits.ErrInvalid, q.Label)
	}
	rows, err := a.usage.TaskUsage(aiproxy.UsageFilter{Agent: q.Agent, Since: q.Since, Until: q.Until})
	if err != nil {
		return nil, err
	}
	out := make([]modproto.AIUsageRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, modproto.AIUsageRow{Value: r.TaskKey, Agent: r.Agent, Iterations: r.Iterations,
			Requests: r.Requests, Tokens: r.Tokens, CostUSD: r.CostUSD, FirstTS: r.FirstTS, LastTS: r.LastTS})
	}
	return out, nil
}

// InsertAIRequests records rs in the AI proxy's request log of st, the log
// ai/usage reads and the AI limits are checked against. An empty ID gets a
// fresh one and an empty Status is "ok".
func InsertAIRequests(t testing.TB, st *store.Store, rs ...aiproxy.AIRequest) {
	t.Helper()
	rs = slices.Clone(rs)
	for i := range rs {
		if rs[i].ID == "" {
			rs[i].ID = aiproxy.NewRequestID(nil)
		}
		if rs[i].Status == "" {
			rs[i].Status = "ok"
		}
	}
	if err := aiproxy.NewStore(st, nil).InsertBatch(rs); err != nil {
		t.Fatal(err)
	}
}
