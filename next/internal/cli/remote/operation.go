package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/alekzonder/tariboy/next/internal/cli/output"
	"github.com/alekzonder/tariboy/next/internal/config"
	dk "github.com/alekzonder/tariboy/next/libs/diagnostickit"
	op "github.com/alekzonder/tariboy/next/libs/operationkit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/alekzonder/tariboy/next/libs/rpckit/sdk"
	"github.com/alekzonder/tariboy/next/sdk/go/core"
)

type observer struct {
	Options
	client        *commandClient
	conn          *sdk.Connection
	config        config.Config
	params        func(map[string]any) (json.RawMessage, error)
	out, progress io.Writer
	enc           *output.Encoder
	id, after     int64
	follow, seen  bool
}

type OperationError struct {
	Operation op.Operation
	Cause     error
}

func (e *OperationError) Error() string { return "operation observation failed" }
func (e *OperationError) Unwrap() error { return e.Cause }

func (o *observer) run(ctx context.Context, b Binding, p map[string]any, in io.Reader) error {
	switch b.Definition.Path {
	case "operation.logs":
		var params core.DaemonOperationLogsParams
		if err := decodeParams(p, &params); err != nil {
			return err
		}
		o.id = params.Id
		if params.After != nil {
			o.after = *params.After
		}
		if params.Limit != nil {
			return o.logs(ctx, *params.Limit)
		}
		return o.logs(ctx, 0)
	case "operation.follow":
		var params core.DaemonOperationInspectParams
		if err := decodeParams(p, &params); err != nil {
			return err
		}
		o.id = params.Id
		o.follow = true
	default:
		start, err := o.start(ctx, b, p, in)
		if err != nil {
			return err
		}
		if o.Detach {
			return o.enc.Encode(start)
		}
		o.id = start.OperationId
	}
	if !o.Machine {
		fmt.Fprintf(o.progress, "Operation #%d\n", o.id)
	}
	result, err := o.observe(ctx)
	if err != nil || result.Status != "succeeded" {
		return &OperationError{Operation: result, Cause: err}
	}
	if o.Machine && o.follow {
		return o.enc.Encode(result)
	}
	return o.enc.Encode(result.Result)
}

func (o *observer) start(ctx context.Context, b Binding, p map[string]any, in io.Reader) (core.DaemonOperationStartResult, error) {
	var start core.DaemonOperationStartResult
	req := core.DaemonOperationStartParams{Method: b.Method}
	if b.Method == "core.module.install" {
		digest, err := o.approve(ctx, p, in, o.progress)
		if err != nil {
			return start, err
		}
		req.Digest = &digest
	}
	var err error
	req.Params, err = o.params(p)
	if err != nil {
		return start, err
	}
	if o.conn == nil {
		err = o.client.Call(ctx, "daemon.operation.start", req, &start)
	} else {
		if err := ValidateWorkspace(ctx, o.config); err != nil {
			return start, err
		}
		start, err = core.NewClient(o.conn).Daemon.Operation.Start(ctx, req)
	}
	if err != nil || start.OperationId <= 0 {
		if _, ok := errors.AsType[*rpckit.Error](err); ok || sdkRejected(err) {
			return start, err
		}
		return start, dk.New("operation.unconfirmed", "Unable to confirm operation start").WithHint("Check tariboy operation list before retrying.").WithCause(err)
	}
	return start, nil
}

const inspect = "daemon.operation.inspect"

var errFinished = errors.New("operation finished")

