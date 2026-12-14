package moduleapitest

import (
	"slices"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/ailimits"
	"github.com/alekzonder/tariboy/internal/core/aiproxy"
	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/store"
)

// newAI is the moduleapi.AI of the harness, built as the daemon builds its
// own: the real AI limits store and the AI proxy's request log of st.
func newAI(st *store.Store) moduleapi.AI {
	return moduleapi.NewAI(ailimits.New(st), aiproxy.NewStore(st, nil))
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
