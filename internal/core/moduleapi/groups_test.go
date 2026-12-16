package moduleapi

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/groups"
	"github.com/alekzonder/tariboy/internal/core/plugins"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func newAgentProjectionAPI(t *testing.T, st *store.Store) (*API, string) {
	t.Helper()
	tokens := plugins.NewTokenRegistry(nil)
	tok, err := tokens.Mint(module(modproto.PermAgentsRead))
	if err != nil {
		t.Fatal(err)
	}
	a := New(Config{
		Tokens: tokens,
		Agents: NewStoreReader(agent.NewStore(st), groups.NewStore(st, time.Now)),
		Log:    quiet(),
	})
	return a, tok
}

func TestGroupsProjectionListsStoredGroupsInOrder(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	gs := groups.NewStore(st, time.Now)
	for _, name := range []string{"zeta", "empty", "alpha"} {
		if err := gs.Upsert(groups.Group{Name: name}); err != nil {
			t.Fatal(err)
		}
	}
	a, tok := newAgentProjectionAPI(t, st)
	rr := call(a, http.MethodGet, "/api/module/v1/groups", tok, "")
	var out struct {
		Result []modproto.GroupView `json:"result"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("groups = %s: %v", rr.Body, err)
	}
	want := []modproto.GroupView{{Name: "alpha"}, {Name: "empty"}, {Name: "zeta"}}
	if len(out.Result) != len(want) {
		t.Fatalf("groups = %+v; want %+v", out.Result, want)
	}
	for i := range want {
		if out.Result[i] != want[i] {
			t.Errorf("group %d = %+v; want %+v", i, out.Result[i], want[i])
		}
	}
}

func TestGroupsProjectionEmptyListIsAnArray(t *testing.T) {
	t.Parallel()
	a, tok := newAgentProjectionAPI(t, storetest.Open(t))
	rr := call(a, http.MethodGet, "/api/module/v1/groups", tok, "")
	if rr.Code != http.StatusOK || !json.Valid(rr.Body.Bytes()) {
		t.Fatalf("groups = %d %s", rr.Code, rr.Body)
	}
	var out struct {
		Result []modproto.GroupView `json:"result"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil || out.Result == nil || len(out.Result) != 0 {
		t.Fatalf("empty groups = %s; want result:[]", rr.Body)
	}
}

func TestAgentAndGroupReadsUseReadPool(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	as := agent.NewStore(st)
	if err := as.Create(agent.Agent{Name: "alice", Group: "team"}); err != nil {
		t.Fatal(err)
	}
	if err := groups.NewStore(st, time.Now).Upsert(groups.Group{Name: "team"}); err != nil {
		t.Fatal(err)
	}
	insertIterationRow(t, st, "running", "alice", "running", "")
	a, tok := newAgentProjectionAPI(t, st)

	tx, err := st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE agents SET status_message = 'uncommitted' WHERE name = 'alice'`); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		"/api/module/v1/agents",
		"/api/module/v1/agents/alice",
		"/api/module/v1/groups",
		"/api/module/v1/agents/alice/iterations",
		"/api/module/v1/agents/alice/iterations/terminal",
	} {
		done := make(chan int, 1)
		go func() {
			done <- call(a, http.MethodGet, path, tok, "").Code
		}()
		select {
		case code := <-done:
			if code != http.StatusOK {
				t.Errorf("GET %s with writer held = %d; want 200", path, code)
			}
		case <-time.After(time.Second):
			_ = tx.Rollback()
			<-done
			t.Errorf("GET %s waited for the writer connection", path)
		}
	}
}
