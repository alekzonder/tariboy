package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"sync"

	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/alekzonder/tariboy/next/modules/tasks/internal/cli"
	"github.com/alekzonder/tariboy/next/modules/tasks/internal/store"
	"github.com/alekzonder/tariboy/next/modules/tasks/internal/taskerr"
	"github.com/google/uuid"
)

type server struct {
	*store.Store
	mu       sync.Mutex // Order task mutations with selection and final delivery permission checks.
	changed  chan struct{}
	revision string
	dirty    bool
}

func (s *server) invalidate() {
	s.revision = uuid.NewString()
	s.dirty = true
}

var manifest = cli.Manifest()

func main() {
	if err := serve(); err != nil {
		log.Fatal(err)
	}
}

func serve() error {
	s := &server{revision: uuid.NewString(), changed: make(chan struct{}, 1)}
	var reg rpckit.Registry
	contract, err := s.registerServices(&reg)
	if err != nil {
		return err
	}
	if len(os.Args) == 2 && os.Args[1] == "--api-contract" {
		return json.NewEncoder(os.Stdout).Encode(contract)
	}
	if err := contract.Register(&reg); err != nil {
		return err
	}
	dir := os.Getenv("TARIBOY_MODULE_DATA_DIR")
	if !filepath.IsAbs(dir) {
		return errors.New("missing private module data directory")
	}
	db, err := store.Open(filepath.Join(dir, "tasks.db"))
	if err != nil {
		return err
	}
	defer db.DB.Close()
	db.Resolve = func(ctx context.Context, name string) (string, error) {
		a, err := snapshot(ctx, rpckit.PeerFromContext(ctx), name)
		return a.Instance, err
	}
	s.Store = db
	if err := rpckit.Register(&reg, moduleproto.EventMethod, s.event); err != nil {
		return err
	}
	return moduleproto.ServeWithClient(context.Background(), manifest.Name, manifest.Version, &reg, s.run)
}

// Keep database, transport and host error text off both RPC channels.
func publicError(action string, err error) *rpckit.Error {
	d := diagnostic(action, err)
	return &rpckit.Error{Code: -32010, Message: d.Message, Data: d.Data()}
}

func diagnostic(action string, err error) *taskerr.Diagnostic {
	if d, ok := errors.AsType[*taskerr.Diagnostic](err); ok {
		return d
	}
	switch err {
	case store.ErrUnknownAgent:
		return &taskerr.Diagnostic{Code: "tasks.unknown_agent", Message: "unknown agent", Hint: "Check the login with tariboy agent list."}
	case store.ErrQueueNotFound:
		return &taskerr.Diagnostic{Code: "tasks.not_found", Message: "Queue not found.", Hint: "Check the prefix with ttasks queues."}
	case store.ErrNotFound:
		if action == "create" {
			return &taskerr.Diagnostic{Code: "tasks.not_found", Message: "Parent task not found.", Hint: "Check --parent with ttasks show KEY."}
		}
		return &taskerr.Diagnostic{Code: "tasks.not_found", Message: "Task not found.", Hint: "Check the key with ttasks list."}
	case store.ErrForbidden:
		return &taskerr.Diagnostic{Code: "tasks.forbidden", Message: "forbidden", Hint: "Check queue ownership and task permissions."}
	case store.ErrConflict:
		switch action {
		case "queue-create":
			return &taskerr.Diagnostic{Code: "tasks.conflict", Message: "Queue already exists.", Hint: "Run ttasks queues to list queues."}
		case "create", "access", "comment":
			return &taskerr.Diagnostic{Code: "tasks.conflict", Message: "Request ID already used with different parameters.", Hint: "Use a new --request-id for a different request."}
		}
		return &taskerr.Diagnostic{Code: "tasks.conflict", Message: "Task version conflict.", Hint: "Review ttasks show KEY before editing again."}
	case rpckit.ErrTooLarge:
		return taskerr.Invalid("Task result too large.", "Shorten the task or comment text.")
	}
	return &taskerr.Diagnostic{Code: "tasks.internal_error", Message: "Tasks command failed.", Hint: "Check tariboy module logs tasks."}
}
