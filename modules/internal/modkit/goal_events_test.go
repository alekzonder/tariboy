package modkit

import (
	"io"
	"log/slog"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestGoalRegistryCompleteStore(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	agents := agent.NewStore(st)
	tokens := modulehost.NewTokenRegistry(nil)
	token, err := tokens.Mint(modulehost.Identity{Name: "tasks", Protocol: modproto.ProtocolV2, Permissions: []string{modproto.PermAgentsRead}})
	if err != nil {
		t.Fatal(err)
	}
	api := moduleapi.New(moduleapi.Config{Tokens: tokens, Agents: moduleapi.NewStoreReader(agents), Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	t.Cleanup(api.StopOperations)
	client, err := modkit.NewStrictGoalReader(modkit.NewClient(serveUnix(t, api), token))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if views, err := client.Agents(ctx); err != nil || views == nil || len(views) != 0 {
		t.Fatalf("empty registry = %#v, %v", views, err)
	}
	if _, err := client.Agent(ctx, "missing"); !modkit.IsNotFound(err) {
		t.Fatalf("missing agent = %v", err)
	}
	for _, name := range []string{"alice", "bob"} {
		if err := agents.Create(agent.Agent{Name: name, Enabled: name == "alice"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.DB.Exec(`UPDATE agents SET goal_config_revision=9007199254740993 WHERE name='bob'`); err != nil {
		t.Fatal(err)
	}
	views, err := client.Agents(ctx)
	if err != nil || len(views) != 2 {
		t.Fatalf("registry = %#v, %v", views, err)
	}
	for i, name := range []string{"alice", "bob"} {
		a, err := agents.Get(name)
		if err != nil || views[i] != a.ModuleView() || views[i].Enabled != (i == 0) {
			t.Fatalf("%s = %#v, expected %+v, %v", name, views[i], a.ModuleView(), err)
		}
	}
	// The second row fails during iteration. A reader that drops rows.Err
	// would mistake the prefix for the entire live registry.
	if _, err := st.DB.Exec(`ALTER TABLE agent_identities RENAME TO originals;
 CREATE VIEW agent_identities AS SELECT name, incarnation,
   CASE WHEN name='bob' THEN abs(-9223372036854775808) ELSE event_after END AS event_after
   FROM originals`); err != nil {
		t.Fatal(err)
	}
	if prefix, err := agents.List(); err == nil || len(prefix) != 1 || prefix[0].Name != "alice" {
		t.Fatalf("expected one row before SQL error, got %v, %v", prefix, err)
	}
	if got, err := client.Agents(ctx); err == nil || got != nil {
		t.Fatalf("iteration failure = %#v, %v", got, err)
	}
	if _, err := st.DB.Exec(`DROP VIEW agent_identities; ALTER TABLE originals RENAME TO agent_identities; DELETE FROM agent_identities WHERE name='bob'`); err != nil {
		t.Fatal(err)
	}
	if got, err := client.Agents(ctx); err == nil || got != nil {
		t.Fatalf("missing identity = %#v, %v", got, err)
	}
	if _, err := client.Agent(ctx, "bob"); err == nil || modkit.IsNotFound(err) {
		t.Fatalf("agent without identity = %v", err)
	}
}
