package transport

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
)

type terminal interface {
	Attach(context.Context, string, int, int) (net.Conn, error)
	Resize(context.Context, string, int, int) error
}

type threadTerminal interface {
	Attach(context.Context, string, string, int, int) (net.Conn, error)
	Resize(context.Context, string, string, int, int) error
}

func terminalTarget(id, run string) bool {
	return id != "" && strings.HasPrefix(id, "thread_") == (run != "")
}

type size struct {
	Cols int `json:"cols"`
	Rows int `json:"rows"`
}

func (d size) valid() bool { return d.Cols > 0 && d.Rows > 0 && d.Cols <= 65535 && d.Rows <= 65535 }

func (s *Server) stream(w http.ResponseWriter, q *http.Request, check func(bool) bool) {
	args := q.URL.Query()
	id, run := args.Get("id"), args.Get("run_id")
	cols, _ := strconv.Atoi(args.Get("cols"))
	rows, _ := strconv.Atoi(args.Get("rows"))
	if !terminalTarget(id, run) || !(size{cols, rows}).valid() {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	ws, err := websocket.Accept(w, q, s.access.wsOptions())
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(64 << 10)
	ctx, cancel := context.WithCancel(q.Context())
	defer cancel()
	if !check(false) {
		return
	}
	var conn net.Conn
	var resize func(context.Context, string, int, int) error
	if run != "" {
		conn, err = s.threadTerminal.Attach(ctx, id, run, cols, rows)
		resize = func(ctx context.Context, id string, cols, rows int) error {
			return s.threadTerminal.Resize(ctx, id, run, cols, rows)
		}
	} else {
		conn, err = s.terminal.Attach(ctx, id, cols, rows)
		resize = s.terminal.Resize
	}
	if err != nil {
		ws.Close(websocket.StatusPolicyViolation, "terminal unavailable")
		return
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	go func() {
		defer cancel()
		buf := make([]byte, 32<<10)
		for {
			n, err := conn.Read(buf)
			if !check(false) {
				return
			}
			if n > 0 {
				write, done := context.WithTimeout(ctx, 5*time.Second)
				sendErr := ws.Write(write, websocket.MessageBinary, buf[:n])
				done()
				if sendErr != nil {
					return
				}
			}
			if err == io.EOF {
				ws.Close(websocket.StatusNormalClosure, "terminal exited")
			}
			if err != nil {
				return
			}
		}
	}()
	for {
		typ, msg, err := ws.Read(ctx)
		if err != nil || !check(true) {
			return
		}
		if typ == websocket.MessageText {
			var d size
			if json.Unmarshal(msg, &d) != nil || !d.valid() || resize(ctx, id, d.Cols, d.Rows) != nil {
				return
			}
			continue
		}
		if conn.SetWriteDeadline(time.Now().Add(5*time.Second)) != nil {
			return
		}
		if _, err := conn.Write(msg); err != nil {
			return
		}
	}
}
