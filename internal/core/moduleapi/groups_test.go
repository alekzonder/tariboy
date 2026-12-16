package moduleapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/plugins"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/groupproto"
	"github.com/alekzonder/tariboy/internal/testutil"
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
		Tokens: tokens, GroupServices: testutil.GroupSnapshot(),
		Agents: NewStoreReader(agent.NewStore(st)),
		Log:    quiet(),
	})
	return a, tok
}

func TestGroupsProjectionListsStoredGroupsInOrder(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	a, tok := newAgentProjectionAPI(t, st)
	a.cfg.GroupServices = testutil.GroupSnapshot(groupproto.Group{Name: "alpha"}, groupproto.Group{Name: "empty"}, groupproto.Group{Name: "zeta"})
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

func TestGroupProjectionMatchesIncarnation(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	as := agent.NewStore(st)
	if err := as.Create(agent.Agent{Name: "alice", Group: "stale"}); err != nil {
		t.Fatal(err)
	}
	a, tok := newAgentProjectionAPI(t, st)
	view, _, err := a.cfg.Agents.GetAgent("alice")
	if err != nil || view.Group != "" {
		t.Fatal(view, err)
	}
	member := groupproto.Member{Name: "alice", Incarnation: view.Incarnation}
	calls := 0
	a.cfg.GroupServices.Call = func(ctx context.Context, module, service string, in, out any) error {
		calls++
		out.(*groupproto.Snapshot).Groups = []groupproto.Group{{Name: "team", Members: []groupproto.Member{member}}}
		return nil
	}
	for _, suffix := range []string{"", "/alice"} {
		for _, live := range []bool{true, false} {
			member.Incarnation = view.Incarnation
			if !live {
				member.Incarnation = "old"
			}
			calls = 0
			rr := call(a, "GET", "/api/module/v1/agents"+suffix, tok, "")
			if calls != 1 || rr.Code != 200 || strings.Contains(rr.Body.String(), `"group":"team"`) != live {
				t.Fatal(rr.Body, calls)
			}
		}
	}
}

func TestGroupProjectionUnavailable(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	if err := agent.NewStore(st).Create(agent.Agent{Name: "alice", Group: "stale"}); err != nil {
		t.Fatal(err)
	}
	a, tok := newAgentProjectionAPI(t, st)
	a.cfg.GroupServices = groupproto.Services{}
	rr := call(a, "GET", "/api/module/v1/groups", tok, "")
	if rr.Code != 503 || errCode(t, rr) != "module_unavailable" {
		t.Fatal(rr.Body)
	}
	rr = call(a, "GET", "/api/module/v1/agents", tok, "")
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), "alice") || strings.Contains(rr.Body.String(), "stale") {
		t.Fatal(rr.Body)
	}
}

func TestGroupProjectionTrustedReaders(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	if err := agent.NewStore(st).Create(agent.Agent{Name: "alice"}); err != nil {
		t.Fatal(err)
	}
	a, _ := newAgentProjectionAPI(t, st)
	view, _, err := a.cfg.Agents.GetAgent("alice")
	if err != nil {
		t.Fatal(err)
	}
	member := groupproto.Member{Name: view.Name, Incarnation: view.Incarnation}
	services := testutil.GroupSnapshot(groupproto.Group{Name: "team", Members: []groupproto.Member{member}})
	calls := 0
	a.cfg.GroupServices.Call = func(ctx context.Context, module, service string, in, out any) error {
		calls++
		return services.Call(ctx, module, service, in, out)
	}
	check := func(name, tok string, wantCalls int) {
		t.Helper()
		for _, suffix := range []string{"", "/alice"} {
			calls = 0
			rr := call(a, "GET", "/api/module/v1/agents"+suffix, tok, "")
			if rr.Code != 200 || calls != wantCalls || strings.Contains(rr.Body.String(), `"group":"team"`) != (wantCalls == 1) {
				t.Errorf("%s %s: %d calls, %d %s", name, suffix, calls, rr.Code, rr.Body)
			}
		}
	}
	for _, name := range []string{"scheduler", "groups"} {
		check(name, callbackToken(t, a.cfg.Tokens, name, modproto.PermAgentsRead), 0)
		id := module(modproto.PermAgentsRead)
		id.Name = name
		id.Bundled = true
		tok, err := a.cfg.Tokens.Mint(id)
		if err != nil {
			t.Fatal(err)
		}
		check(name, tok, 1)
	}
	check("tasks", callbackToken(t, a.cfg.Tokens, "tasks", modproto.PermAgentsRead), 1)
}
