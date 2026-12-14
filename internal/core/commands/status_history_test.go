package commands

import (
	"context"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/agentdir"
	"github.com/alekzonder/tariboy/internal/core/audit"
	"github.com/alekzonder/tariboy/internal/core/paths"
	"github.com/alekzonder/tariboy/internal/core/registry"
)

func TestAgentStatusHistoryFiltersStatusEvents(t *testing.T) {
	t.Parallel()
	c, _ := seedAgent(t)
	// Seed the agent's audit.jsonl with mixed events.
	logPath := agentdir.New(paths.New(c.BaseDir).AgentsDir(), "a1").AuditLog()
	log := audit.Open(logPath, nil)
	log.Record("iteration", "system", "", map[string]any{"foo": "bar"})
	log.Record("status", "agent", "iteration-1", map[string]any{"message": "first"})
	log.Record("audit", "harness", "", map[string]any{"noise": 1})
	log.Record("status", "agent", "iteration-2", map[string]any{"message": "second"})

	res, err := registry.Call(c, context.Background(), agentStatusHistory(), registry.Params{"name": "a1"})
	if err != nil {
		t.Fatal(err)
	}
	m := res.(AgentStatusHistory)
	if m.Count != 2 {
		t.Fatalf("count=%v", m.Count)
	}
	evs := m.Events
	// newest-first
	if evs[0].Message != "second" || evs[1].Message != "first" {
		t.Fatalf("order/content wrong: %v", evs)
	}
	if evs[0].IterationID != "iteration-2" || evs[1].IterationID != "iteration-1" {
		t.Fatalf("iteration ids wrong: %v", evs)
	}
}
