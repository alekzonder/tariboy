package core

import (
	"database/sql"
	"fmt"
	"testing"

	"github.com/alekzonder/tariboy/next/core/internal/agent"
)

func TestActivityCursorAndRevision(t *testing.T) {
	ctx := t.Context()
	r := loopRuntime(t)
	cfg := mailAgent(t, r, nil)
	a, err := r.Agents.Get(ctx, cfg.Name)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.store.Update(ctx, func(tx *sql.Tx) error {
		for i := 99; i >= 0; i-- {
			a.Name = fmt.Sprintf("a%03d", i)
			if err := agent.Insert(ctx, tx, a); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	first, err := r.Agents.Activity(ctx, "")
	if err != nil || len(first.Items) != 100 || first.Next != "a099" || first.Items[99].Agent.Name != first.Next {
		t.Fatal(len(first.Items), first.Next, err)
	}
	if _, err := r.Agents.Patch(ctx, AgentPatch{Name: "bob", Prompt: new("changed")}); err != nil {
		t.Fatal(err)
	}
	now, err := r.Agents.Activity(ctx, "")
	if err != nil || now.Revision <= first.Revision || now.Next != first.Next {
		t.Fatal(now.Revision, first.Revision, err)
	}
	last, err := r.Agents.Activity(ctx, first.Next)
	if err != nil || len(last.Items) != 1 || last.Next != "" || last.Items[0].Agent.Name != "bob" || last.Items[0].Agent.Prompt != "changed" {
		t.Fatal(last, err)
	}
}
