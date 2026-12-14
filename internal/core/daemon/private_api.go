package daemon

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/paths"
)

// privateAPI serves only module callbacks, including while operator listeners
// are down. It owns a fresh directory, so no previous socket is unlinked.
type privateAPI struct {
	listener    net.Listener
	server      *http.Server
	done        chan struct{}
	connections sync.WaitGroup
}

func startPrivateAPI(runtime string, handler http.Handler, failures chan<- error) (*privateAPI, error) {
	// Keep the entire suffix within the budget for /modules/tasks.sock.
	dir, err := os.MkdirTemp(runtime, "m-")
	if err != nil {
		return nil, err
	}
	socket := filepath.Join(dir, "api")
	if err := paths.BindableSocketPath(socket); err != nil {
		return nil, errors.Join(err, os.Remove(dir))
	}
	ln, err := net.Listen("unix", socket)
	if err != nil {
		return nil, errors.Join(err, os.Remove(dir))
	}
	if err := os.Chmod(socket, 0600); err != nil {
		return nil, errors.Join(err, ln.Close(), os.Remove(dir))
	}

	p := &privateAPI{listener: ln, server: api.NewHTTPServer(handler), done: make(chan struct{})}
	// Server.Close releases stalled reads but does not wait for handlers.
	// StateNew runs in Serve, so no Add can race Wait after Serve returns.
	p.server.ConnState = func(_ net.Conn, state http.ConnState) {
		switch state {
		case http.StateNew:
			p.connections.Add(1)
		case http.StateClosed:
			p.connections.Done()
		}
	}
	go func() {
		defer close(p.done)
		if err := p.server.Serve(ln); err != http.ErrServerClosed {
			failures <- fmt.Errorf("private module API serve: %w", err)
		}
	}()
	return p, nil
}

func (p *privateAPI) stop() error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var closeErr error
	shutdownErr := p.server.Shutdown(ctx)
	if shutdownErr != nil {
		closeErr = p.server.Close()
		if shutdownErr == ctx.Err() {
			shutdownErr = nil // The grace period expired, so forced closure was expected.
		}
	}
	<-p.done
	p.connections.Wait()
	return errors.Join(shutdownErr, closeErr, os.Remove(filepath.Dir(p.listener.Addr().String())))
}
