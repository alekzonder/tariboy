package api

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/operationargs"
	dk "github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	op "github.com/alekzonder/tariboy/next/libs/operationkit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

type operationID struct {
	ID int64 `json:"operation_id"`
}
type byID struct {
	ID int64 `json:"id"`
}
type page struct {
	Before int64 `json:"before,omitempty"`
	Limit  int   `json:"limit,omitempty"`
}
type eventPage struct {
	ID    int64 `json:"id"`
	After int64 `json:"after,omitempty"`
	Limit int   `json:"limit,omitempty"`
}
type retention struct {
	DryRun    bool   `json:"dry_run,omitempty"`
	OlderThan string `json:"older_than,omitempty"`
}
type startOperation struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Digest string          `json:"digest,omitempty"`
}
type approval struct {
	Programs    []moduleproto.Program   `json:"programs,omitempty"`
	Permissions moduleproto.Permissions `json:"permissions"`
	Digest      string                  `json:"digest"`
}

func invalid(msg string) error { return &rpckit.Error{Code: -32602, Message: msg} }

func operations(a *API, r *core.Runtime, m *op.Manager) error {
	return errors.Join(
		RegisterOperator(a.Registry, "daemon.operation.preview", nil, func(ctx context.Context, p preview) (approval, error) {
			if !filepath.IsAbs(p.Path) {
				return approval{}, absolutePath()
			}
			manifest, digest, err := r.Modules.PreviewDigest(ctx, p.Path)
			return approval{Programs: manifest.Programs, Permissions: manifest.Permissions, Digest: digest}, a.publicError(ctx, "daemon.operation.preview", err)
		}),
		RegisterOperator(a.Registry, "daemon.operation.start", nil, func(ctx context.Context, p startOperation) (operationID, error) {
			if m == nil {
				return operationID{}, &rpckit.Error{Code: -32000, Message: "Operation manager unavailable"}
			}
			spec, run, err := a.prepare(ctx, r, p)
			var id int64
			if err == nil {
				id, err = m.Start(ctx, spec, run)
			}
			if errors.Is(err, op.ErrCapacity) {
				err = dk.New("operation.capacity", "Operation queue is full").WithHint("Check tariboy operation list before retrying.")
			}
			return operationID{id}, a.publicError(ctx, "daemon.operation.start", err)
		}),
		bind(a, "daemon.operation.list", "List recent operations", "", "", func(ctx context.Context, p page) ([]op.Operation, error) {
			if p.Before < 0 || p.Limit < 0 {
				return nil, invalid("expected nonnegative cursor and limit")
			}
			return r.Operations.List(ctx, p.Before, p.Limit)
		}),
		bind(a, "daemon.operation.inspect", "Inspect an operation", "id", "daemon.operation.", func(ctx context.Context, p byID) (op.Operation, error) {
			return r.Operations.Get(ctx, p.ID)
		}),
		bind(a, "daemon.operation.logs", "Read operation events", "id", "", func(ctx context.Context, p eventPage) ([]op.Event, error) {
			if p.After < 0 || p.Limit < 0 {
				return nil, invalid("expected nonnegative cursor and limit")
			}
			return r.Operations.Logs(ctx, p.ID, p.After, p.Limit)
		}),
		bind(a, "daemon.operation.cancel", "Request cancellation", "id", "", func(ctx context.Context, p byID) (struct{}, error) {
			if m == nil {
				return struct{}{}, errors.New("operation manager unavailable")
			}
			return struct{}{}, m.Cancel(p.ID)
		}),
		bind(a, "daemon.operation.cleanup", "Apply retention to completed operations", "", "", func(ctx context.Context, p retention) (op.CleanupResult, error) {
			age, err := operationargs.ParseAge(p.OlderThan)
			if err != nil {
				return op.CleanupResult{}, invalid(err.Error())
			}
			return r.Operations.Cleanup(ctx, p.DryRun, age)
		}),
	)
}
