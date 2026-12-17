package cli

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/coder/websocket"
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
		if q.URL.Path != "/terminal" || q.URL.Query().Get("id") != "abc" || q.URL.Query().Get("cols") != "80" {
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
	if err := attach(ctx, c, "abc", strings.NewReader("input"), &out); err != nil || out.String() != "output" {
		t.Fatal(err, &out)
	}
}
