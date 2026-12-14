package modkit

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/plugins"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/testutil"
)

func TestRunRefusesNonPrivateSocketDir(t *testing.T) {
	t.Parallel()
	dir := testutil.ShortDir(t)
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var printed bytes.Buffer
	cfg := ServeConfig{Name: "demo", Socket: filepath.Join(dir, "m.sock"), Workdir: t.TempDir(), Handshake: &printed}
	err := Serve(context.Background(), testModule(), nil, cfg)
	if !errors.Is(err, ErrSocketDirNotPrivate) {
		t.Fatalf("run = %v, want ErrSocketDirNotPrivate", err)
	}
	if printed.Len() != 0 {
		t.Fatalf("printed %q before refusing", printed.String())
	}
	if _, err := net.Dial("unix", cfg.Socket); err == nil {
		t.Fatal("a socket was created in the open directory")
	}
	if _, err := os.Stat(cfg.Socket); err == nil {
		t.Fatal("socket file exists")
	}
}

func TestRunPrivateSocketDirGivesSocketMode0600(t *testing.T) {
	t.Parallel()
	// startRun puts the socket in a testutil.ShortDir directory, which is 0700.
	r, _ := startRun(t, t.TempDir(), nil)
	if fi, err := os.Stat(r.cfg.Socket); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket = %v, %v", fi, err)
	}
	if err := plugins.NewClient(r.cfg.Socket).Health(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.cancel()
	<-r.done
}

func TestFollowEventsHandlesProbeEventsOnce(t *testing.T) {
	fastFollow(t)
	expired := &CoreError{Status: 410, Code: modproto.CodeCursorExpired, Msg: "old"}
	core := &scriptedCore{fn: func(after int64, _ int) ([]modproto.Event, error) {
		switch {
		case after == 5:
			return nil, expired
		case after == 0:
			return []modproto.Event{ev(1), ev(2)}, nil
		}
		return nil, nil
	}}
	cur := &cursorStore{value: 5}
	var mu sync.Mutex
	var seen []int64
	stop := runFollow(t, core, cur, func(e modproto.Event) error {
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, e.Seq)
		return nil
	}, func() error { return nil })
	if !testutil.WaitFor(5*time.Second, func() bool { return cur.get() == 2 }) {
		t.Fatalf("cursor = %d", cur.get())
	}
	stop()
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 || seen[0] != 1 || seen[1] != 2 {
		t.Fatalf("seen = %v, want [1 2] once", seen)
	}
	core.mu.Lock()
	defer core.mu.Unlock()
	if core.calls[0] != 5 || core.calls[1] != 0 || core.calls[2] != 2 {
		t.Fatalf("calls = %v, want 5, the probe 0, then 2 without a second read from 0", core.calls)
	}
}
