package agent

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/store/storetest"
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