func (o *observer) observe(ctx context.Context) (op.Operation, error) {
	params := core.DaemonOperationInspectParams{Id: o.id}
	result := op.Operation{ID: o.id}
	var received error
	receive := func(data json.RawMessage) error {
		var current op.Operation
		if json.Unmarshal(data, &current) != nil || current.ID != o.id {
			received = errors.New("invalid operation snapshot")
			return received
		}
		result = current
		received = o.update(ctx, current)
		return received
	}
	for {
		err := o.watch(ctx, params, receive)
		if received != nil {
			break
		}
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		if _, ok := errors.AsType[*rpckit.Error](err); ok || sdkRejected(err) {
			return result, err
		}
		// A broken watch may have lost the terminal notification. Reconcile before resubscribing.
		if o.conn == nil {
			o.client = observeCommand(ctx, o.config, o.client.HTTPClient)
		} else if errors.Is(err, net.ErrClosed) {
			if err := Reconnect(ctx, o.config, o.conn); err != nil {
				return result, err
			}
		}
		var data json.RawMessage
		if err := o.inspect(ctx, &data); err != nil {
			return result, err
		}
		if receive(data) != nil {
			break
		}
		select {
		case <-ctx.Done():
			return result, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	if received == errFinished {
		return result, nil
	}
	return result, received
}

func (o *observer) watch(ctx context.Context, params core.DaemonOperationInspectParams, receive func(json.RawMessage) error) error {
	if o.conn == nil {
		return watch(ctx, o.client, inspect, params, receive)
	}
	return watchSDK(ctx, core.NewClient(o.conn).Daemon.Operation.WatchInspect, params, func(result core.DaemonOperationInspectResult) error {
		raw, err := json.Marshal(result)
		if err != nil {
			return err
		}
		return receive(raw)
	})
}

func (o *observer) inspect(ctx context.Context, dst any) error {
	params := core.DaemonOperationInspectParams{Id: o.id}
	if o.conn == nil {
		return o.client.Call(ctx, inspect, params, dst)
	}
	result, err := core.NewClient(o.conn).Daemon.Operation.Inspect(ctx, params)
	if err != nil {
		return err
	}
	return convert(result, dst)
}

func (o *observer) update(ctx context.Context, current op.Operation) error {
	active := current.Status == "running" || current.Status == "queued"
	if o.follow && !o.seen {
		o.seen = true
		o.after = current.Seq
		if active {
			if o.Machine {
				return o.enc.Encode(current)
			}
			_, err := fmt.Fprintln(o.progress, current.Status, clean(current.Stage))
			return err
		}
	}
	if err := o.read(ctx, current.Seq, 0, func(e op.Event) error {
		// The final diagnostic carries the error, hint and request ID. Keep the event in logs.
		if !o.Machine && !o.Debug && e.Level == "ERROR" {
			return nil
		}
		if !o.Machine {
			return o.print(o.progress, e)
		}
		if o.follow {
			return o.enc.Encode(e)
		}
		return nil
	}); err != nil {
		return err
	}
	if active {
		return nil
	}
	if !o.Machine && !current.Finished.IsZero() && !current.Created.IsZero() {
		fmt.Fprintln(o.progress, clean(current.Status), current.Finished.Sub(current.Created).Round(time.Microsecond))
	}
	return errFinished
}

func (o *observer) logs(ctx context.Context, limit int) error {
	var current op.Operation
	if err := o.inspect(ctx, &current); err != nil {
		return err
	}
	if o.after < 0 || limit < 0 {
		return dk.New("invalid_parameters", "Expected nonnegative --after and --limit")
	}
	events := []op.Event{}
	err := o.read(ctx, current.Seq, limit, func(e op.Event) error {
		if !o.Machine {
			return o.print(o.out, e)
		}
		events = append(events, e)
		return nil
	})
	if err != nil || !o.Machine {
		return err
	}
	return o.enc.Encode(events)
}

func (o *observer) page(ctx context.Context, limit int) ([]op.Event, error) {
	var events []op.Event
	params := core.DaemonOperationLogsParams{Id: o.id, After: &o.after, Limit: &limit}
	if o.conn == nil {
		err := o.client.Call(ctx, "daemon.operation.logs", params, &events)
		return events, err
	}
	result, err := core.NewClient(o.conn).Daemon.Operation.Logs(ctx, params)
	if err != nil {
		return nil, err
	}
	err = convert(result, &events)
	return events, err
}

func (o *observer) read(ctx context.Context, until int64, limit int, emit func(op.Event) error) error {
	for o.after < until {
		events, err := o.page(ctx, limit)
		if err != nil {
			return err
		}
		if len(events) == 0 {
			return errors.New("incomplete operation logs")
		}
		for _, e := range events {
			if e.Seq <= o.after || e.OperationID != o.id {
				return errors.New("invalid operation event")
			}
			o.after = e.Seq
			if o.visible(e.Level) {
				if err := emit(e); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (o *observer) visible(level string) bool {
	switch level {
	case "DEBUG":
		return o.Debug
	case "VERBOSE":
		return o.Verbose || o.Debug
	}
	return true
}

func clean(s string) string { return dk.New("progress", s).Message }

func (o *observer) print(w io.Writer, e op.Event) error {
	line := clean(e.Message)
	if o.Verbose || o.Debug {
		if e.Stage != "" && e.Stage != e.Message {
			line = clean(e.Stage) + " " + line
		}
		line = fmt.Sprintf("%d %s %s", e.Seq, clean(e.Level), line)
	} else if e.Level == "WARN" || e.Level == "ERROR" {
		line = e.Level + " " + line
	}
	if e.Total > 0 {
		line += fmt.Sprintf(" %d/%d", e.Current, e.Total)
	}
	if e.Duration > 0 {
		line += " " + e.Duration.Round(time.Microsecond).String()
	}
	_, err := fmt.Fprintln(w, line)
	return err
}
