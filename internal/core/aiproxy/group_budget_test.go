package aiproxy

import (
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/groupproto"
	"github.com/alekzonder/tariboy/internal/testutil"
)

func newAIStore(t *testing.T) (*store.Store, *Store) {
	t.Helper()
	s := storetest.Open(t)
	return s, NewStore(s, func() time.Time { return time.Date(2026, 7, 5, 12, 0, 0, 0, time.UTC) })
}

func seedReq(t *testing.T, s *Store, ag string, cost float64) {
	t.Helper()
	if err := s.Insert(AIRequest{
		ID: NewRequestID(nil), TS: time.Date(2026, 7, 5, 11, 30, 0, 0, time.UTC).Format(time.RFC3339Nano),
		Agent: ag, Iteration: "i1", CostUSD: cost, Status: "ok",
	}); err != nil {
		t.Fatal(err)
	}
}

func budgetGroup(t *testing.T, base *store.Store, name string, names ...string) groupproto.Group {
	t.Helper()
	as := agent.NewStore(base)
	g := groupproto.Group{Name: name}
	for _, n := range names {
		if err := as.Create(agent.Agent{Name: n, ImageRef: "i:latest"}); err != nil {
			t.Fatal(err)
		}
		a, err := as.ModuleAgent(n)
		if err != nil {
			t.Fatal(err)
		}
		g.Members = append(g.Members, groupproto.Member{Name: n, Incarnation: a.ModuleView().Incarnation})
	}
	return g
}

func TestGroupBudgetAggregatesMembers(t *testing.T) {
	t.Parallel()
	base, ai := newAIStore(t)
	team := budgetGroup(t, base, "research", "scout", "writer")
	ai.GroupServices = testutil.GroupSnapshot(team)
	groups, err := ai.GroupMembers(t.Context())
	if err != nil || len(groups["research"]) != 2 {
		t.Fatalf("GroupMembers = %v err=%v", groups, err)
	}
	seedReq(t, ai, "scout", 4)
	seedReq(t, ai, "writer", 5)
	spent, err := ai.GroupCostSince(groups["research"],
		time.Date(2026, 7, 5, 0, 0, 0, 0, time.UTC))
	if err != nil || spent != 9 {
		t.Fatalf("GroupCostSince = %v err=%v", spent, err)
	}
	// Empty membership sums to zero, not an error.
	if v, err := ai.GroupCostSince(nil, time.Time{}); err != nil || v != 0 {
		t.Fatalf("empty group cost = %v err=%v", v, err)
	}
}

func TestBudgetCacheGroupDecision(t *testing.T) {
	t.Parallel()
	base, ai := newAIStore(t)
	team := budgetGroup(t, base, "research", "scout", "writer")
	ai.GroupServices = testutil.GroupSnapshot(team)
	seedReq(t, ai, "scout", 6)
	seedReq(t, ai, "writer", 6) // group total 12

	ai.SetBudget(Budget{Scope: "group:research", LimitUSD: 10, PeriodS: 86400, Mode: "block"})
	cache := NewBudgetCache(ai, func() time.Time { return time.Date(2026, 7, 5, 12, 0, 0, 0, time.UTC) })
	if err := cache.Refresh(); err != nil {
		t.Fatal(err)
	}
	check := func(name string) Decision {
		t.Helper()
		group, err := ai.CurrentGroup(t.Context(), name)
		if err != nil {
			t.Fatal(err)
		}
		return cache.Check(name, group)
	}
	budgetGroup(t, base, "", "loner")
	if d := check("loner"); d.Over {
		t.Fatalf("ungrouped blocked: %+v", d)
	}
	if d := check("scout"); !d.Over || d.Mode != "block" || d.Scope != "group:research" || d.SpentUSD != 12 {
		t.Fatalf("group decision: %+v", d)
	}
	ai.GroupServices = testutil.GroupSnapshot(groupproto.Group{Name: "research", Members: team.Members[:1]})
	if d := check("scout"); d.Over {
		t.Fatalf("stale spend: %+v", d)
	}
	ai.GroupServices = groupproto.Services{}
	g, err := ai.CurrentGroup(t.Context(), "scout")
	if d := cache.Check("scout", g); err == nil || !d.Unavailable || !d.Over {
		t.Fatalf("outage: %+v err=%v", d, err)
	}
	ai.GroupServices = testutil.GroupSnapshot(team)
	if d := check("scout"); !d.Over || d.SpentUSD != 12 {
		t.Fatalf("recovered decision: %+v", d)
	}
	if err := ai.SetBudget(Budget{Scope: "group:research", Mode: "warn", LimitUSD: 10}); err != nil {
		t.Fatal(err)
	}
	if d := check("scout"); !d.Over || d.Mode != "warn" {
		t.Fatalf("new warning: %+v", d)
	}
}

func TestGroupBudgetUnavailable(t *testing.T) {
	t.Parallel()
	_, ai := newAIStore(t)
	cache := NewBudgetCache(ai, ai.clock)
	set := func(mode string) {
		if err := ai.SetBudget(Budget{Scope: "group:research", Mode: mode, LimitUSD: 10}); err != nil {
			t.Fatal(err)
		}
	}
	set("block")
	if d := cache.Check("alice", nil); !d.Over || d.Mode != "block" {
		t.Errorf("cold budget bypass: %+v", d)
	}
	if err := cache.Refresh(); err != nil {
		t.Fatal(err)
	}
	if d := cache.Check("alice", nil); !d.Over || d.Mode != "block" {
		t.Errorf("outage budget bypass: %+v", d)
	}
	set("warn")
	if d := cache.Check("alice", nil); d.Over {
		t.Fatalf("warn should not block: %+v", d)
	}

	seedReq(t, ai, "alice", 2)
	if err := ai.SetBudget(Budget{Scope: "global", Mode: "block", LimitUSD: 1}); err != nil {
		t.Fatal(err)
	}
	if err := cache.Refresh(); err != nil {
		t.Fatal(err)
	}
	if d := cache.Check("alice", nil); !d.Over || d.Scope != "global" {
		t.Fatalf("global limit bypassed: %+v", d)
	}
}
