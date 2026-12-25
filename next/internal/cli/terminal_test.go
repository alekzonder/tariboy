package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/coder/websocket"
	"github.com/creack/pty"
)

func TestAttach(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "attach-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	c := config.Config{RuntimeDir: dir}
	t.Setenv("TARIBOY_RPC_URL", "")
	l, err := net.Listen("unix", c.Socket())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	h := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path != "/terminal" || q.URL.Query().Get("id") != "thread_a" || q.URL.Query().Get("run_id") != "run_a" || q.URL.Query().Get("cols") != "80" {
			http.NotFound(w, q)
			return
		}
		ws, err := websocket.Accept(w, q, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		typ, msg, err := ws.Read(ctx)
		if err != nil || typ != websocket.MessageBinary || string(msg) != "input" {
			return
		}
		ws.Write(ctx, websocket.MessageBinary, []byte("output"))
		ws.Close(websocket.StatusNormalClosure, "")
	})}
	defer h.Close()
	go h.Serve(l)
	var out bytes.Buffer
	if err := attach(ctx, c, "thread_a", "run_a", strings.NewReader("input"), &out); err != nil || out.String() != "output" {
		t.Fatal(err, &out)
	}
}

func TestAttachRejectsText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("id") != "iter_a" || r.URL.Query().Has("run_id") {
			t.Error("unexpected iteration target", r.URL)
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.CloseNow()
		ws.Write(r.Context(), websocket.MessageText, []byte("unexpected"))
		ws.Close(websocket.StatusNormalClosure, "")
	}))
	defer srv.Close()
	t.Setenv("TARIBOY_RPC_URL", srv.URL+"/rpc")
	c := config.Config{Mode: "local", Listen: srv.Listener.Addr().String()}
	var out bytes.Buffer
	if err := attach(t.Context(), c, "iter_a", "", strings.NewReader(""), &out); err == nil || out.Len() != 0 {
		t.Fatal("accepted non-binary terminal output", err)
	}
}

func TestAttachResizeAndDetach(t *testing.T) {
	master, slave, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	defer slave.Close()
	if err := pty.Setsize(master, &pty.Winsize{Rows: 25, Cols: 90}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	disconnected := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(disconnected)
		if r.URL.Query().Get("cols") != "90" || r.URL.Query().Get("rows") != "25" {
			t.Error("wrong initial size", r.URL)
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.CloseNow()
		if err := pty.Setsize(master, &pty.Winsize{Rows: 40, Cols: 120}); err != nil {
			t.Error(err)
			return
		}
		typ, b, err := ws.Read(ctx)
		var size struct{ Cols, Rows int }
		if err != nil || typ != websocket.MessageText || json.Unmarshal(b, &size) != nil || size.Cols != 120 || size.Rows != 40 {
			t.Errorf("resize %q: %v", b, err)
			return
		}
		if _, err := master.Write([]byte{0x1d}); err != nil {
			t.Error(err)
		}
		for err == nil {
			typ, _, err = ws.Read(ctx)
			if err == nil && typ == websocket.MessageBinary {
				t.Error("forwarded local detach key")
			}
		}
	}))
	defer srv.Close()
	t.Setenv("TARIBOY_RPC_URL", srv.URL+"/rpc")
	c := config.Config{Mode: "local", Listen: srv.Listener.Addr().String()}
	done := make(chan error, 1)
	go func() { done <- attach(ctx, c, "abc", "", slave, io.Discard) }()
	// The resize subscription is installed after the WebSocket handshake.
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			<-disconnected
			return
		case <-tick.C:
			if err := syscall.Kill(os.Getpid(), syscall.SIGWINCH); err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}
