package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/alekzonder/tariboy/next/internal/cli/remote"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/libs/rpckit/sdk"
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
	ctx, stop := context.WithCancelCause(parent)
	defer stop(nil)
	client, err := remote.Connection(ctx, c)
	if err != nil {
		return err
	}
	fd := -1
	if f, ok := in.(*os.File); ok {
		fd = int(f.Fd())
	}
	cols, rows := size(fd)
	var ws *sdk.Terminal
	if runID == "" {
		ws, err = client.Terminal(ctx, id, cols, rows)
	} else {
		ws, err = client.ThreadTerminal(ctx, id, runID, cols, rows)
	}
	if err != nil {
		if os.Getenv("TARIBOY_RPC_URL") == "" {
			return fmt.Errorf("terminal unavailable, check tariboy daemon status or run tariboy daemon start: %w", err)
		}
		return err
	}
	defer ws.Close()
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
		data, err := ws.Read(ctx)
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

func forwardInput(ctx context.Context, stop context.CancelCauseFunc, ws *sdk.Terminal, in io.Reader) {
	buf := make([]byte, 32<<10)
	for ctx.Err() == nil {
		n, err := in.Read(buf)
		data, _, detach := bytes.Cut(buf[:n], []byte{0x1d})
		if len(data) > 0 {
			if writeErr := ws.Write(ctx, data); writeErr != nil {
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

func resize(ctx context.Context, ws *sdk.Terminal, fd int) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGWINCH)
	defer signal.Stop(ch)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ch:
			cols, rows := size(fd)
			if ws.Resize(ctx, cols, rows) != nil {
				return
			}
		}
	}
}
