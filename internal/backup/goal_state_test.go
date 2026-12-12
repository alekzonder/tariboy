package backup

import (
	"archive/tar"
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/alekzonder/tariboy/internal/agent"
	tasksmodule "github.com/alekzonder/tariboy/internal/modules/tasks"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/store/storetest"
)

func storetestOpenForGoal(t *testing.T) *store.Store {
	t.Helper()
	return storetest.Open(t)
}

func assertGoalStateRow(t *testing.T, s *store.Store, agentName, wantKey, wantDelivery string) {
	t.Helper()
	var key, delivery string
	if err := s.DB.QueryRow(`SELECT current_task_key, last_delivery_at FROM task_agent_goals WHERE agent = ?`, agentName).
		Scan(&key, &delivery); err != nil {
		t.Fatal(err)
	}
	if key != wantKey || delivery != wantDelivery {
		t.Fatalf("Goal state of %s = (%q, %q); want (%q, %q)", agentName, key, delivery, wantKey, wantDelivery)
	}
}

const (
	coreGoalDelivery  = "2026-12-11T09:00:00.000000001Z"
	ownedGoalDelivery = "2026-12-11T10:00:00.000000002Z"
)

// TestGoalStateArchiveRoundTrip proves that the normal embedded-stage archive
// carries the Tasks-owned pair, rather than reconstructing it from the core's
// eventually consistent projection. A rename changes only the owner.
func TestGoalStateArchiveRoundTrip(t *testing.T) {
	t.Parallel()
	src, agentsDir := seed(t)
	if _, err := src.DB.Exec(`UPDATE agents SET current_goal_task_key = 'TASK-core', last_goal_delivery_at = ? WHERE name = 'bot'`, coreGoalDelivery); err != nil {
		t.Fatal(err)
	}
	if _, err := src.DB.Exec(`INSERT INTO task_agent_goals(agent, current_task_key, last_delivery_at) VALUES ('bot', 'TASK-owned', ?)`, ownedGoalDelivery); err != nil {
		t.Fatal(err)
	}
	var built bytes.Buffer
	if _, err := Build(&built, src, agentsDir, "bot", Options{}, clk); err != nil {
		t.Fatal(err)
	}
	meta := readMeta(t, built.Bytes())
	rows := meta.Tables["task_agent_goals"]
	if len(rows) != 1 || rows[0]["current_task_key"] != "TASK-owned" || rows[0]["last_delivery_at"] != ownedGoalDelivery {
		t.Fatalf("archived Goal state = %+v", rows)
	}

	dst := storetestOpenForGoal(t)
	if _, err := Restore(bytes.NewReader(built.Bytes()), dst, filepath.Join(t.TempDir(), "agents"), RestoreOptions{NewName: "clone"}); err != nil {
		t.Fatal(err)
	}
	assertGoalStateRow(t, dst, "clone", "TASK-owned", ownedGoalDelivery)
}

// TestOldArchiveGoalStateLazySeedAndExistingRowWins covers an archive written
// before task_agent_goals existed. The first read seeds both values from the
// restored AgentView; an existing row, even an intentionally empty one, is
// authoritative and must not be overwritten by a stale projection.
func TestOldArchiveGoalStateLazySeedAndExistingRowWins(t *testing.T) {
	t.Parallel()
	src, agentsDir := seed(t)
	if _, err := src.DB.Exec(`UPDATE agents SET current_goal_task_key = 'TASK-old', last_goal_delivery_at = ? WHERE name = 'bot'`, coreGoalDelivery); err != nil {
		t.Fatal(err)
	}
	var built bytes.Buffer
	if _, err := Build(&built, src, agentsDir, "bot", Options{}, clk); err != nil {
		t.Fatal(err)
	}
	meta, files, err := readArchive(bytes.NewReader(built.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	delete(meta.Tables, "task_agent_goals")
	var extra []tarEntry
	for name, data := range files {
		extra = append(extra, tarEntry{name: "files/" + name, data: data, typ: tar.TypeReg})
	}
	oldArchive := archiveWith(t, meta, extra)

	dst := storetestOpenForGoal(t)
	if _, err := Restore(bytes.NewReader(oldArchive), dst, filepath.Join(t.TempDir(), "agents"), RestoreOptions{NewName: "clone"}); err != nil {
		t.Fatal(err)
	}
	goals := tasksmodule.NewGoalStore(dst.DB, dst.Reader())
	view, err := agent.NewStore(dst).Get("clone")
	if err != nil {
		t.Fatal(err)
	}
	if err := goals.EnsureGoalState(context.Background(), view.ModuleView()); err != nil {
		t.Fatal(err)
	}
	assertGoalStateRow(t, dst, "clone", "TASK-old", coreGoalDelivery)

	if _, err := dst.DB.Exec(`UPDATE task_agent_goals SET current_task_key = '', last_delivery_at = '' WHERE agent = 'clone'`); err != nil {
		t.Fatal(err)
	}
	if _, err := dst.DB.Exec(`UPDATE agents SET current_goal_task_key = 'TASK-stale', last_goal_delivery_at = ? WHERE name = 'clone'`, ownedGoalDelivery); err != nil {
		t.Fatal(err)
	}
	view, err = agent.NewStore(dst).Get("clone")
	if err != nil {
		t.Fatal(err)
	}
	if err := goals.EnsureGoalState(context.Background(), view.ModuleView()); err != nil {
		t.Fatal(err)
	}
	assertGoalStateRow(t, dst, "clone", "", "")
}
