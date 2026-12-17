package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/cli/remote"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

type threadView struct {
	client  *rpckit.HTTPClient
	id      core.ThreadID
	out     io.Writer
	machine bool
}

func threadStream(ctx context.Context, c config.Config, id string, in io.Reader, out io.Writer, machine bool) error {
	cl, err := remote.Client(c)
	if err != nil {
		return err
	}
	defer cl.Client.CloseIdleConnections()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	v := threadView{cl, core.ThreadID{ID: id}, out, machine}
	cursor := core.ThreadCursor{ID: id}
	var lines chan string
	readErr := make(chan error, 1)
	for reconnect := false; ; reconnect = true {
		peer, err := v.connect(ctx, reconnect)
		if err != nil {
			return err
		}
		if in != nil && lines == nil {
			fmt.Fprintln(out, "Enter a message, /respond REQUEST CHOICE, /cancel or /exit")
			lines = make(chan string)
			go func() {
				scanner := bufio.NewScanner(in)
				scanner.Buffer(nil, rpckit.MaxMessageSize)
				for scanner.Scan() {
					select {
					case lines <- scanner.Text():
					case <-ctx.Done():
						return
					}
				}
				readErr <- scanner.Err()
			}()
		}
		err = v.follow(ctx, peer, &cursor, lines, readErr, reconnect)
		peer.Close()
		if !errors.Is(err, errStreamLost) {
			return err
		}
	}
}

var errStreamLost = errors.New("thread stream disconnected")

func (v threadView) connect(ctx context.Context, reconnect bool) (*rpckit.Peer, error) {
	for attempt := 0; ; attempt++ {
		cl := v.client
		peer, err := rpckit.Dial(ctx, "ws"+strings.TrimPrefix(cl.URL, "http"), cl.Client, cl.Header, nil)
		if err == nil {
			return peer, nil
		}
		if !reconnect || attempt >= 20 {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (v threadView) follow(ctx context.Context, peer *rpckit.Peer, cursor *core.ThreadCursor, lines <-chan string, readErr <-chan error, reconnect bool) error {
	updates, stop, err := peer.Subscribe("core.thread.events")
	if err != nil {
		return err
	}
	defer stop()
	if err = peer.Call(ctx, "core.thread.watch", cursor, nil); err != nil {
		return err
	}
	if err = v.status(ctx, reconnect); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-peer.Done():
			if err := v.print(map[string]bool{"gap": true}, "Stream disconnected, checking for gaps"); err != nil {
				return err
			}
			return errStreamLost
		case err := <-readErr:
			return err
		case line := <-lines:
			if line == "/exit" {
				return nil
			}
			if err := v.input(ctx, line); err != nil {
				if _, err = fmt.Fprintln(v.out, execution(options{}, err)); err != nil {
					return err
				}
			}
		case data := <-updates:
			var b core.ThreadBatch
			if err := json.Unmarshal(data, &b); err != nil {
				return err
			}
			if b.Gap {
				if err := v.print(map[string]bool{"gap": true}, "Event gap, refreshing status and native history"); err != nil {
					return err
				}
				if err := v.status(ctx, true); err != nil {
					return err
				}
			}
			if v.machine {
				err = json.NewEncoder(v.out).Encode(data)
			} else {
				err = v.events(b.Events)
			}
			if err != nil {
				return err
			}
			cursor.RunID, cursor.After = b.RunID, b.Seq
		}
	}
}

func (v threadView) print(data any, line string) error {
	if v.machine {
		return json.NewEncoder(v.out).Encode(data)
	}
	_, err := fmt.Fprintln(v.out, line)
	return err
}
func (v threadView) status(ctx context.Context, recoverGap bool) error {
	var t core.Thread
	if err := v.client.Call(ctx, "core.thread.get", v.id, &t); err != nil {
		return err
	}
	if err := v.print(t, strings.TrimSpace(t.Status+" "+t.Reason)); err != nil {
		return err
	}
	if !v.machine {
		if err := v.events(t.Permissions); err != nil {
			return err
		}
	}
	if !recoverGap {
		return nil
	}
	var history []harnesskit.Event
	if t.RunID == "" || v.client.Call(ctx, "core.thread.history", map[string]string{"id": v.id.ID, "run_id": t.RunID}, &history) != nil {
		return v.print(map[string]bool{"history_unavailable": true}, "Native history unavailable")
	}
	if v.machine {
		return json.NewEncoder(v.out).Encode(map[string]any{"history": history})
	}
	if _, err := fmt.Fprintln(v.out, "Native history"); err != nil {
		return err
	}
	return v.events(history)
}

func (v threadView) events(events []harnesskit.Event) error {
	for _, e := range events {
		text := e.Text
		switch {
		case e.PermissionID != "":
			text = fmt.Sprintf("\nPermission %s %s\nChoices %q\n", e.PermissionID, e.Text, e.Choices)
		case e.Kind != "delta":
			text = fmt.Sprintf("\n[%s] %s %s\n", e.Kind, e.Status, e.Text)
		}
		if _, err := io.WriteString(v.out, strings.Map(func(r rune) rune {
			if r != '\n' && !unicode.IsPrint(r) {
				return '?'
			}
			return r
		}, text)); err != nil {
			return err
		}
	}
	return nil
}

func (v threadView) input(ctx context.Context, line string) error {
	args := strings.Fields(line)
	if len(args) == 0 {
		return nil
	}
	if line == "/cancel" {
		return v.client.Call(ctx, "core.thread.cancel", v.id, nil)
	}
	if args[0] == "/respond" {
		if len(args) != 3 {
			_, err := fmt.Fprintln(v.out, "Usage /respond REQUEST CHOICE")
			return err
		}
		return v.client.Call(ctx, "core.thread.respond", map[string]string{"id": v.id.ID, "permission": args[1], "choice": args[2]}, nil)
	}
	return remote.SendThread(ctx, v.client, core.ThreadSend{ID: v.id.ID, Text: line})
}
