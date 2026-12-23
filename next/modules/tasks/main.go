package main

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"sync"

	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/alekzonder/tariboy/next/modules/tasks/internal/cli"
	"github.com/alekzonder/tariboy/next/modules/tasks/internal/store"
)

type server struct {
	*store.Store
	mu      sync.Mutex // Order task mutations with selection and final delivery permission checks.
	changed chan struct{}
}

var manifest = cli.Manifest()

func main() {
	if err := serve(); err != nil {
		log.Fatal(err)
	}
}

func serve() error {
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
	s := &server{Store: db, changed: make(chan struct{}, 1)}
	var reg rpckit.Registry
	for _, b := range manifest.Commands {
		if err := rpckit.Register(&reg, b.Method, func(ctx context.Context, call moduleproto.Invocation) (any, error) {
			result, err := s.invoke(ctx, b.Name, call)
			if err != nil {
				return nil, &rpckit.Error{Code: -32010, Message: err.Error()}
			}
			return result, nil
		}); err != nil {
			return err
		}
	}
	if err := rpckit.Register(&reg, moduleproto.EventMethod, s.event); err != nil {
		return err
	}
	return moduleproto.ServeWithClient(context.Background(), manifest.Name, manifest.Version, &reg, s.run)
}
