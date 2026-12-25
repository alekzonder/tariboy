package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"syscall"

	"github.com/alekzonder/tariboy/next/internal/cli/remote"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/charmbracelet/x/ansi"
	"github.com/coder/websocket"
	"golang.org/x/term"
)

func size(fd int) (int, int) {
	cols, rows, err := term.GetSize(fd)
	if err != nil || cols <= 0 || rows <= 0 {
		return 80, 24
	}
	return cols, rows
}

func attach(parent context.Context, c config.Config, id, runID string, in io.Reader, out io.Writer) error {
	client, err := remote.Client(c)
	if err != nil {
		return err
	}
	u, err := url.Parse(client.URL)
	if err != nil {
		return err
	}
	fd := -1
	if f, ok := in.(*os.File); ok {
		fd = int(f.Fd())
	}
	cols, rows := size(fd)
	u.Path = "/terminal"
	u.RawQuery = fmt.Sprintf("id=%s&cols=%d&rows=%d", url.QueryEscape(id), cols, rows)
	if runID != "" {
		u.RawQuery += "&run_id=" + url.QueryEscape(runID)
	}
	if u.Scheme == "https" {
		u.Scheme = "wss"
	} else {
		u.Scheme = "ws"
	}
	ctx, stop := context.WithCancelCause(parent)
	defer stop(nil)
	ws, _, err := websocket.Dial(ctx, u.String(), &websocket.DialOptions{HTTPClient: client.Client, HTTPHeader: client.Header})
	if err != nil {
		if os.Getenv("TARIBOY_RPC_URL") == "" {
			return fmt.Errorf("terminal unavailable, check tariboy daemon status or run tariboy daemon start: %w", err)
		}
		return err
	}
	defer ws.CloseNow()
	if term.IsTerminal(fd) {
		old, err := term.MakeRaw(fd)
		if err != nil {
			return err
		}
		defer term.Restore(fd, old)
		go resize(ctx, ws, fd)
	}
	if f, ok := out.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		// Ctrl+] cuts the stream before tmux can restore its scroll region and input modes.
		defer io.WriteString(out, ansi.ResetModeMouseNormal+ansi.ResetModeMouseButtonEvent+
			ansi.ResetModeMouseAnyEvent+ansi.ResetModeMouseExtSgr+ansi.ResetModeFocusEvent+
			ansi.ResetModeBracketedPaste+ansi.ResetModeCursorKeys+ansi.KeypadNumericMode+
			ansi.ResetStyle+ansi.ShowCursor+ansi.SetTopBottomMargins(0, 0)+ansi.ResetModeAltScreenSaveCursor)
	}
	go forwardInput(ctx, stop, ws, in)
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			if errors.Is(context.Cause(ctx), errDetached) || websocket.CloseStatus(err) == websocket.StatusNormalClosure {
				return nil
			}
			if ctx.Err() != nil {
				return context.Cause(ctx)
			}
			return err
		}
		if _, err := out.Write(data); err != nil {
			return err
		}
	}
}

var errDetached = errors.New("detached")

func forwardInput(ctx context.Context, stop context.CancelCauseFunc, ws *websocket.Conn, in io.Reader) {
	buf := make([]byte, 32<<10)
	for ctx.Err() == nil {
		n, err := in.Read(buf)
		data, _, detach := bytes.Cut(buf[:n], []byte{0x1d})
		if len(data) > 0 {
			if writeErr := ws.Write(ctx, websocket.MessageBinary, data); writeErr != nil {
				stop(writeErr)
				return
			}
		}
		if detach {
			stop(errDetached)
			return
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				stop(err)
			}
			return
		}
	}
}

func resize(ctx context.Context, ws *websocket.Conn, fd int) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGWINCH)
	defer signal.Stop(ch)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ch:
			cols, rows := size(fd)
			data, _ := json.Marshal(map[string]int{"cols": cols, "rows": rows})
			if ws.Write(ctx, websocket.MessageText, data) != nil {
				return
			}
		}
	}
}
