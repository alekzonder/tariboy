package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"text/tabwriter"
	"time"

	"github.com/alekzonder/tariboy/internal/apierror"
	"github.com/alekzonder/tariboy/internal/core/client"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/operatorproto"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const operationPollInterval = 300 * time.Millisecond

func operationCall[T any](call Caller, method, route string, body any) (T, error) {
	var out T
	raw, err := call.Call(method, route, body)
	if err != nil {
		return out, err
	}
	return out, json.Unmarshal(raw, &out)
}

// followOperation prints the log of operation id from its start to out until
// the operation ends, and returns the finished operation. With follow false
// it prints the log written so far and returns.
func followOperation(ctx context.Context, call Caller, id int64, out io.Writer, follow bool) (modproto.Operation, error) {
	offset := int64(0)
	for {
		chunk, err := operationCall[operatorproto.OperationLog](call, http.MethodGet, fmt.Sprintf("/api/operations/%d/log", id), map[string]string{"offset": strconv.FormatInt(offset, 10)})
		if err != nil {
			return modproto.Operation{}, err
		}
		if _, err := io.WriteString(out, chunk.Content); err != nil {
			return modproto.Operation{}, err
		}
		offset = max(offset, chunk.Next)
		if chunk.Available && chunk.Next < chunk.Size {
			continue
		}
		if chunk.Finished || !follow {
			return operationCall[modproto.Operation](call, http.MethodGet, fmt.Sprintf("/api/operations/%d", id), nil)
		}
		select {
		case <-ctx.Done():
			return modproto.Operation{}, ctx.Err()
		case <-time.After(operationPollInterval):
		}
	}
}

// buildLocal is the CLI side of a build command: it starts the operation,
// prints its log to stderr until it ends and then prints the build result as
// the command did before builds became operations.
func buildLocal(route string) HandlerFunc {
	return func(c *Ctx, p registry.Request) (any, error) {
		return runBuildLocal(c, p, client.New(c.Socket), route)
	}
}

func runBuildLocal(c *Ctx, p registry.Request, call Caller, route string) (any, error) {
	body := map[string]any{}
	for key, value := range p.Params {
		if key != "detach" && key != "wait" {
			body[key] = value
		}
	}
	body["initiator"] = "cli"
	started, err := operationCall[modproto.OperationStarted](call, http.MethodPost, route, body)
	if err != nil {
		return nil, err
	}
	id := started.Operation.ID
	if p.Bool("detach") {
		if c.JSON {
			return nil, printJSON(c.Out, started)
		}
		fmt.Fprintf(c.Out, "operation: %d\n", id)
		return nil, nil
	}
	fmt.Fprintf(c.ErrOut, "operation %d: %s\n", id, started.Operation.Title)
	op, err := followOperation(p.Ctx, call, id, c.ErrOut, true)
	if err != nil {
		if p.Ctx.Err() != nil {
			fmt.Fprintf(c.ErrOut, "stopped following operation %d; the build goes on in the daemon (tariboy operation log %d -f)\n", id, id)
			return nil, registry.ExitCode(1)
		}
		return nil, err
	}
	if op.Status != operatorproto.StatusSucceeded {
		return nil, apierror.UserError{Code: op.ErrorCode, Msg: op.ErrorMessage}
	}
	var result any = op.ImageResult
	if op.WorkflowResult != nil {
		result = op.WorkflowResult
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	if c.JSON {
		fmt.Fprintln(c.Out, string(raw))
	} else {
		registry.PrintHuman(raw, c.Out)
	}
	return nil, nil
}

func printJSON(out io.Writer, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, string(raw))
	return nil
}

func operationLogLocal(c *Ctx, p registry.Request) (any, error) {
	call := client.New(c.Socket)
	id, err := operatorproto.OperationID(p.String("id"))
	if err != nil {
		return nil, err
	}
	if c.JSON {
		chunk, err := operationCall[operatorproto.OperationLog](call, http.MethodGet, fmt.Sprintf("/api/operations/%d/log", id), map[string]string{"offset": strconv.Itoa(p.IntOr("offset", 0))})
		if err != nil {
			return nil, err
		}
		return nil, printJSON(c.Out, chunk)
	}
	if _, err := followOperation(p.Ctx, call, id, c.Out, p.Bool("follow")); err != nil && p.Ctx.Err() == nil {
		return nil, err
	}
	return nil, nil
}

func operationLsLocal(c *Ctx, p registry.Request) (any, error) {
	query := map[string]string{"page": strconv.Itoa(p.IntOr("page", 1)), "limit": strconv.Itoa(p.IntOr("limit", operatorproto.DefaultOperationsPage))}
	list, err := operationCall[operatorproto.OperationList](client.New(c.Socket), http.MethodGet, "/api/operations", query)
	if err != nil {
		return nil, err
	}
	if c.JSON {
		return nil, printJSON(c.Out, list)
	}
	w := tabwriter.NewWriter(c.Out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tSTATUS\tCREATED\tINITIATOR\tTITLE")
	for _, op := range list.Operations {
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\n", op.ID, op.Status, op.CreatedAt, op.Initiator, op.Title)
	}
	if err := w.Flush(); err != nil {
		return nil, err
	}
	fmt.Fprintf(c.Out, "page %d, %d per page, %d operations in total\n", list.Page, list.Limit, list.Total)
	return nil, nil
}
