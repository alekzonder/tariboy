package commands

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/operations"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/operatorproto"
)

const (
	defaultOperationsPage = operatorproto.DefaultOperationsPage
	maxOperationsPage     = 200
)

var errOperationsUnavailable = api.UserError{Code: "operations_unavailable", Msg: "background operations are unavailable", Status: http.StatusServiceUnavailable}

// operationStartArgs are the arguments of every command that starts an
// operation.
func operationStartArgs() []registry.Arg {
	return []registry.Arg{
		{Name: "wait", Flag: "wait", Type: registry.Bool, Help: "answer only when the operation ends; a failed build answers with its error"},
		{Name: "initiator", Flag: "initiator", Type: registry.String, Help: "who started the operation, as the operations list shows it: ui, cli, compose, auto or onboarding"},
		{Name: "detach", Flag: "detach", Type: registry.Bool, Help: "CLI: print only the operation id and do not follow its log"},
	}
}

// startOperation runs run as a background operation and answers with the
// started operation, or with the finished one when the request sets wait.
func startOperation(c *dispatch.Ctx, p registry.Request, spec operations.Spec, run operations.RunFunc) (any, error) {
	if c.Operations == nil {
		return nil, errOperationsUnavailable
	}
	h, err := c.Operations.Start(spec, func(ctx context.Context, log *operations.Log) (any, error) {
		result, err := run(ctx, log)
		if err != nil {
			return nil, operationFailure(err)
		}
		return result, nil
	})
	if err != nil {
		return nil, err
	}
	if !p.Bool("wait") {
		return OperationStarted{Operation: operations.View(h.Record)}, nil
	}
	if _, err := h.Wait(p.Ctx); err != nil {
		var failure operations.Failure
		if errors.As(err, &failure) && failure.Cause != nil {
			return nil, failure.Cause
		}
		return nil, err
	}
	rec, _, err := c.Operations.Store().Get(h.Record.ID)
	if err != nil {
		return nil, err
	}
	return OperationStarted{Operation: operations.View(rec)}, nil
}

// operationFailure keeps the API code of a build error for the operation.
func operationFailure(err error) error {
	var ue api.UserError
	if errors.As(err, &ue) {
		return operations.Failure{Code: ue.Code, Message: ue.Msg, Cause: ue}
	}
	return operations.Failure{Code: "build_failed", Message: err.Error(), Cause: err}
}

func operationStore(c *dispatch.Ctx) (*operations.Store, error) {
	if c.Operations == nil {
		return nil, errOperationsUnavailable
	}
	return c.Operations.Store(), nil
}

func operationNotFound(id int64) error {
	return api.UserError{Code: "not_found", Msg: fmt.Sprintf("operation %d not found", id), Status: http.StatusNotFound}
}

func operationLs() dispatch.Command {
	return registry.WithResult[OperationList](dispatch.Command{
		Path:    "operation.ls",
		Summary: "List background operations, newest first",
		Args: []registry.Arg{
			{Name: "page", Flag: "page", Type: registry.Int, Default: 1, Help: "page number, from 1"},
			{Name: "limit", Flag: "limit", Type: registry.Int, Default: defaultOperationsPage, Help: "operations per page, 1 to 200"},
		},
		HTTP:  &registry.HTTPRoute{Method: http.MethodGet, Path: "/api/operations"},
		Local: cliOnly,
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			s, err := operationStore(c)
			if err != nil {
				return nil, err
			}
			page, limit := p.IntOr("page", 1), p.IntOr("limit", defaultOperationsPage)
			if page < 1 || limit < 1 || limit > maxOperationsPage {
				return nil, api.UserError{Code: "bad_request", Msg: "page must be at least 1 and limit 1 to 200", Status: http.StatusBadRequest}
			}
			records, total, err := s.List(page, limit)
			if err != nil {
				return nil, err
			}
			ops := make([]Operation, 0, len(records))
			for _, rec := range records {
				ops = append(ops, operations.View(rec))
			}
			return OperationList{Operations: ops, Total: total, Page: page, Limit: limit}, nil
		},
	})
}

func operationShow() dispatch.Command {
	return registry.WithResult[Operation](dispatch.Command{
		Path:    "operation.show",
		Summary: "Show a background operation",
		Args:    []registry.Arg{{Name: "id", Type: registry.String, Required: true, Help: "operation id"}},
		HTTP:    &registry.HTTPRoute{Method: http.MethodGet, Path: "/api/operations/{id}"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			s, err := operationStore(c)
			if err != nil {
				return nil, err
			}
			id, err := operatorproto.OperationID(p.String("id"))
			if err != nil {
				return nil, err
			}
			rec, ok, err := s.Get(id)
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, operationNotFound(id)
			}
			return operations.View(rec), nil
		},
	})
}

func operationLog() dispatch.Command {
	return registry.WithResult[OperationLog](dispatch.Command{
		Path:    "operation.log",
		Summary: "Read the log of a background operation",
		Args: []registry.Arg{
			{Name: "id", Type: registry.String, Required: true, Help: "operation id"},
			{Name: "offset", Flag: "offset", Type: registry.Int, Help: "byte offset to read from"},
			{Name: "follow", Flag: "follow", Short: "f", Type: registry.Bool, Help: "CLI: keep printing the log until the operation ends"},
		},
		HTTP:  &registry.HTTPRoute{Method: http.MethodGet, Path: "/api/operations/{id}/log"},
		Local: cliOnly,
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			s, err := operationStore(c)
			if err != nil {
				return nil, err
			}
			id, err := operatorproto.OperationID(p.String("id"))
			if err != nil {
				return nil, err
			}
			// The status is read before the log: a finished operation has
			// closed its log, so this read sees all of it.
			rec, ok, err := s.Get(id)
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, operationNotFound(id)
			}
			out := OperationLog{ID: id, Finished: rec.Status != operations.StatusRunning}
			chunk, err := s.ReadLog(id, int64(p.IntOr("offset", 0)))
			if errors.Is(err, os.ErrNotExist) {
				return out, nil
			}
			if err != nil {
				return nil, err
			}
			out.Offset, out.Next, out.Size, out.Content, out.Available = chunk.Offset, chunk.Next, chunk.Size, chunk.Content, true
			return out, nil
		},
	})
}
