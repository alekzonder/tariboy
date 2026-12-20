package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/alekzonder/tariboy/next/internal/cli/output"
	dk "github.com/alekzonder/tariboy/next/libs/diagnostickit"
	op "github.com/alekzonder/tariboy/next/libs/operationkit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

type observer struct {
	Options
	client        *rpckit.HTTPClient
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
		o.id = p["id"].(int64)
		o.after, _ = p["after"].(int64)
		limit, _ := p["limit"].(int)
		return o.logs(ctx, limit)
	case "operation.follow":
		o.follow = true
		o.id = p["id"].(int64)
	default:
		req := map[string]any{"method": b.Method, "params": p}
		if b.Method == "core.module.install" {
			digest, err := approve(ctx, o.client, p, in, o.progress)
			if err != nil {
				return err
			}
			req["digest"] = digest
		}
		var start struct {
			ID int64 `json:"operation_id"`
		}
		if err := o.client.Call(ctx, "daemon.operation.start", req, &start); err != nil {
			if _, ok := errors.AsType[*rpckit.Error](err); ok {
				return err
			}
			return dk.New("operation.unconfirmed", "Unable to confirm operation start").WithHint("Check tariboy operation list before retrying.").WithCause(err)
		}
		if o.Detach {
			return o.enc.Encode(start)
		}
		o.id = start.ID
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

const inspect = "daemon.operation.inspect"

var errFinished = errors.New("operation finished")

func (o *observer) observe(ctx context.Context) (op.Operation, error) {
	params := map[string]int64{"id": o.id}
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
		err := watch(ctx, o.client, inspect, params, receive)
		if received != nil {
			break
		}
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		if _, ok := errors.AsType[*rpckit.Error](err); ok {
			return result, err
		}
		// A broken watch may have lost the terminal notification. Reconcile before resubscribing.
		var data json.RawMessage
		if err := o.client.Call(ctx, inspect, params, &data); err != nil {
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
	if err := o.client.Call(ctx, inspect, map[string]int64{"id": o.id}, &current); err != nil {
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

func (o *observer) read(ctx context.Context, until int64, limit int, emit func(op.Event) error) error {
	for o.after < until {
		var events []op.Event
		params := map[string]any{"id": o.id, "after": o.after, "limit": limit}
		if err := o.client.Call(ctx, "daemon.operation.logs", params, &events); err != nil {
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
