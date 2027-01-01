package store

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func notices(t *testing.T, s *Store, kind string) []Delivery {
	t.Helper()
	pending, err := s.Pending(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var result []Delivery
	for _, d := range pending {
		valid, err := s.Valid(t.Context(), d)
		if err != nil {
			t.Fatal(err)
		}
		if valid && d.Kind == kind {
			result = append(result, d)
		}
	}
	return result
}

func TestMentions(t *testing.T) {
	s := setup(t)
	task := create(t, s, "", "alice")
	run(t, s, alice, "update", Input{Key: task.Key, Status: "waiting", Version: 1})
	in := Input{Key: task.Key, Text: "@bob, @agent:bob @alice @missing @customer @agent:customer foo@dev.com `@inline`\n```\n@block\n```", RequestID: "comment-1"}
	comment := run(t, s, alice, "comment", in).(Comment)
	if !slices.Equal(comment.Unresolved, []string{"missing"}) {
		t.Fatal(comment)
	}
	if again := run(t, s, alice, "comment", in).(Comment); again.ID != comment.ID {
		t.Fatal(again)
	}
	in.Text = "different"
	denied(t, s, alice, "comment", in, ErrConflict)
	task = show(t, s, bob, task.Key)
	if task.Version != 3 || !slices.Equal(task.WaitingFor, []string{"agent:customer", "bob", "customer"}) || task.Status != "waiting" || task.Level != "comment" || !slices.Equal(task.Access, []string{"bob", "customer"}) {
		t.Fatal(task)
	}
	messages := notices(t, s, "mention")
	if len(messages) != 3 || len(notices(t, s, "event")) != 3 {
		t.Fatal(messages)
	}
	if v := run(t, s, bob, "comments", Input{Key: task.Key}).([]Comment); len(v) != 1 || v[0].ID != comment.ID {
		t.Fatal(v)
	}
	run(t, s, bob, "comment", Input{Key: task.Key, Text: "@carol help"})
	run(t, s, alice, "access", Input{Key: task.Key, Agent: "bob", Operation: "remove"})
	denied(t, s, bob, "comments", Input{Key: task.Key}, ErrNotFound)
	if v := notices(t, s, "mention"); len(v) != 3 {
		t.Fatal(v)
	}
	child := create(t, s, task.Key, "")
	if show(t, s, Actor{Name: "carol", Instance: "id-carol"}, child.Key).Level != "comment" {
		t.Fatal("invitation did not propagate")
	}
	run(t, s, customer, "comment", Input{Key: task.Key, Text: "@customer @bob " + strings.Repeat("ж", 20000)})
	if v := notices(t, s, "mention"); len(v) != 4 {
		t.Fatalf("expected 4 after reinviting bob, got %d", len(v))
	} else {
		for _, d := range v {
			if len(d.Subject)+len(d.Text) > 32<<10 {
				t.Fatal("oversized notice")
			}
		}
	}
}

func TestConcurrentCommentsAndEdit(t *testing.T) {
	s := setup(t)
	task := create(t, s, "", "alice")
	run(t, s, alice, "comment", Input{Key: task.Key, Text: "@bob"})
	errs := make(chan error, 3)
	for _, text := range []string{"@bob", "@bob again"} {
		go func() { _, err := s.Do(t.Context(), alice, "comment", Input{Key: task.Key, Text: text}); errs <- err }()
	}
	go func() {
		_, err := s.Do(t.Context(), alice, "update", Input{Key: task.Key, Title: "changed", Version: 2})
		errs <- err
	}()
	for range 3 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	list := run(t, s, bob, "comments", Input{Key: task.Key}).([]Comment)
	got := show(t, s, bob, task.Key)
	if len(list) != 3 || list[0].ID >= list[1].ID || got.Version != 3 || got.Title != "changed" || len(got.Access) != 1 {
		t.Fatal(list, got)
	}
}

func TestWaitingCycles(t *testing.T) {
	s := setup(t)
	root := create(t, s, "", "alice")
	wait := Input{Key: root.Key, Version: 1, Status: "waiting_subtasks"}
	denied(t, s, alice, "update", wait, nil)
	a, b := create(t, s, root.Key, ""), create(t, s, root.Key, "")
	run(t, s, alice, "update", wait)
	errs := make(chan error, 2)
	for _, task := range []Task{a, b} {
		go func() { _, err := s.Do(t.Context(), alice, "done", Input{Key: task.Key, Version: 1}); errs <- err }()
	}
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	pending := notices(t, s, "subtasks")
	if len(pending) != 1 || pending[0].Instance != "id-alice" || show(t, s, alice, root.Key).Status != "waiting_subtasks" {
		t.Fatal(pending)
	}
	if err := s.Ack(t.Context(), pending[0].ID); err != nil {
		t.Fatal(err)
	}
	run(t, s, customer, "assign", Input{Key: root.Key, Version: 2, Agent: "bob"})
	if v := notices(t, s, "subtasks"); len(v) != 1 || v[0].Instance != "id-bob" {
		t.Fatal(v)
	}
	run(t, s, customer, "assign", Input{Key: root.Key, Version: 3, Agent: "alice"})
	if v := notices(t, s, "subtasks"); len(v) != 0 {
		t.Fatal(v)
	}
	run(t, s, customer, "update", Input{Key: a.Key, Version: 2, Status: "open"})
	run(t, s, customer, "move", Input{Key: a.Key, Version: 3})
	if v := notices(t, s, "subtasks"); len(v) != 1 || v[0].Instance != "id-alice" || v[0].ID == pending[0].ID {
		t.Fatal(v)
	}
	run(t, s, customer, "update", Input{Key: root.Key, Version: 4, Status: "waiting"})
	if v := notices(t, s, "subtasks"); len(v) != 0 {
		t.Fatal(v)
	}
}

func TestOnlyWholeLogins(t *testing.T) {
	s := setup(t)
	task := create(t, s, "", "")
	run(t, s, customer, "comment", Input{Key: task.Key, Text: "@agent:Alice @agent: @aliceЯ @bob.dev @bob@example.org @real-name-."})
	if got := show(t, s, customer, task.Key); !slices.Equal(got.Access, []string{"real-name-"}) {
		t.Fatal(got)
	}
}

func TestWaitWithoutAssignee(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	s := openDB(t, path)
	run(t, s, customer, "queue-create", Input{Queue: "DEV"})
	task := create(t, s, "", "")
	child := create(t, s, task.Key, "")
	run(t, s, customer, "update", Input{Key: task.Key, Status: "waiting_subtasks", Version: 1})
	run(t, s, customer, "done", Input{Key: child.Key, Version: 1})
	if v := notices(t, s, "subtasks"); len(v) != 0 {
		t.Fatal(v)
	}
	s.DB.Close()
	s = openDB(t, path)
	s.Resolve = func(ctx context.Context, name string) (string, error) { return "id-" + name, nil }
	run(t, s, customer, "assign", Input{Key: task.Key, Agent: "alice", Version: 2})
	if v := notices(t, s, "subtasks"); len(v) != 1 || v[0].Name != "alice" {
		t.Fatal(v)
	}
}

func TestOutboxFailureRollsBackInvitation(t *testing.T) {
	s := setup(t)
	task := create(t, s, "", "")
	if _, err := s.DB.Exec("CREATE TRIGGER reject_event BEFORE INSERT ON deliveries WHEN NEW.kind='event' BEGIN SELECT RAISE(FAIL,'blocked'); END"); err != nil {
		t.Fatal(err)
	}
	denied(t, s, customer, "comment", Input{Key: task.Key, Text: "@bob"}, nil)
	denied(t, s, bob, "show", Input{Key: task.Key}, ErrNotFound)
	if got := show(t, s, customer, task.Key); got.Version != 1 || len(got.WaitingFor) != 0 {
		t.Fatal(got)
	}
	if rows := run(t, s, customer, "comments", Input{Key: task.Key}).([]Comment); len(rows) != 0 {
		t.Fatal(rows)
	}
	if v := notices(t, s, "mention"); len(v) != 0 {
		t.Fatal(v)
	}
}

func TestCodeExamplesCannotInvite(t *testing.T) {
	for name, text := range map[string]string{
		"double-backticks":  "literal ``@bob``, ``use `@carol` as example``",
		"mismatched-inline": "``x` @bob ``` @carol ``",
		"backtick-fence":    "````markdown\n```\n@bob\n````",
		"tilde-fence":       "~~~~markdown\n~~~\n@bob\n~~~~~",
		"indented":          "    @bob\n\t@carol",
		"quoted":            "> ~~~\n> @bob\n> ~~~",
		"tab":               " \t@bob",
		"list-fence":        "- ~~~\n  @bob\n  ~~~",
		"escaped-and-path":  "\\@bob https://example.org/@carol",
	} {
		t.Run(name, func(t *testing.T) {
			s := setup(t)
			task := create(t, s, "", "")
			run(t, s, customer, "comment", Input{Key: task.Key, Text: text + "\n@alice"})
			if got := show(t, s, customer, task.Key); !slices.Equal(got.Access, []string{"alice"}) {
				t.Fatal(got.Access)
			}
			if got := notices(t, s, "mention"); len(got) != 1 || got[0].Name != "alice" {
				t.Fatal(got)
			}
		})
	}
}
