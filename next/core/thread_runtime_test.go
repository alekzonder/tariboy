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
)

func TestPollIgnoresReplacedRun(t *testing.T) {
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
	register("old")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: s.target(th).Socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := l.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.poll(ctx) }()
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
