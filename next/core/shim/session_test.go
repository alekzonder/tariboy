package shim

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"
)

func TestSessionReconnect(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	bin, _ := filepath.Abs("../internal/testdata")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	target := SessionTarget{Owner: "a", Run: "b", Socket: filepath.Join(dir, "s")}
	config := SessionConfig{SessionTarget: target, Dir: dir, Config: harnesskit.Config{CWD: dir, Harness: "opencode", Env: []string{"PATH=" + bin + ":/usr/bin:/bin"}}}
	done := make(chan error, 1)
	go func() { done <- runSession(ctx, config) }()
	wait := func(kind string) SessionReply {
		t.Helper()
		for ctx.Err() == nil {
			select {
			case err := <-done:
				data, _ := os.ReadFile(filepath.Join(dir, "session.json"))
				t.Fatalf("exited: %v %s", err, data)
			default:
			}
			r, err := target.Call(ctx, SessionRequest{Method: "watch"})
			if err == nil && r.State == kind && (kind != "permission" || len(r.Events) >= 2) {
				return r
			}
			time.Sleep(time.Millisecond * 5)
		}
		t.Fatal("timeout", kind)
		return SessionReply{}
	}
	wait("ready")
	wrong := target
	wrong.Run = "old"
	if _, err := wrong.Call(ctx, SessionRequest{Method: "send", Text: "bad"}); err == nil {
		t.Fatal("wrong run")
	}
	if _, err := target.Call(ctx, SessionRequest{Method: "send", Text: "secret"}); err != nil {
		t.Fatal(err)
	}
	a := wait("permission")
	b := wait("permission")
	if a.Run != target.Run || a.Permissions[0].PermissionID != b.Permissions[0].PermissionID || b.Events[0].Kind != "started" || b.Events[1].Text != "begin" {
		t.Fatal("reconnect")
	}
	request := SessionRequest{Method: "respond", Permission: a.Permissions[0].PermissionID, Choice: "deny"}
	if _, err := target.Call(ctx, request); err != nil {
		t.Fatal(err)
	}
	if _, err := target.Call(ctx, request); !errors.Is(err, harnesskit.ErrInvalid) {
		t.Fatal(err)
	}
	for {
		r := wait("ready")
		if r.Outcome == "end_turn" {
			if !r.Gap || len(r.Events) == 0 {
				t.Fatal("missing gap or events")
			}
			break
		}
	}
	if _, err := target.Call(ctx, SessionRequest{Method: "unload"}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestLaggingLogPreservesSnapshotOutcome(t *testing.T) {
	var log sessionLog
	log.add(harnesskit.Event{Seq: 1, Kind: "error", Status: "rejected"})
	r := SessionReply{Snapshot: harnesskit.Snapshot{Seq: 2, Outcome: "end_turn"}}
	log.read(SessionRequest{Method: "status"}, &r)
	if r.Outcome != "end_turn" {
		t.Fatal("old event replaced snapshot", r.Outcome)
	}
}
