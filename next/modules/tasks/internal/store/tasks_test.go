package store

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var (
	customer = Actor{Operator: true}
	alice    = Actor{Name: "alice", Instance: "id-alice"}
	bob      = Actor{Name: "bob", Instance: "id-bob"}
)

func setup(t *testing.T) *Store {
	t.Helper()
	s := openDB(t, filepath.Join(t.TempDir(), "tasks.db"))
	s.Resolve = func(ctx context.Context, name string) (string, error) {
		if name == "missing" {
			return "", ErrUnknownAgent
		}
		return "id-" + name, nil
	}
	run(t, s, customer, "queue-create", Input{Queue: "DEV"})
	return s
}

func run(t *testing.T, s *Store, a Actor, action string, in Input) any {
	t.Helper()
	v, err := s.Do(t.Context(), a, action, in)
	if err != nil {
		t.Fatalf("%s %v: %v", action, in, err)
	}
	return v
}

func denied(t *testing.T, s *Store, a Actor, action string, in Input, want error) {
	t.Helper()
	if _, err := s.Do(t.Context(), a, action, in); err == nil || want != nil && !errors.Is(err, want) {
		t.Fatalf("%s %v: got %v, want failure %v", action, in, err, want)
	}
}

func create(t *testing.T, s *Store, parent, assignee string) Task {
	t.Helper()
	return run(t, s, customer, "create", Input{Queue: "DEV", Parent: parent, Assignee: assignee, Title: "task"}).(Task)
}

func show(t *testing.T, s *Store, a Actor, key string) Task {
	t.Helper()
	return run(t, s, a, "show", Input{Key: key}).(Task)
}

func TestVisibility(t *testing.T) {
	s := setup(t)
	root := create(t, s, "", "")
	branch := create(t, s, root.Key, "alice")
	leaf := create(t, s, branch.Key, "")
	sibling := create(t, s, root.Key, "")
	if show(t, s, alice, root.Key).Level != "read" || show(t, s, alice, leaf.Key).Level != "write" {
		t.Fatal("wrong inherited level")
	}
	denied(t, s, alice, "comment", Input{Key: root.Key, Text: "x"}, ErrForbidden)
	denied(t, s, alice, "show", Input{Key: sibling.Key}, ErrNotFound)
	denied(t, s, alice, "comments", Input{Key: sibling.Key}, ErrNotFound)
	denied(t, s, alice, "update", Input{Key: sibling.Key, Version: 1}, ErrNotFound)
	for _, key := range []string{sibling.Key, "DEV-999"} {
		denied(t, s, alice, "show", Input{Key: key}, ErrNotFound)
	}
	list := run(t, s, alice, "list", Input{Parent: root.Key}).([]Task)
	if len(list) != 1 || list[0].Key != branch.Key {
		t.Fatalf("sibling leak: %+v", list)
	}
	if v := run(t, s, bob, "queues", Input{}).([]Queue); len(v) != 0 {
		t.Fatal(v)
	}
	denied(t, s, bob, "owners", Input{Queue: "DEV", Agent: "bob", Operation: "add"}, ErrForbidden)
	owner := Input{Queue: "DEV", Agent: "bob", Operation: "add"}
	run(t, s, customer, "owners", owner)
	run(t, s, bob, "create", Input{Queue: "DEV", Title: "added"})
	access := Input{Key: branch.Key, Agent: "bob", Operation: "add"}
	run(t, s, alice, "access", access)
	if show(t, s, bob, leaf.Key).Level != "write" {
		t.Fatal("weaker permission superseded owner")
	}
	owner.Operation = "remove"
	run(t, s, customer, "owners", owner)
	if show(t, s, bob, leaf.Key).Level != "comment" || show(t, s, bob, root.Key).Level != "read" {
		t.Fatal("lost inherited permission")
	}
	denied(t, s, bob, "show", Input{Key: "DEV-5"}, ErrNotFound)
	denied(t, s, bob, "create", Input{Parent: branch.Key, Queue: "DEV", Title: "failed"}, ErrForbidden)
	denied(t, s, bob, "access", access, ErrForbidden)
	access.Operation = "remove"
	run(t, s, alice, "access", access)
	denied(t, s, bob, "show", Input{Key: leaf.Key}, ErrNotFound)
}

