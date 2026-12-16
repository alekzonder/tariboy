package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/alekzonder/tariboy/internal/telegramplugin"
	"github.com/alekzonder/tariboy/internal/telegramproto"
	"github.com/alekzonder/tariboy/internal/version"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func main() {
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case "--version", "version":
			fmt.Println(version.Version)
			return
		case "manifest":
			fmt.Print(string(telegramproto.ManifestJSON(version.Version)))
			return
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "telegram plugin:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	token, err := modproto.ModuleTokenEnv.Lookup()
	if err != nil {
		return err
	}
	if os.Getenv("TARIBOY_DAEMON_SOCKET") == "" || token == "" {
		return errors.New("module API socket and token are required")
	}
	// The SDK starts serving before it calls start under the workdir lock.
	// Hold inbound requests until the state has been loaded under that lock.
	ready := make(chan struct{})
	var server *telegramplugin.Server
	serve := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-ready:
			if server == nil {
				http.Error(w, "telegram unavailable", http.StatusServiceUnavailable)
				return
			}
			server.ServeHTTP(w, r)
		case <-r.Context().Done():
		}
	})
	module := &modkit.Module{Name: "telegram", Version: version.Version, Routes: func(mux *http.ServeMux) {
		mux.Handle("GET /routes", serve)
		mux.Handle("POST /action", serve)
		mux.Handle("POST /deliver", serve)
	}}
	return modkit.Run(ctx, module, func(ctx context.Context, env modkit.Env) error {
		state, err := telegramplugin.OpenState(env.Workdir)
		if err != nil {
			close(ready)
			return err
		}
		daemon := telegramplugin.NewDaemonClient(env.Core.(*modkit.Client))
		server = telegramplugin.NewServer(state, telegramplugin.NewBotClient(os.Getenv("TARIBOY_TELEGRAM_API_BASE")), daemon)
		close(ready)
		server.Run(ctx)
		return nil
	})
}
