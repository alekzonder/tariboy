package cli

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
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
	client    *rpckit.HTTPClient
	id        core.ThreadID
	out       io.Writer
	machine   bool
	notify    func(any)
	agentTurn *core.Thread
}

func threadStream(ctx context.Context, c config.Config, id, runID string, in io.Reader, out io.Writer, machine bool) error {
	if runID != "" {
		return attach(ctx, c, id, runID, in, out)
	}
	return observeThread(ctx, c, core.ThreadCursor{ID: id}, in, out, machine, nil)
}

func observeThread(ctx context.Context, c config.Config, cursor core.ThreadCursor, in io.Reader, out io.Writer, machine bool, notify func(any)) error {
	cl, err := remote.Client(c)
	if err != nil {
		return err
	}
	defer cl.Client.CloseIdleConnections()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	v := threadView{client: cl, id: core.ThreadID{ID: cursor.ID}, out: out, machine: machine, notify: notify}

	var lines chan string
	readErr := make(chan error, 1)
	for attempt := 0; ; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(500 * time.Millisecond):
			}
		}
		peer, err := rpckit.Dial(ctx, "ws"+strings.TrimPrefix(cl.URL, "http"), cl.Client, cl.Header, nil)
		if err != nil {
			if attempt == 0 || attempt >= 20 {
				return err
			}
			continue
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
		before := cursor
		err = v.follow(ctx, peer, &cursor, lines, readErr, attempt > 0)
		peer.Close()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !errors.Is(err, net.ErrClosed) && !errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		if cursor != before {
			attempt = 0
		}
		if attempt >= 20 {
			return err
		}
		if err := v.print(map[string]bool{"gap": true}, "Stream disconnected, checking for gaps"); err != nil {
			return err
		}
	}
}

func (v *threadView) follow(ctx context.Context, peer *rpckit.Peer, cursor *core.ThreadCursor, lines <-chan string, readErr <-chan error, reconnect bool) error {
	updates, stop, err := peer.Subscribe("core.thread.events")
	if err != nil {
		return err
	}
	defer stop()
	if err = peer.Call(ctx, "core.thread.watch", cursor, nil); err != nil {
		return err
	}
	first := true
	if v.notify == nil {
		if err = v.status(ctx, peer, reconnect); err != nil {
			return err
		}
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-peer.Done():
			return net.ErrClosed
		case err := <-readErr:
			return err
		case line := <-lines:
			if strings.TrimSpace(line) == "/exit" {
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
			if v.notify != nil {
				if first || b.Gap {
					if err := v.snapshot(ctx, peer, b); err != nil {
						return err
					}
				} else {
					v.notify(b)
				}
				first = false
				cursor.RunID, cursor.After = b.RunID, b.Seq
				continue
			}
			if b.Gap {
				if err := v.print(map[string]bool{"gap": true}, "Event gap, refreshing status and native history"); err != nil {
					return err
				}
				if err := v.status(ctx, peer, true); err != nil {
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
	if v.notify != nil {
		v.notify(line)
		return nil
	}
	if v.machine {
		return json.NewEncoder(v.out).Encode(data)
	}
	_, err := fmt.Fprintln(v.out, line)
	return err
}
func (v *threadView) status(ctx context.Context, peer *rpckit.Peer, recoverGap bool) error {
	var t core.Thread
	if err := peer.Call(ctx, "core.thread.get", v.id, &t); err != nil {
		return err
	}
	// A reconnect must never redirect pending input to a different iteration.
	if t.Agent != "" && v.agentTurn == nil {
		v.agentTurn = &t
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
	if t.RunID == "" {
		return v.print(map[string]bool{"history_unavailable": true}, "Native history unavailable")
	}
	if err := peer.Call(ctx, "core.thread.history", map[string]string{"id": v.id.ID, "run_id": t.RunID}, &history); err != nil {
		if e, ok := errors.AsType[*rpckit.Error](err); ok && e.Code == -32000 {
			return v.print(map[string]bool{"history_unavailable": true}, "Native history unavailable")
		}
		return err
	}
	if v.machine {
		return json.NewEncoder(v.out).Encode(map[string]any{"history": history})
	}
	if _, err := fmt.Fprintln(v.out, "Native history"); err != nil {
		return err
	}
	return v.events(history)
}

// Running shims from earlier versions only report choice IDs.
func permissionOptions(e harnesskit.Event) []harnesskit.PermissionOption {
	if len(e.Options) != 0 {
		return e.Options
	}
	for _, id := range e.Choices {
		e.Options = append(e.Options, harnesskit.PermissionOption{ID: id, Label: id})
	}
	return e.Options
}

func (v threadView) events(events []harnesskit.Event) error {
	for _, e := range events {
		text := e.Text
		switch {
		case e.PermissionID != "":
			text = fmt.Sprintf("\nPermission %s %s\n", e.PermissionID, cmp.Or(e.Category, e.Text))
			if len(e.Options) == 0 {
				text += fmt.Sprintf("Choices %q\n", e.Choices)
			} else {
				text += cmp.Or(e.Detail, "Tool details unavailable") + "\nChoices\n"
				for _, o := range e.Options {
					text += o.ID + " · " + o.Label + "\n"
				}
			}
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
	if args[0] == "/respond" {
		if len(args) != 3 {
			_, err := fmt.Fprintln(v.out, "Usage /respond REQUEST CHOICE")
			return err
		}
		return v.client.Call(ctx, "core.thread.respond", map[string]string{"id": v.id.ID, "permission": args[1], "choice": args[2]}, nil)
	}
	params := map[string]string{"id": v.id.ID}
	if t := v.agentTurn; t != nil {
		if t.RunID == "" || t.RequestID == "" {
			return harnesskit.ErrBusy
		}
		params["run_id"], params["request_id"] = t.RunID, t.RequestID
	}
	if strings.TrimSpace(line) == "/cancel" {
		return v.client.Call(ctx, "core.thread.cancel", params, nil)
	}
	params["text"] = line
	_, err := remote.SendThread(ctx, v.client, params)
	return err
}
