package modkit

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/groupproto"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func newAgentProjectionClient(t *testing.T, groups ...groupproto.Group) (*modkit.Client, *agent.Store) {
	t.Helper()
	st := storetest.Open(t)
	as := agent.NewStore(st)

	tokens := modulehost.NewTokenRegistry(nil)
	tok, err := tokens.Mint(modulehost.Identity{Name: "tasks", Protocol: modproto.ProtocolV2,
		Permissions: []string{modproto.PermAgentsRead}})
	if err != nil {
		t.Fatal(err)
	}
	a := moduleapi.New(moduleapi.Config{Tokens: tokens, GroupServices: testutil.GroupSnapshot(groups...), Agents: moduleapi.NewStoreReader(as),
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	return modkit.NewClient(serveUnix(t, a), tok), as
}

func TestClientGroupsProjection(t *testing.T) {
	t.Parallel()
	client, _ := newAgentProjectionClient(t, groupproto.Group{Name: "alpha"}, groupproto.Group{Name: "empty"}, groupproto.Group{Name: "zeta"})
	got, err := client.Groups(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []modproto.GroupView{{Name: "alpha"}, {Name: "empty"}, {Name: "zeta"}}
	if len(got) != len(want) {
		t.Fatalf("Groups = %+v; want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("group %d = %+v; want %+v", i, got[i], want[i])
		}
	}
}

func TestClientRecentAndTerminalAgentIterationsAreDistinct(t *testing.T) {
	t.Parallel()
	client, as := newAgentProjectionClient(t)
	if err := as.Create(agent.Agent{Name: "alice"}); err != nil {
		t.Fatal(err)
	}
	const endedAt = "2026-12-10T23:00:00.000000000Z"
	insert := func(id, status, ended string) {
		t.Helper()
		if err := as.CreateIteration(agent.Iteration{ID: id, Agent: "alice", Trigger: "manual", Status: agent.IterationStatus(status),
			StartedAt: "2026-12-11T00:00:00.000000000Z", EndedAt: ended}); err != nil {
			t.Fatal(err)
		}
	}
	insert("last-terminal", "done", endedAt)
	for i := 1; i <= 70; i++ {
		insert(fmt.Sprintf("running-%02d", i), "running", "")
	}

	recent, err := client.RecentAgentIterations(context.Background(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(recent) != 64 {
		t.Fatalf("RecentAgentIterations length = %d; want 64", len(recent))
	}
	if recent[0] != (modproto.IterationView{ID: "running-70", Status: "running"}) ||
		recent[len(recent)-1] != (modproto.IterationView{ID: "running-07", Status: "running"}) {
		t.Fatalf("RecentAgentIterations = first %+v last %+v; want the 64 newest running rows", recent[0], recent[len(recent)-1])
	}
	terminal, err := client.TerminalAgentIterations(context.Background(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	want := []modproto.IterationView{{ID: "last-terminal", Status: "done", EndedAt: endedAt}}
	if len(terminal) != 1 || terminal[0] != want[0] {
		t.Fatalf("TerminalAgentIterations = %+v; want %+v", terminal, want)
	}
}
