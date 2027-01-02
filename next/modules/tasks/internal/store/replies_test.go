package store

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestReplyModes(t *testing.T) {
	for _, mode := range []string{"manual", "semi", "automatic"} {
		for _, start := range []string{"open", "in_progress"} {
			t.Run(mode+"/"+start, func(t *testing.T) {
				s := setup(t)
				queue := run(t, s, customer, "queue-mode", Input{Queue: "DEV", ReplyMode: mode}).(Queue)
				if queue.ReplyMode != mode {
					t.Fatal(queue)
				}
				task := create(t, s, "", "alice")
				task = run(t, s, customer, "update", Input{Key: task.Key, Status: start, Version: task.Version}).(Task)
				run(t, s, alice, "comment", Input{Key: task.Key, Text: "@customer"})
				paused := show(t, s, customer, task.Key)
				if paused.Version != task.Version+1 || !slices.Equal(paused.WaitingFor, []string{"customer"}) {
					t.Fatal(paused)
				}
				if mode != "automatic" {
					if paused.Status != start {
						t.Fatal(paused)
					}
					paused = run(t, s, alice, "update", Input{Key: task.Key, Version: paused.Version, Status: "waiting"}).(Task)
				}
				if paused.Status != "waiting" {
					t.Fatal(paused)
				}
				run(t, s, customer, "comment", Input{Key: task.Key, Text: "@bob @agent:bob"})
				task = show(t, s, customer, task.Key)
				if task.Status != "waiting" || !slices.Equal(task.WaitingFor, []string{"bob"}) || task.Version != paused.Version+1 {
					t.Fatal(task)
				}
				run(t, s, bob, "comment", Input{Key: task.Key, Text: "ok"})
				final := show(t, s, customer, task.Key)
				want := start
				if mode == "manual" {
					want = "waiting"
				}
				if final.Status != want || len(final.WaitingFor) != 0 || final.Version != task.Version+1 {
					t.Fatal(final)
				}
			})
		}
	}
}

func TestReplyLifecycle(t *testing.T) {
	s := setup(t)
	task := create(t, s, "", "alice")
	ask := Input{Key: task.Key, Text: "@bob"}
	first := run(t, s, alice, "comment", ask).(Comment)
	run(t, s, alice, "comment", ask)
	current := show(t, s, alice, task.Key)
	if current.Version != 2 || !slices.Equal(current.ReplyRequests, []ReplyRequest{{Recipient: "bob", CommentID: first.ID, Created: first.Created}}) {
		t.Fatal(current)
	}
	dismiss := Input{Key: task.Key, Version: current.Version, WaitingFor: "bob"}
	denied(t, s, bob, "dismiss", dismiss, ErrForbidden)
	reply := Input{Key: task.Key, Text: "yes", RequestID: "old"}
	run(t, s, bob, "comment", reply)
	next := run(t, s, alice, "comment", ask).(Comment)
	run(t, s, bob, "comment", reply)
	denied(t, s, alice, "dismiss", dismiss, ErrConflict)
	current = show(t, s, alice, task.Key)
	if len(current.ReplyRequests) != 1 || current.ReplyRequests[0].CommentID != next.ID {
		t.Fatal(current)
	}
	dismiss.Version = current.Version
	cleared := run(t, s, alice, "dismiss", dismiss).(Task)
	if len(cleared.WaitingFor) != 0 || show(t, s, bob, task.Key).Level != "comment" {
		t.Fatal(cleared)
	}
}

func TestReplyStatusChanges(t *testing.T) {
	s := setup(t)
	automatic := Input{Queue: "DEV", ReplyMode: "automatic"}
	denied(t, s, alice, "queue-mode", automatic, ErrForbidden)
	denied(t, s, customer, "queue-mode", Input{Queue: "DEV", ReplyMode: "other"}, nil)
	run(t, s, customer, "queue-mode", automatic)
	task := create(t, s, "", "alice")
	status := func(state string) {
		t.Helper()
		run(t, s, alice, "update", Input{Key: task.Key, Status: state, Version: show(t, s, alice, task.Key).Version})
	}
	ask := Input{Key: task.Key, Text: "@bob"}
	reply := Input{Key: task.Key, Text: "ok"}
	status("waiting")
	run(t, s, alice, "comment", ask)
	run(t, s, bob, "comment", reply)
	if got := show(t, s, alice, task.Key); got.Status != "waiting" {
		t.Fatal(got)
	}
	status("open")
	run(t, s, alice, "comment", ask)
	status("in_progress")
	run(t, s, alice, "comment", Input{Key: task.Key, Text: "@customer"})
	run(t, s, bob, "comment", reply)
	run(t, s, customer, "comment", reply)
	if got := show(t, s, alice, task.Key); got.Status != "in_progress" {
		t.Fatal(got)
	}
	child := create(t, s, task.Key, "")
	status("waiting_subtasks")
	run(t, s, alice, "comment", ask)
	run(t, s, customer, "done", Input{Key: child.Key, Version: child.Version})
	if got := show(t, s, alice, task.Key); got.Status != "waiting_subtasks" || len(got.WaitingFor) != 1 || len(notices(t, s, "subtasks")) != 1 {
		t.Fatal(got)
	}
	status("done")
	run(t, s, alice, "comment", ask)
	closed := show(t, s, alice, task.Key)
	if len(closed.WaitingFor) != 0 || closed.Status != "done" {
		t.Fatal(closed)
	}
	reopened := run(t, s, customer, "update", Input{Key: task.Key, Version: closed.Version, Status: "open"}).(Task)
	if len(reopened.WaitingFor) != 0 {
		t.Fatal(reopened)
	}
}