func TestOrderingAndVersions(t *testing.T) {
	s := setup(t)
	denied(t, s, customer, "create", Input{Queue: "DEV", Title: "  "}, nil)
	denied(t, s, customer, "create", Input{Queue: "DEV", Title: "bad", Priority: "P4"}, nil)
	denied(t, s, customer, "create", Input{Queue: "DEV", Title: "bad", Assignee: "missing"}, ErrUnknownAgent)
	first := create(t, s, "", "alice")
	if first.Key != "DEV-1" || first.Version != 1 || first.Status != "open" || first.Priority != "P2" || first.Importance != 0 {
		t.Fatal(first)
	}
	run(t, s, customer, "queue-create", Input{Queue: "ALT"})
	for _, n := range []int64{0, -1, 2, 1, 50} {
		priority := "P2"
		if n == 50 {
			priority = "P1"
		}
		run(t, s, customer, "create", Input{Queue: "ALT", Title: "alt", Assignee: "alice", Priority: priority, Importance: &n})
	}
	if _, err := s.DB.Exec("INSERT INTO statuses VALUES ('review','active',0)"); err != nil {
		t.Fatal(err)
	}
	in := Input{Key: "ALT-1", Version: 1, Status: "review"}
	changed := run(t, s, alice, "update", in).(Task)
	if changed.Category != "active" || changed.Version != 2 {
		t.Fatal(changed)
	}
	denied(t, s, alice, "update", in, ErrConflict)
	in.Version = 2
	if v := run(t, s, alice, "update", in).(Task); v.Version != 2 {
		t.Fatal(v)
	}
	in.Status = "bogus"
	denied(t, s, alice, "update", in, nil)
	want := []string{"ALT-5", "ALT-2", "DEV-1", "ALT-1", "ALT-4", "ALT-3"}
	goals, err := s.Candidates(t.Context(), alice)
	if err != nil {
		t.Fatal(err)
	}
	for _, rows := range [][]Task{goals, run(t, s, alice, "list", Input{}).([]Task)} {
		var keys []string
		for _, row := range rows {
			keys = append(keys, row.Key)
		}
		if !slices.Equal(keys, want) {
			t.Fatalf("got %v, want %v", keys, want)
		}
	}
	page := run(t, s, alice, "list", Input{Queue: "ALT", Status: "open", Assignee: "alice", Limit: 1, Offset: 1}).([]Task)
	if len(page) != 1 || page[0].Key != "ALT-2" {
		t.Fatal(page)
	}
	denied(t, s, alice, "list", Input{Limit: -1}, nil)
}

func TestRemoval(t *testing.T) {
	s := setup(t)
	create(t, s, "", "alice")
	run(t, s, customer, "owners", Input{Queue: "DEV", Agent: "alice", Operation: "add"})
	run(t, s, customer, "access", Input{Key: "DEV-1", Agent: "alice", Operation: "add"})
	replacement := Actor{Name: "alice", Instance: "new"}
	denied(t, s, replacement, "show", Input{Key: "DEV-1"}, ErrNotFound)
	if _, err := s.DB.Exec("INSERT INTO goal_state VALUES('id-bob','bob','{}')"); err != nil {
		t.Fatal(err)
	}
	agents, err := s.Agents(t.Context())
	if err != nil || len(agents) != 2 || !slices.Contains(agents, bob) {
		t.Fatal(agents, err)
	}
	if err = s.Remove(t.Context(), alice); err != nil {
		t.Fatal(err)
	}
	denied(t, s, alice, "show", Input{Key: "DEV-1"}, ErrNotFound)
	task := show(t, s, customer, "DEV-1")
	if task.Assignee != "" || task.Version != 2 || len(task.Access) != 0 {
		t.Fatal(task)
	}
}

func TestTree(t *testing.T) {
	s := setup(t)
	root := create(t, s, "", "")
	branch := create(t, s, root.Key, "alice")
	leaf := create(t, s, branch.Key, "bob")
	denied(t, s, customer, "done", Input{Key: root.Key, Version: 1}, nil)
	denied(t, s, customer, "update", Input{Key: branch.Key, Status: "cancelled", Version: 1}, nil)
	denied(t, s, customer, "move", Input{Key: root.Key, Parent: leaf.Key, Version: 1}, nil)
	denied(t, s, alice, "move", Input{Key: leaf.Key, Parent: root.Key, Version: 1}, ErrForbidden)
	denied(t, s, alice, "move", Input{Key: leaf.Key, Version: 1}, ErrForbidden)
	run(t, s, customer, "queue-create", Input{Queue: "ALT"})
	run(t, s, customer, "create", Input{Queue: "ALT", Title: "other"})
	denied(t, s, customer, "move", Input{Key: leaf.Key, Parent: "ALT-1", Version: 1}, nil)
	denied(t, s, customer, "create", Input{Parent: leaf.Key, Queue: "ALT", Title: "bad"}, nil)
	for _, task := range []Task{leaf, branch, root} {
		run(t, s, customer, "done", Input{Key: task.Key, Version: 1})
	}
	denied(t, s, customer, "update", Input{Key: branch.Key, Status: "open", Version: 2}, nil)
	denied(t, s, customer, "create", Input{Queue: "DEV", Parent: root.Key, Title: "bad"}, nil)
	denied(t, s, customer, "update", Input{Key: root.Key, Status: "in_progress", Version: 2}, nil)
	run(t, s, customer, "update", Input{Key: root.Key, Status: "open", Version: 2})
	denied(t, s, alice, "update", Input{Key: branch.Key, Status: "open", Version: 2}, nil)
}

func TestIdempotentWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	s := openDB(t, path)
	run(t, s, customer, "queue-create", Input{Queue: "DEV"})
	in := Input{Title: "first", Queue: "DEV", RequestID: "1"}
	first := run(t, s, customer, "create", in).(Task)
	s.DB.Close()
	s = openDB(t, path)
	if task := run(t, s, customer, "create", in).(Task); task.ID != first.ID {
		t.Fatal(task)
	}
	in.Title = "conflict"
	denied(t, s, customer, "create", in, ErrConflict)
	s.Resolve = func(ctx context.Context, name string) (string, error) { return "id-" + name, nil }
	grant := Input{Key: first.Key, Agent: "bob", Operation: "add", RequestID: "2"}
	run(t, s, customer, "access", grant)
	run(t, s, customer, "access", Input{Key: first.Key, Agent: "bob", Operation: "remove"})
	if task := run(t, s, customer, "access", grant).(Task); !slices.Equal(task.Access, []string{"bob"}) {
		t.Fatal(task)
	}
	denied(t, s, bob, "show", Input{Key: first.Key}, ErrNotFound)
}

func TestReleasePin(t *testing.T) {
	for _, action := range []string{"assign", "done", "update"} {
		t.Run(action, func(t *testing.T) {
			s := setup(t)
			task := create(t, s, "", "alice")
			if err := s.SaveGoal(t.Context(), alice, `{"pinned":"DEV-1"}`); err != nil {
				t.Fatal(err)
			}
			run(t, s, alice, action, Input{Key: task.Key, Version: 1, Status: "waiting", Agent: "bob"})
			data, err := s.Goal(t.Context(), alice)
			if err != nil || data != "{}" {
				t.Fatal(data, err)
			}
		})
	}
}

func TestHandOffWhenWaiting(t *testing.T) {
	s := setup(t)
	root := create(t, s, "", "alice")
	child := create(t, s, root.Key, "")
	run(t, s, alice, "update", Input{Key: root.Key, Version: 1, Status: "waiting_subtasks"})
	run(t, s, alice, "done", Input{Key: child.Key, Version: 1})
	run(t, s, alice, "assign", Input{Key: root.Key, Version: 2, Agent: "bob"})
	denied(t, s, alice, "show", Input{Key: root.Key}, ErrNotFound)
	if v := notices(t, s, "subtasks"); len(v) != 1 || v[0].Name != "bob" {
		t.Fatal(v)
	}
}

func TestRevokedReplayHidesResult(t *testing.T) {
	s := setup(t)
	task := create(t, s, "", "alice")
	in := Input{Key: task.Key, RequestID: "comment", Text: "private"}
	run(t, s, alice, "comment", in)
	run(t, s, customer, "assign", Input{Key: task.Key, Version: 1})
	result, err := s.Do(t.Context(), alice, "comment", in)
	if !errors.Is(err, ErrNotFound) || result != nil {
		t.Fatal("replayed hidden result", result, err)
	}
}

func TestRPCSizeBoundaries(t *testing.T) {
	s := setup(t)
	big := strings.Repeat("x", 600<<10)
	task := run(t, s, customer, "create", Input{Queue: "DEV", Title: big}).(Task)
	run(t, s, customer, "create", Input{Queue: "DEV", Title: big})
	if page := run(t, s, customer, "list", Input{}).([]Task); len(page) != 1 {
		t.Errorf("oversized task page: %d", len(page))
	}
	for range 2 {
		run(t, s, customer, "comment", Input{Key: task.Key, Text: big})
	}
	if page := run(t, s, customer, "comments", Input{Key: task.Key}).([]Comment); len(page) != 1 {
		t.Errorf("oversized comments page: %d", len(page))
	}
	if _, err := s.Do(t.Context(), customer, "update", Input{Key: task.Key, Description: &big, Version: 1}); err == nil {
		t.Fatal("committed unreadable task")
	}
	if got := show(t, s, customer, task.Key); got.Version != 1 {
		t.Fatal("failed edit changed version")
	}
}

func TestMoveQueue(t *testing.T) {
	s := setup(t)
	run(t, s, customer, "queue-create", Input{Queue: "OPS"})
	task := create(t, s, "", "alice")
	child := create(t, s, task.Key, "")
	run(t, s, customer, "owners", Input{Queue: "DEV", Agent: "bob", Operation: "add"})
	show(t, s, bob, child.Key)
	move := Input{Key: task.Key, Queue: "OPS", Version: task.Version}
	denied(t, s, alice, "move", move, ErrForbidden)
	run(t, s, customer, "move", move)
	denied(t, s, bob, "show", Input{Key: child.Key}, ErrNotFound)
	if got := show(t, s, customer, task.Key); got.Queue != "OPS" || got.Version != 2 {
		t.Fatal(got)
	}
	for queue, want := range map[string]int{"DEV": 0, "OPS": 2, "": 2} {
		list := run(t, s, customer, "list", Input{Queue: queue}).([]Task)
		if len(list) != want || want > 0 && (list[0].Queue != "OPS" || list[1].Key != child.Key || list[1].Queue != "OPS" || list[1].Version != 2) {
			t.Fatalf("queue %q: %+v", queue, list)
		}
	}
	deliveries, err := s.Pending(t.Context())
	if err != nil || len(deliveries) != 4 {
		t.Fatal(deliveries, err)
	}
}
