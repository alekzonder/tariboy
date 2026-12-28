package shim

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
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

func TestSessionLogLimit(t *testing.T) {
	const limit = 512 << 10
	var log sessionLog
	event := harnesskit.Event{Seq: 1, Kind: "text", Text: "x"}
	raw, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	event.Text += strings.Repeat("x", limit-len(raw))
	log.add(event)
	read := func() SessionReply {
		var reply SessionReply
		log.read(SessionRequest{Method: "watch"}, &reply)
		return reply
	}
	if r := read(); r.Gap || r.Seq != 1 || len(r.Events) != 1 || r.Events[0].Text != event.Text {
		t.Fatalf("at limit: gap=%v seq=%d events=%d", r.Gap, r.Seq, len(r.Events))
	}
	event.Seq++
	event.Text += "x"
	log.add(event)
	if r := read(); !r.Gap || r.Seq != 2 || len(r.Events) != 0 {
		t.Fatalf("oversized event: gap=%v seq=%d events=%d", r.Gap, r.Seq, len(r.Events))
	}
	log.add(harnesskit.Event{Seq: 3, Text: "after"})
	if r := read(); !r.Gap || r.Seq != 3 || len(r.Events) != 1 || r.Events[0].Text != "after" {
		t.Fatalf("after gap: gap=%v seq=%d events=%d", r.Gap, r.Seq, len(r.Events))
	}
}

func TestSessionFrameAndOwner(t *testing.T) {
	target := SessionTarget{Owner: "a", Run: "b", Socket: filepath.Join(t.TempDir(), "socket")}
	l, err := net.Listen("unix", target.Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for _, owner := range []string{"a", "other"} {
			c, err := l.Accept()
			if err != nil {
				return
			}
			if _, err := bufio.NewReader(c).ReadBytes('\n'); err == nil {
				json.NewEncoder(c).Encode(SessionReply{Owner: owner, Run: "b"})
			}
			c.Close()
		}
	}()
	q := SessionRequest{Owner: target.Owner, Run: target.Run, Method: "send"}
	raw, err := json.Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	q.Text = strings.Repeat("x", sessionFrame-len(raw)-1)
	if _, err := target.Call(ctx, q); err != nil {
		t.Fatalf("at frame limit: %v", err)
	}
	if r, err := target.Call(ctx, SessionRequest{Method: "status"}); !errors.Is(err, harnesskit.ErrClosed) || r.Owner != "" {
		t.Fatalf("foreign owner: %q, %v", r.Owner, err)
	}
	q.Text += "x"
	if _, err := target.Call(ctx, q); !errors.Is(err, harnesskit.ErrInvalid) {
		t.Fatalf("over frame limit: %v", err)
	}
}

func fixtureSession(t *testing.T, harness string) SessionConfig {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "session-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	bin, err := filepath.Abs("../internal/testdata")
	if err != nil {
		t.Fatal(err)
	}
	return SessionConfig{
		SessionTarget: SessionTarget{Owner: "a", Run: "b", Socket: filepath.Join(dir, "s")},
		Dir:           dir,
		Config: harnesskit.Config{
			CWD: dir, Harness: harness, Mode: "session",
			Env: []string{"PATH=" + bin + ":/bin:/usr/bin", "HOME=" + dir, "TARIBOY_BASE_DIR=" + dir, "TARIBOY_RUNTIME_DIR=" + dir},
		},
	}
}

func TestIdleSessionRecordsUnload(t *testing.T) {
	t.Parallel()
	c := fixtureSession(t, "codex")
	c.Idle = 10 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := runSession(ctx, c); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(c.Dir, "session.json"))
	if err != nil {
		t.Fatal(err)
	}
	var reply SessionReply
	if err := json.Unmarshal(data, &reply); err != nil || reply.State != "unloaded" || reply.SessionID != "id1" || reply.Err() != nil {
		t.Fatalf("idle result = %s, %v", data, err)
	}
}

func TestWrappedPermissionFailure(t *testing.T) {
	for _, cause := range []error{harnesskit.ErrUnsupported, harnesskit.ErrInvalid} {
		var result SessionReply
		result.fail(fmt.Errorf("private: %w", cause))
		if !errors.Is(result.Err(), cause) || strings.Contains(result.Error, "private") {
			t.Fatal(result.Error)
		}
	}
}