func TestReplyRevocation(t *testing.T) {
	for _, remove := range []bool{false, true} {
		s := setup(t)
		task := create(t, s, "", "")
		run(t, s, customer, "queue-mode", Input{Queue: "DEV", ReplyMode: "automatic"})
		run(t, s, customer, "comment", Input{Key: task.Key, Text: "@bob"})
		if remove {
			if err := s.Remove(t.Context(), bob); err != nil {
				t.Fatal(err)
			}
			denied(t, s, Actor{Name: "bob", Instance: "new"}, "show", Input{Key: task.Key}, ErrNotFound)
		} else {
			got := run(t, s, customer, "access", Input{Key: task.Key, Agent: "bob", Operation: "remove"}).(Task)
			if len(got.WaitingFor) != 0 {
				t.Fatal(got)
			}
		}
		if got := show(t, s, customer, task.Key); got.Status != "waiting" || len(got.WaitingFor) != 0 || got.Version != 3 {
			t.Fatal(got)
		}
		run(t, s, customer, "comment", Input{Key: task.Key, Text: "@alice"})
		run(t, s, alice, "comment", Input{Key: task.Key, Text: "ok"})
		if got := show(t, s, customer, task.Key); got.Status != "waiting" {
			t.Fatal(got)
		}
	}
}

func TestReplyTransferAndMode(t *testing.T) {
	s := setup(t)
	run(t, s, customer, "queue-create", Input{Queue: "ALT"})
	run(t, s, customer, "queue-mode", Input{Queue: "DEV", ReplyMode: "automatic"})
	task := create(t, s, "", "alice")
	if err := s.SaveGoal(t.Context(), alice, `{"pinned":"DEV-1"}`); err != nil {
		t.Fatal(err)
	}
	run(t, s, alice, "comment", Input{Key: task.Key, Text: "@bob"})
	moved := run(t, s, customer, "move", Input{Key: task.Key, Version: 2, Queue: "ALT"}).(Task)
	if moved.Status != "waiting" || len(moved.WaitingFor) != 1 {
		t.Fatal(moved)
	}
	resumed := run(t, s, alice, "dismiss", Input{Key: task.Key, WaitingFor: "bob", Version: moved.Version}).(Task)
	if resumed.Status != "open" {
		t.Fatal(resumed)
	}
	if goal, err := s.Goal(t.Context(), alice); err != nil || goal != "{}" {
		t.Fatal(goal, err)
	}
	run(t, s, customer, "queue-mode", Input{Queue: "ALT", ReplyMode: "automatic"})
	run(t, s, alice, "comment", Input{Key: task.Key, Text: "@bob"})
	run(t, s, customer, "queue-mode", Input{Queue: "ALT", ReplyMode: "manual"})
	run(t, s, bob, "comment", Input{Key: task.Key, Text: "ok"})
	if got := show(t, s, alice, task.Key); got.Status != "waiting" || len(got.WaitingFor) != 0 {
		t.Fatal(got)
	}
}

func TestReplyConcurrentAndFilter(t *testing.T) {
	s := setup(t)
	run(t, s, customer, "queue-mode", Input{Queue: "DEV", ReplyMode: "automatic"})
	create(t, s, "", "alice")
	for _, name := range []string{"", "alice", "alice"} {
		task := create(t, s, "", name)
		run(t, s, customer, "comment", Input{Key: task.Key, Text: "@bob @carol"})
	}
	page := run(t, s, alice, "list", Input{Status: "waiting", WaitingFor: "bob", Offset: 1, Limit: 1}).([]Task)
	if len(page) != 1 || page[0].Key != "DEV-4" {
		t.Fatal(page)
	}
	errs := make(chan error, 2)
	for _, agent := range []Actor{bob, {Name: "carol", Instance: "id-carol"}} {
		go func() { _, err := s.Do(t.Context(), agent, "comment", Input{Key: "DEV-4", Text: "ok"}); errs <- err }()
	}
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if got := show(t, s, alice, "DEV-4"); got.Status != "open" || got.Version != 4 || len(got.WaitingFor) != 0 {
		t.Fatal(got)
	}
}

