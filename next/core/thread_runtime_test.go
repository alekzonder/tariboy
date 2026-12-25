package core

import (
	"database/sql"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/thread"
	"github.com/alekzonder/tariboy/next/core/shim"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
)

func pollingThread(t *testing.T) (*Runtime, *Thread, func(string)) {
	t.Helper()
	ctx := t.Context()
	r := loopRuntime(t)
	s := r.Threads
	th, err := s.Create(ctx, ThreadConfig{Harness: "codex", PermissionMode: "default", CWD: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	// Model two live runs without starting their processes.
	register := func(run string) {
		t.Helper()
		th.RunID = run
		th.Status = "ready"
		if err := os.MkdirAll(s.dir(th), 0700); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(s.dir(th), "shim.lock"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH); err != nil {
			t.Fatal(err)
		}
		// Keep the timestamp identical so only the run ID distinguishes the records.
		if err := r.store.Update(ctx, func(tx *sql.Tx) error { return thread.Save(ctx, tx, th.Metadata) }); err != nil {
			t.Fatal(err)
		}
	}
	return r, &th, register
}

func TestPollIgnoresReplacedRun(t *testing.T) {
	ctx := t.Context()
	r, th, register := pollingThread(t)
	s := r.Threads
	register("old")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: s.target(*th).Socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := l.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.poll(ctx, false) }()
	c, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var q shim.SessionRequest
	if err := json.NewDecoder(c).Decode(&q); err != nil || q.Method != "status" || q.Run != "old" {
		t.Fatal(q, err)
	}
	register("new")
	if err := json.NewEncoder(c).Encode(shim.SessionReply{Owner: th.ID, Run: "old", State: "generating"}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	current, err := s.store.Get(ctx, th.ID)
	if err != nil || current.RunID != "new" || current.Status != "ready" {
		t.Fatal(current, err)
	}
}

func TestPendingPermissionChanges(t *testing.T) {
	r, th, register := pollingThread(t)
	register("live")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: r.Threads.target(*th).Socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := l.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	updates, stop := r.Events.Subscribe()
	defer stop()
	poll := func(want bool, request string, permissions ...string) {
		t.Helper()
		reply := shim.SessionReply{Owner: th.ID, Run: th.RunID, State: "permission"}
		reply.RequestID = request
		for _, id := range permissions {
			reply.Permissions = append(reply.Permissions, harnesskit.Event{
				PermissionID: id, Category: "read", Detail: "private details",
				Options: []harnesskit.PermissionOption{{ID: "deny", Label: "Deny once", Decision: "deny", Scope: "once"}},
			})
		}
		done := make(chan error, 1)
		go func() { done <- r.Threads.poll(t.Context(), false) }()
		c, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		var q shim.SessionRequest
		if err := json.NewDecoder(c).Decode(&q); err != nil || q.Method != "status" {
			t.Fatal(q, err)
		}
		if err := json.NewEncoder(c).Encode(reply); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		select {
		case event := <-updates:
			expected := `{"id":"` + th.ID + `","status":"permission"}`
			if !want || event.Name != "thread.changed" || string(event.Data) != expected {
				t.Fatalf("unexpected thread change: %s %s", event.Name, event.Data)
			}
		default:
			if want {
				t.Fatal("missed thread change while status was permission")
			}
		}
	}
	poll(true, "first", "a", "b")
	poll(false, "first", "b", "a")
	poll(true, "first", "b")
	poll(true, "first", "c")
	// Cancellation and the next turn can both happen between polls.
	poll(true, "second", "d")
	poll(true, "third", "d")
	poll(false, "third", "d")
}

func TestThreadOutputDuringGeneration(t *testing.T) {
	r, th, register := pollingThread(t)
	register("live")
	th.Status = "generating"
	if err := r.Threads.save(t.Context(), th); err != nil {
		t.Fatal(err)
	}
	updates, stop := r.Events.Subscribe()
	defer stop()
	if err := r.Threads.poll(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	for len(updates) > 0 {
		if event := <-updates; event.Name == "thread.output" {
			return
		}
	}
	t.Fatal("no session output refresh")
}
