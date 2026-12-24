package main

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"time"

	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	defer listener.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var serveErr error
	err = moduleproto.ServeWithClient(ctx, "ui", "1.0", &rpckit.Registry{}, func(ctx context.Context, client moduleproto.Client) {
		defer cancel()
		web, err := workbench(ctx, client)
		if err != nil {
			serveErr = err
			return
		}
		server := http.Server{
			Handler:           newHandler(web, cfg, client),
			BaseContext:       func(net.Listener) context.Context { return ctx },
			ReadHeaderTimeout: 5 * time.Second,
			IdleTimeout:       time.Minute,
		}
		defer context.AfterFunc(ctx, func() { server.Close() })()
		if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
			serveErr = err
		}
	})
	if serveErr != nil {
		return serveErr
	}
	return err
}

func workbench(ctx context.Context, client moduleproto.Client) (fs.FS, error) {
	assets, err := discover(ctx, client, "web")
	if err == nil {
		for _, a := range assets {
			if a.Name == "ui" && filepath.Base(a.Dir) == "web" {
				return moduleproto.ReadAssets(a)
			}
		}
	}
	return nil, errors.New("UI export unavailable")
}