func TestSessionLostSendAck(t *testing.T) {
	c := fixtureSession(t, "opencode")
	h, err := startSession(t.Context(), c.Config)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	s := sessionServer{target: c.SessionTarget, h: h}
	client, server := net.Pipe()
	defer client.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.handle(server)
	}()
	q := SessionRequest{Owner: c.Owner, Run: c.Run, Method: "send-request", ClientRequestID: "a", Text: "same"}
	if err := json.NewEncoder(client).Encode(q); err != nil {
		t.Fatal(err)
	}
	// The pipe cannot deliver the reply until we read it. Drop it instead.
	for _, kind := range []string{"started", "user", "delta", "permission"} {
		select {
		case e := <-h.Events():
			if e.Kind != kind || (kind == "user") != (e.ClientRequestID == "a") {
				t.Fatal(e)
			}
			s.log.add(e)
		case <-time.After(5 * time.Second):
			t.Fatal("waiting for", kind)
		}
	}
	client.Close()
	<-done
	var watch SessionReply
	if err := s.dispatch(SessionRequest{Method: "watch"}, &watch); err != nil || len(watch.Events) != 4 || watch.Events[1].ClientRequestID != "a" {
		t.Fatal(watch, err)
	}
}

func TestIdleOnlyLegacyShim(t *testing.T) {
	target := SessionTarget{Owner: "a", Run: "b", Socket: filepath.Join(t.TempDir(), "s")}
	l, err := net.Listen("unix", target.Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		var q SessionRequest
		if json.NewDecoder(c).Decode(&q) != nil {
			return
		}
		reply := SessionReply{Owner: q.Owner, Run: q.Run}
		if q.Method != "send" && q.Method != "send-request" {
			reply.fail(harnesskit.ErrInvalid)
		}
		_ = json.NewEncoder(c).Encode(reply)
	}()
	if _, err := target.Call(t.Context(), SessionRequest{Method: "send-idle", Text: "hello"}); !errors.Is(err, harnesskit.ErrUnsupported) {
		t.Fatal(err)
	}
}

func TestSessionHistoryPageLargeReplay(t *testing.T) {
	c := fixtureSession(t, "opencode")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	trace := filepath.Join(c.Dir, "history-methods")
	if err := os.WriteFile(trace, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(c.Dir, "large-history"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- runSession(ctx, c) }()
	for {
		r, err := c.Call(ctx, SessionRequest{Method: "status"})
		if err == nil && r.State == "ready" {
			break
		}
		if ctx.Err() != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	cursor := ""
	expected := 300
	for {
		page, err := c.SessionTarget.HistoryPage(ctx, cursor)
		if err != nil || len(page.Events) == 0 || len(page.Events) > 50 {
			t.Fatal(len(page.Events), err)
		}
		expected -= len(page.Events)
		for i, e := range page.Events {
			if !strings.HasPrefix(e.Text, fmt.Sprintf("%d:", expected+i)) {
				t.Fatal("out of order", expected+i)
			}
		}
		cursor = page.Next
		if cursor == "" {
			break
		}
	}
	methods, err := os.ReadFile(trace)
	if err != nil || expected != 0 || strings.Count(string(methods), "session/load") != 1 {
		t.Fatal(expected, string(methods), err)
	}
	if _, err := c.Call(ctx, SessionRequest{Method: "unload"}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestHistoryPageLegacyShim(t *testing.T) {
	target := SessionTarget{Owner: "a", Run: "b", Socket: filepath.Join(t.TempDir(), "s")}
	ln, err := net.Listen("unix", target.Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for _, method := range []string{"history-page", "history", "history-page"} {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			var q SessionRequest
			if json.NewDecoder(c).Decode(&q) != nil || q.Method != method {
				c.Close()
				return
			}
			r := SessionReply{Owner: q.Owner, Run: q.Run}
			if method == "history" {
				r.Events = []harnesskit.Event{{Text: "old"}}
			} else {
				r.Paged = q.Cursor != ""
				r.fail(harnesskit.ErrInvalid)
			}
			json.NewEncoder(c).Encode(r)
			c.Close()
		}
	}()
	page, err := target.HistoryPage(t.Context(), "")
	if err != nil || len(page.Events) != 1 || page.Events[0].Text != "old" {
		t.Fatal(page, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err = target.HistoryPage(ctx, "bad"); !errors.Is(err, harnesskit.ErrInvalid) {
		t.Fatal(err)
	}
}