func TestReplyMoveRevokesInheritedAccess(t *testing.T) {
	s := setup(t)
	run(t, s, customer, "queue-create", Input{Queue: "ALT"})
	root := create(t, s, "", "bob")
	branch := create(t, s, root.Key, "")
	child := create(t, s, branch.Key, "")
	for _, task := range []Task{branch, child} {
		run(t, s, customer, "comment", Input{Key: task.Key, Text: "@bob"})
		got := run(t, s, customer, "access", Input{Key: task.Key, Operation: "remove", Agent: "bob"}).(Task)
		if !slices.Equal(got.WaitingFor, []string{"bob"}) {
			t.Fatal(got)
		}
	}
	moved := run(t, s, customer, "move", Input{Key: branch.Key, Queue: "ALT", Version: 2}).(Task)
	for _, task := range []Task{moved, show(t, s, customer, child.Key)} {
		if len(task.WaitingFor) != 0 || task.Version != 3 {
			t.Fatal(task)
		}
	}
}

func TestReplySizeRollback(t *testing.T) {
	s := setup(t)
	task := create(t, s, "", "")
	data, err := encodeResult(task, writeReserve)
	if err != nil {
		t.Fatal(err)
	}
	description := strings.Repeat("x", pageBytes-len(data)-300)
	run(t, s, customer, "update", Input{Key: task.Key, Version: 1, Description: &description})
	denied(t, s, customer, "comment", Input{Key: task.Key, Text: "@bob"}, rpckit.ErrTooLarge)
	denied(t, s, bob, "show", Input{Key: task.Key}, ErrNotFound)
	if got := show(t, s, customer, task.Key); got.Version != 2 || len(got.WaitingFor) != 0 {
		t.Fatal(got.Version, got.WaitingFor)
	}
}

func TestReplyReadLongerLevel(t *testing.T) {
	s := setup(t)
	task := create(t, s, "", "")
	run(t, s, customer, "comment", Input{Key: task.Key, Text: "@alice"})
	task = run(t, s, customer, "access", Input{Key: task.Key, Operation: "add", Agent: "bob"}).(Task)
	data, err := encodeResult(task, writeReserve)
	if err != nil {
		t.Fatal(err)
	}
	description := strings.Repeat("x", pageBytes-256-len(data))
	run(t, s, customer, "update", Input{Key: task.Key, Version: task.Version, Description: &description})
	if got := show(t, s, bob, task.Key); got.Level != "comment" || got.Description != description {
		t.Fatal(got.Level)
	}
	run(t, s, bob, "comment", Input{Key: task.Key, Text: "plain"})
	run(t, s, bob, "comment", Input{Key: task.Key, Text: "@alice again"})
	description += "x"
	denied(t, s, customer, "update", Input{Key: task.Key, Version: task.Version + 1, Description: &description}, rpckit.ErrTooLarge)
}

func TestReplyReusedNameBeforeRemoval(t *testing.T) {
	for _, text := range []string{"@bob", "@alice @bob", "replacement comments"} {
		t.Run(text, func(t *testing.T) {
			s := setup(t)
			run(t, s, customer, "queue-mode", Input{Queue: "DEV", ReplyMode: "automatic"})
			task := create(t, s, "", "")
			run(t, s, customer, "comment", Input{Key: task.Key, Text: "@bob"})
			replacement := Actor{Name: "bob", Instance: "new"}
			resolve := s.Resolve
			s.Resolve = func(ctx context.Context, name string) (string, error) {
				if name == replacement.Name {
					return replacement.Instance, nil
				}
				return resolve(ctx, name)
			}
			if text == "replacement comments" {
				run(t, s, customer, "access", Input{Key: task.Key, Agent: "bob", Operation: "add"})
			} else {
				c := run(t, s, customer, "comment", Input{Key: task.Key, Text: text}).(Comment)
				got := show(t, s, customer, task.Key)
				want := []string{"bob"}
				if text == "@alice @bob" {
					want = []string{"alice", "bob"}
				}
				if got.Version != 3 || !slices.Equal(got.WaitingFor, want) || got.ReplyRequests[len(want)-1].CommentID != c.ID {
					t.Fatal(got)
				}
				if err := s.Remove(t.Context(), bob); err != nil {
					t.Fatal(err)
				}
			}
			run(t, s, replacement, "comment", Input{Key: task.Key, Text: "ok"})
			if text == "@alice @bob" {
				run(t, s, alice, "comment", Input{Key: task.Key, Text: "ok"})
			}
			if got := show(t, s, customer, task.Key); got.Status != "waiting" || len(got.WaitingFor) != 0 {
				t.Fatal(got)
			}
		})
	}
}
