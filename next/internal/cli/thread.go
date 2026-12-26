package cli

import (
	"bufio"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/cli/remote"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/alekzonder/tariboy/next/libs/rpckit/sdk"
	api "github.com/alekzonder/tariboy/next/sdk/go/core"
)

type threadView struct {
	client      api.CoreThreadClient
	config      config.Config
	id          string
	out         io.Writer
	machine     bool
	notify      func(any)
	agentTurn   *core.Thread
	historyAt   time.Time
	deferred    *core.Thread
	inputPrefix string
}

func threadStream(ctx context.Context, c config.Config, id, runID string, in io.Reader, out io.Writer, machine bool) error {
	if runID != "" {
		return attach(ctx, c, id, runID, in, out)
	}
	return (threadView{out: out, machine: machine}).observe(ctx, c, core.ThreadCursor{ID: id}, in)
}

func (v threadView) observe(ctx context.Context, c config.Config, cursor core.ThreadCursor, in io.Reader) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	conn, err := remote.Connection(ctx, c)
	if err != nil {
		return err
	}
	v.client, v.config, v.id = api.NewClient(conn).Core.Thread, c, cursor.ID

	var lines chan string
	readErr := make(chan error, 1)
	for attempt := 0; ; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(500 * time.Millisecond):
			}
			if err := remote.Reconnect(ctx, c, conn); err != nil {
				if attempt >= 20 {
					return err
				}
				continue
			}
		}
		if in != nil && lines == nil {
			fmt.Fprintln(v.out, "Enter a message, /respond REQUEST CHOICE, /cancel or /exit")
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
		err = v.follow(ctx, &cursor, lines, readErr, attempt > 0)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !errors.Is(err, net.ErrClosed) && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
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

type threadBatch = rpckit.Batch[api.CoreThreadWatchEvent]

func (v *threadView) follow(ctx context.Context, cursor *core.ThreadCursor, lines <-chan string, readErr <-chan error, reconnect bool) error {
	ctx, fail := context.WithCancelCause(ctx)
	defer fail(nil)
	updates := make(chan any, 16)
	end := enqueue[sdk.StreamEnd](updates, fail)
	ctx = sdk.WithStreamDisconnect(ctx, func(err error) { end(sdk.StreamEnd{Error: err}) })
	pos := rpckit.Cursor{Generation: cursor.RunID, After: cursor.After}
	stop, err := v.client.StreamWatch(ctx, api.CoreThreadWatchParams{Id: v.id}, pos, enqueue[threadBatch](updates, fail), end)
	if err != nil {
		return err
	}
	defer stop()
	var initial *threadSnapshot
	if v.notify != nil {
		// A quiet stream need not publish a batch. Keep this read for merging the first replay.
		s, err := v.snapshot(ctx, core.ThreadBatch{RunID: cursor.RunID, Seq: cursor.After})
		if err != nil {
			return err
		}
		initial = &s
		if len(updates) == 0 {
			v.notify(s)
		}
	} else if err := v.status(ctx, reconnect); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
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
			if end, ok := data.(sdk.StreamEnd); ok {
				// A failed shim poll ends this stream instead of closing the shared socket.
				if e, ok := errors.AsType[*rpckit.Error](end.Error); ok && e.Code == -32000 {
					return net.ErrClosed
				}
				return end.Error
			}
			page := data.(threadBatch)
			events, err := displayResult[[]harnesskit.Event](page.Events, nil)
			if err != nil {
				return err
			}
			b := core.ThreadBatch{RunID: page.Generation, Seq: page.Seq, Gap: page.Gap, Events: events}
			if err := v.applyBatch(ctx, b, initial); err != nil {
				return err
			}
			initial = nil
			cursor.RunID, cursor.After = b.RunID, b.Seq
		}
	}
}

func turnFinished(b core.ThreadBatch, t *core.Thread) bool {
	return t != nil && b.RunID == t.RunID && slices.ContainsFunc(b.Events, func(e harnesskit.Event) bool {
		return (t.RequestID == "" || e.RequestID == t.RequestID) && (e.Kind == "done" || e.Kind == "error")
	})
}

func (v *threadView) applyBatch(ctx context.Context, b core.ThreadBatch, initial *threadSnapshot) error {
	if v.notify != nil {
		resume := turnFinished(b, v.deferred)
		switch {
		case !resume && !b.Gap && initial != nil && initial.thread.RunID == b.RunID:
			initial.batch = b
			v.notify(*initial)
		case resume || b.Gap || initial != nil:
			s, err := v.snapshot(ctx, b)
			if err != nil {
				return err
			}
			v.notify(s)
		default:
			v.notify(b)
		}
		return nil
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
		return json.NewEncoder(v.out).Encode(struct {
			ID string `json:"id"`
			core.ThreadBatch
		}{v.id, b})
	}
	return v.events(b.Events)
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

func (v *threadView) status(ctx context.Context, recoverGap bool) error {
	t, err := v.get(ctx)
	if err != nil {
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
	if t.RunID == "" {
		return v.print(map[string]bool{"history_unavailable": true}, "Native history unavailable")
	}
	history, err := v.history(ctx, t.RunID)
	if err != nil {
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
		// The attached terminal already echoed this client's input.
		if v.inputPrefix != "" && e.Kind == "user" && strings.HasPrefix(e.ClientRequestID, v.inputPrefix) {
			continue
		}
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

func (v *threadView) input(ctx context.Context, line string) error {
	args := strings.Fields(line)
	if len(args) == 0 {
		return nil
	}
	if err := remote.ValidateWorkspace(ctx, v.config); err != nil {
		return err
	}
	if args[0] == "/respond" {
		if len(args) != 3 {
			_, err := fmt.Fprintln(v.out, "Usage /respond REQUEST CHOICE")
			return err
		}
		_, err := v.client.Respond(ctx, api.CoreThreadRespondParams{Id: v.id, Permission: args[1], Choice: args[2]})
		return err
	}
	params := api.CoreThreadSendParams{Id: v.id, Text: line}
	if t := v.agentTurn; t != nil {
		if t.RunID == "" || t.RequestID == "" {
			return harnesskit.ErrBusy
		}
		params.RunId, params.RequestId = &t.RunID, &t.RequestID
	}
	if strings.TrimSpace(line) == "/cancel" {
		_, err := v.client.Cancel(ctx, api.CoreThreadCancelParams{Id: v.id, RunId: params.RunId, RequestId: params.RequestId})
		return err
	}
	if v.inputPrefix == "" {
		v.inputPrefix = rand.Text() + "/"
	}
	id := v.inputPrefix + rand.Text()
	params.ClientRequestId = &id
	_, err := v.client.Send(ctx, params)
	return remote.ThreadSendError(err)
}
