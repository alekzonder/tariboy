package agent

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

type loggedEvent struct {
	typ, agent string
	data       map[string]any
	ts         string
}

func loggedEvents(t *testing.T, st *store.Store) []loggedEvent {
	t.Helper()
	rows, err := st.DB.Query(`SELECT type, agent, data, ts FROM module_events ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []loggedEvent
	for rows.Next() {
		var e loggedEvent
		var data string
		if err := rows.Scan(&e.typ, &e.agent, &data, &e.ts); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(data), &e.data); err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
	}
	return out
}

func eventStore(t *testing.T) (*Store, *store.Store, *int) {
	t.Helper()
	st := storetest.Open(t)
	s := NewStore(st)
	s.now = func() time.Time { return time.Date(2026, time.December, 8, 9, 0, 0, 0, time.UTC) }
	calls := new(int)
	s.SetEventHook(func() { *calls++ })
	return s, st, calls
}

type storedIdentity struct {
	id    string
	after int64
}

func readIdentity(t *testing.T, st *store.Store, name string) storedIdentity {
	t.Helper()
	var got storedIdentity
	if err := st.DB.QueryRow(`SELECT incarnation, event_after FROM agent_identities WHERE name=?`, name).Scan(&got.id, &got.after); err != nil {
		t.Fatal(err)
	}
	return got
}

func assertNoIdentity(t *testing.T, st *store.Store, name string) {
	t.Helper()
	var n int
	if err := st.DB.QueryRow(`SELECT count(*) FROM agent_identities WHERE name=?`, name).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%s identity rows = %d, %v", name, n, err)
	}
}

func TestIncarnationChangesWhenEveryAgentColumnRepeats(t *testing.T) {
	t.Parallel()
	s, st, _ := eventStore(t)
	create := func() {
		t.Helper()
		if err := s.Create(Agent{Name: "alice", ImageRef: "i:latest"}); err != nil {
			t.Fatal(err)
		}
		// SQLite, not the event clock, supplies created_at.
		if _, err := st.DB.Exec(`UPDATE agents SET created_at=?, goal_config_revision=7 WHERE name='alice'`, store.FormatTime(s.now())); err != nil {
			t.Fatal(err)
		}
	}
	create()
	if _, err := st.DB.Exec(`CREATE TEMP TABLE original AS SELECT rowid AS original_rowid, * FROM agents`); err != nil {
		t.Fatal(err)
	}
	first := readIdentity(t, st, "alice")
	if err := s.Remove("alice"); err != nil {
		t.Fatal(err)
	}
	create()
	var changed int
	if err := st.DB.QueryRow(`SELECT count(*) FROM (SELECT * FROM original EXCEPT SELECT rowid,* FROM agents)`).Scan(&changed); err != nil || changed != 0 {
		t.Fatalf("rowid or agent columns differ: %d, %v", changed, err)
	}
	next := readIdentity(t, st, "alice")
	if first.id == next.id || first.after != 0 || next.after != 2 {
		t.Fatalf("identity before and after recreation: %+v, %+v", first, next)
	}
}

func TestIncarnationBoundaryAfterEventRetention(t *testing.T) {
	t.Parallel()
	s, st, _ := eventStore(t)
	for _, name := range []string{"alice", "bob"} {
		if err := s.Create(Agent{Name: name, ImageRef: "i:latest"}); err != nil {
			t.Fatal(err)
		}
	}
	first := readIdentity(t, st, "alice")
	if got := readIdentity(t, st, "bob"); got.after != 1 {
		t.Fatalf("bob identity = %+v, want after alice's event 1", got)
	}
	// As in a forced restore, deleting the row emits no removal event.
	if _, err := st.DB.Exec(`DELETE FROM module_events; VACUUM; DELETE FROM agents WHERE name='alice'`); err != nil {
		t.Fatal(err)
	}
	if err := s.Create(Agent{Name: "alice", ImageRef: "i:latest"}); err != nil {
		t.Fatal(err)
	}
	next := readIdentity(t, st, "alice")
	if next.id == first.id || next.after != 2 {
		t.Fatalf("identity = %+v, want new id after bob's event 2", next)
	}
	var seq int64
	if err := st.DB.QueryRow(`SELECT seq FROM module_events WHERE agent='alice' AND type='agent.created'`).Scan(&seq); err != nil || seq != 3 {
		t.Fatalf("new agent.created seq = %d, %v, want 3", seq, err)
	}
}

func TestIncarnationSurvivesUpdatesAndReprovision(t *testing.T) {
	t.Parallel()
	s, st, _ := eventStore(t)
	if err := s.Create(Agent{Name: "alice", ImageRef: "i:latest", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	want := readIdentity(t, st, "alice")
	a, err := s.Get("alice")
	if err != nil {
		t.Fatal(err)
	}
	a.Model = "new-model"
	for _, enabled := range []bool{true, false, true} {
		a.Enabled, a.GoalEnabled = enabled, enabled
		if err := s.Update(a); err != nil {
			t.Fatal(err)
		}
		if got := readIdentity(t, st, a.Name); got != want {
			t.Fatalf("after update enabled=%t identity=%+v, want %+v", enabled, got, want)
		}
	}
	// Reprovision commits the image swap through SetImageIdentity.
	if err := s.SetImageIdentity(a.Name, "new:latest", "digest"); err != nil {
		t.Fatal(err)
	}
	if got := readIdentity(t, st, a.Name); got != want {
		t.Fatalf("after image swap identity=%+v, want %+v", got, want)
	}
}

func TestCreateWritesEventAndNotifies(t *testing.T) {
	t.Parallel()
	s, st, calls := eventStore(t)
	if err := s.Create(Agent{Name: "alice", ImageRef: "i:latest"}); err != nil {
		t.Fatal(err)
	}
	ev := loggedEvents(t, st)
	if len(ev) != 1 || ev[0].typ != modproto.EventAgentCreated || ev[0].agent != "alice" ||
		ev[0].data["name"] != "alice" || ev[0].ts != store.FormatTime(time.Date(2026, time.December, 8, 9, 0, 0, 0, time.UTC)) {
		t.Fatalf("events = %+v", ev)
	}
	if *calls != 1 {
		t.Fatalf("hook calls = %d, want 1", *calls)
	}
}

func TestCreateRollsBackWhenEventInsertFails(t *testing.T) {
	t.Parallel()
	s, st, calls := eventStore(t)
	if _, err := st.DB.Exec(`DROP TABLE module_events`); err != nil {
		t.Fatal(err)
	}
	if err := s.Create(Agent{Name: "alice", ImageRef: "i:latest"}); err == nil {
		t.Fatal("Create succeeded without the event table")
	}
	if ok, _ := s.Exists("alice"); ok {
		t.Fatal("the agent row survived a failed event insert")
	}
	assertNoIdentity(t, st, "alice")
	if *calls != 0 {
		t.Fatalf("hook called %d times for a failed create", *calls)
	}
}

func TestFailedCreateWritesNoEvent(t *testing.T) {
	t.Parallel()
	s, st, calls := eventStore(t)
	if err := s.Create(Agent{Name: "alice", ImageRef: "i:latest"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Create(Agent{Name: "alice", ImageRef: "i:latest"}); err == nil {
		t.Fatal("duplicate create succeeded")
	}
	if n := len(loggedEvents(t, st)); n != 1 || *calls != 1 {
		t.Fatalf("events = %d, hook = %d, want 1 and 1", n, *calls)
	}
}

func TestRemoveModesWriteAgentRemoved(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"remove", "keep", "purge"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			s, st, calls := eventStore(t)
			if err := s.Create(Agent{Name: "bob", ImageRef: "i:latest", Enabled: true}); err != nil {
				t.Fatal(err)
			}
			before := readIdentity(t, st, "bob")
			var err error
			switch mode {
			case "remove":
				err = s.Remove("bob")
			case "keep":
				var a Agent
				if a, err = s.Get("bob"); err == nil {
					err = s.DisableKept(a)
				}
			case "purge":
				err = s.Delete("bob")
				if err == nil {
					err = s.PurgeAgentData("bob")
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			ev := loggedEvents(t, st)
			if len(ev) != 2 {
				t.Fatalf("events = %+v, want created and one removed", ev)
			}
			got := ev[1]
			if got.typ != modproto.EventAgentRemoved || got.agent != "bob" || got.data["name"] != "bob" || got.data["mode"] != mode {
				t.Fatalf("removed event = %+v", got)
			}
			if *calls != 2 {
				t.Fatalf("hook calls = %d, want 2", *calls)
			}
			a, getErr := s.Get("bob")
			if mode == "keep" && (getErr != nil || a.Enabled) {
				t.Fatalf("kept agent = %+v, %v; want a stopped row", a, getErr)
			}
			if mode != "keep" && !errors.Is(getErr, ErrNotFound) {
				t.Fatalf("Get after %s = %v, want ErrNotFound", mode, getErr)
			}
			if mode != "keep" {
				assertNoIdentity(t, st, "bob")
			} else if got := readIdentity(t, st, "bob"); got != before {
				t.Fatalf("keep changed identity from %+v to %+v", before, got)
			}
		})
	}
}

func TestRemoveRollsBackWhenEventInsertFails(t *testing.T) {
	t.Parallel()
	s, st, _ := eventStore(t)
	if err := s.Create(Agent{Name: "bob", ImageRef: "i:latest"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`DROP TABLE module_events`); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove("bob"); err == nil {
		t.Fatal("Remove succeeded without the event table")
	}
	if ok, _ := s.Exists("bob"); !ok {
		t.Fatal("the agent row was deleted although the event insert failed")
	}
}

func TestDeleteOfMissingAgentWritesNoEvent(t *testing.T) {
	t.Parallel()
	s, st, calls := eventStore(t)
	if err := s.Delete("ghost"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Delete = %v, want ErrNotFound", err)
	}
	if n := len(loggedEvents(t, st)); n != 0 || *calls != 0 {
		t.Fatalf("events = %d, hook = %d, want none", n, *calls)
	}
}
