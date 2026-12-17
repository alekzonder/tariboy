package moduleapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func insertIterationRow(t *testing.T, st *store.Store, id, agentName, status, endedAt string) {
	t.Helper()
	if _, err := st.DB.Exec(`INSERT INTO iterations(id, agent, trigger, status, started_at, ended_at)
		VALUES (?, ?, 'manual', ?, '2026-12-11T00:00:00.000000000Z', ?)`, id, agentName, status, endedAt); err != nil {
		t.Fatal(err)
	}
}

func iterationHistoryResult(t *testing.T, a *API, tok, path string) []modproto.IterationView {
	t.Helper()
	rr := call(a, http.MethodGet, path, tok, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("GET %s = %d %s", path, rr.Code, rr.Body)
	}
	var out struct {
		Result []modproto.IterationView `json:"result"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("GET %s = %s: %v", path, rr.Body, err)
	}
	return out.Result
}

func TestRecentIterationHistoryUsesInsertionOrderAndCap(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	if err := agent.NewStore(st).Create(agent.Agent{Name: "alice"}); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 65; i++ {
		status, endedAt := "running", ""
		if i%2 == 0 {
			status, endedAt = "done", fmt.Sprintf("2026-12-11T00:%02d:%02d.000000000Z", i/60, i%60)
		}
		insertIterationRow(t, st, fmt.Sprintf("iteration-%02d", i), "alice", status, endedAt)
	}
	a, tok := newAgentProjectionAPI(t, st)
	got := iterationHistoryResult(t, a, tok, "/api/module/v1/agents/alice/iterations")
	if len(got) != 64 {
		t.Fatalf("recent history length = %d; want 64", len(got))
	}
	for i, view := range got {
		row := 65 - i
		want := modproto.IterationView{ID: fmt.Sprintf("iteration-%02d", row), Status: "running"}
		if row%2 == 0 {
			want.Status = "done"
			want.EndedAt = fmt.Sprintf("2026-12-11T00:%02d:%02d.000000000Z", row/60, row%60)
		}
		if view != want {
			t.Errorf("recent row %d = %+v; want %+v", i, view, want)
		}
	}
}

func TestTerminalIterationHistoryOrdersByEndTimeThenID(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	if err := agent.NewStore(st).Create(agent.Agent{Name: "alice"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 65; i++ {
		insertIterationRow(t, st, fmt.Sprintf("terminal-%03d", i), "alice", "done",
			fmt.Sprintf("2026-12-11T00:%02d:%02d.000000000Z", i/60, i%60))
	}
	const tiedEnd = "2026-12-11T00:01:05.000000000Z"
	insertIterationRow(t, st, "tie-a", "alice", "failed", tiedEnd)
	insertIterationRow(t, st, "tie-b", "alice", "done", tiedEnd)
	a, tok := newAgentProjectionAPI(t, st)
	got := iterationHistoryResult(t, a, tok, "/api/module/v1/agents/alice/iterations/terminal")
	if len(got) != 64 {
		t.Fatalf("terminal history length = %d; want 64", len(got))
	}
	if got[0] != (modproto.IterationView{ID: "tie-b", Status: "done", EndedAt: tiedEnd}) ||
		got[1] != (modproto.IterationView{ID: "tie-a", Status: "failed", EndedAt: tiedEnd}) {
		t.Fatalf("terminal tie order = %+v, %+v; want tie-b then tie-a", got[0], got[1])
	}
	for i := 2; i < len(got); i++ {
		row := 66 - i
		want := modproto.IterationView{ID: fmt.Sprintf("terminal-%03d", row), Status: "done",
			EndedAt: fmt.Sprintf("2026-12-11T00:%02d:%02d.000000000Z", row/60, row%60)}
		if got[i] != want {
			t.Errorf("terminal row %d = %+v; want %+v", i, got[i], want)
		}
	}
}

func TestTerminalIterationHistoryLooksBehindRecentRunningRows(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	if err := agent.NewStore(st).Create(agent.Agent{Name: "alice"}); err != nil {
		t.Fatal(err)
	}
	const endedAt = "2026-12-10T23:00:00.000000000Z"
	insertIterationRow(t, st, "last-terminal", "alice", "done", endedAt)
	for i := 1; i <= 70; i++ {
		insertIterationRow(t, st, fmt.Sprintf("running-%02d", i), "alice", "running", "")
	}
	a, tok := newAgentProjectionAPI(t, st)
	terminal := iterationHistoryResult(t, a, tok, "/api/module/v1/agents/alice/iterations/terminal")
	want := []modproto.IterationView{{ID: "last-terminal", Status: "done", EndedAt: endedAt}}
	if len(terminal) != 1 || terminal[0] != want[0] {
		t.Fatalf("terminal history = %+v; want %+v", terminal, want)
	}
	recent := iterationHistoryResult(t, a, tok, "/api/module/v1/agents/alice/iterations")
	if len(recent) != 64 || recent[0].ID != "running-70" || recent[len(recent)-1].ID != "running-07" {
		t.Fatalf("recent history has wrong independent cap: first=%+v last=%+v len=%d", recent[0], recent[len(recent)-1], len(recent))
	}
}

func TestIterationHistoryEmptyAndUnknownAgent(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	if err := agent.NewStore(st).Create(agent.Agent{Name: "alice"}); err != nil {
		t.Fatal(err)
	}
	a, tok := newAgentProjectionAPI(t, st)
	for _, suffix := range []string{"iterations", "iterations/terminal"} {
		got := iterationHistoryResult(t, a, tok, "/api/module/v1/agents/alice/"+suffix)
		if got == nil || len(got) != 0 {
			t.Errorf("%s = %#v; want []", suffix, got)
		}
		rr := call(a, http.MethodGet, "/api/module/v1/agents/ghost/"+suffix, tok, "")
		if rr.Code != http.StatusNotFound || errCode(t, rr) != "not_found" || !strings.Contains(rr.Body.String(), "agent ghost does not exist") {
			t.Errorf("unknown agent %s = %d %s; want 404 not_found", suffix, rr.Code, rr.Body)
		}
	}
}
