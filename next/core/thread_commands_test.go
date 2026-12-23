package core

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/module"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestThreadCommands(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	fixtures, err := filepath.Abs("internal/testdata")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("/tmp", "cmd-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	base := t.TempDir()
	r := openLoop(t, Options{BaseDir: base, RuntimeDir: dir, ShimBin: bin, MailBin: "true", Environment: []string{
		"HOME=" + dir, "GOCOVERDIR=" + cmp.Or(os.Getenv("GOCOVERDIR"), dir), "PATH=" + fixtures + ":/bin:/usr/bin",
		"TARIBOY_BASE_DIR=" + base, "TARIBOY_RUNTIME_DIR=" + dir,
	}})
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	session := &module.Session{Context: ctx, Manifest: moduleproto.Manifest{Name: "sample"}}
	r.Services.host = &testModules{session: session}
	reg := r.moduleRegistry(session)
	call := func(method string, in, out any) {
		t.Helper()
		name := "core.thread." + method
		session.Manifest.Permissions.Methods = nil
		if e, ok := errors.AsType[*rpckit.Error](reg.Call(ctx, name, in, nil)); !ok || e.Code != -32003 {
			t.Fatal("missing grant accepted", method, e)
		}
		session.Manifest.Permissions.Methods = []string{name}
		if err := reg.Call(ctx, name, in, out); err != nil {
			t.Fatal(method, err)
		}
	}
	var id ThreadID
	call("create", ThreadConfig{Title: "work", CWD: t.TempDir(), Harness: "codex"}, &id)
	if id.ID == "" {
		t.Fatal("missing ID")
	}
	cwd := t.TempDir()
	call("update", ThreadPatch{ID: id.ID, Model: new("demo"), Effort: new("high"), CWD: &cwd, HarnessOptions: map[string]any{"sandbox": "read-only"}}, nil)
	call("update", ThreadPatch{ID: id.ID, PermissionMode: new("on-request")}, nil)
	th, err := r.Threads.Get(ctx, id.ID)
	if err != nil || th.Model != "demo" || th.Effort != "high" || th.Title != "work" || th.CWD != cwd || th.PermissionMode != "on-request" || th.HarnessOptions["sandbox"] != "read-only" {
		t.Fatal(th, err)
	}
	var public map[string]any
	call("get", id, &public)
	if len(public) != 5 || public["title"] != "work" || public["id"] != id.ID {
		t.Fatal(public)
	}
	var list []publicThread
	call("list", ThreadFilter{CWD: cwd}, &list)
	if len(list) != 1 || list[0].ID != id.ID {
		t.Fatal(list)
	}
	call("update", ThreadPatch{ID: id.ID, Harness: new("opencode"), Model: new(""), Effort: new(""), PermissionMode: new(""), HarnessOptions: map[string]any{}}, nil)
	defer r.Threads.Remove(t.Context(), id.ID)
	call("send", ThreadSend{ID: id.ID, Text: "prompt"}, nil)
	wait := func(status string) {
		t.Helper()
		for ctx.Err() == nil {
			got, err := r.Threads.Get(ctx, id.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status == status {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("waiting for", status, ctx.Err())
	}
	wait("permission")
	var batch ThreadBatch
	call("watch", ThreadCursor{ID: id.ID}, &batch)
	if batch.RunID == "" || len(batch.Events) == 0 {
		t.Fatal(batch)
	}
	call("cancel", id, nil)
	wait("ready")
	call("unload", id, nil)
	var events []harnesskit.Event
	call("history", id, &events)
	if len(events) != 1 || events[0].Text != "history" {
		t.Fatal(events)
	}
	call("remove", id, nil)
	if _, err := r.Threads.Get(ctx, id.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
}
