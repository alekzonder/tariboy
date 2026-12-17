package daemon

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/api"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/internal/daemon/transport"
	"github.com/alekzonder/tariboy/next/libs/aiproxy"
	"github.com/alekzonder/tariboy/next/libs/logkit"
	"github.com/alekzonder/tariboy/next/libs/operationkit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

type instance struct {
	runtime    *core.Runtime
	operations *operationkit.Manager
	proxy      *aiproxy.Proxy
	logger     *slog.Logger
	identity   api.Identity
}

func (d instance) endpoint(tokenFile string, stop context.CancelFunc) (*transport.Server, error) {
	app, err := api.NewWithLogger(d.runtime, d.identity, d.proxy, d.logger, d.operations)
	if err != nil {
		return nil, err
	}
	app.Registry.SetRequestContext(func(ctx context.Context) context.Context {
		ctx = logkit.WithIDs(ctx, rand.Text(), 0)
		d.logger.InfoContext(ctx, "RPC request", "component", "rpc")
		return ctx
	})
	if tokenFile == "" {
		type shutdown struct {
			Instance string `json:"instance"`
		}
		if err := rpckit.Register(app.Registry, "daemon.shutdown", func(ctx context.Context, p shutdown) (bool, error) {
			if rpckit.PeerFromContext(ctx) != nil {
				return false, &rpckit.Error{Code: -32601, Message: "shutdown requires local HTTP"}
			}
			if p.Instance != d.identity.Instance {
				return false, &rpckit.Error{Code: -32001, Message: "daemon instance changed"}
			}
			stop()
			return true, nil
		}); err != nil {
			return nil, err
		}
	}
	watches := map[string][]string{}
	for _, cmd := range app.Commands {
		if len(cmd.Watch) > 0 {
			watches[cmd.Method] = cmd.Watch
		}
	}
	return transport.New(d.runtime, app.Registry, watches, tokenFile, d.operations)
}

// The runtime owns the base lock before touching a stale socket or identity.
func socket(path string) (net.Listener, error) {
	if st, err := os.Lstat(path); err == nil {
		if st.Mode()&os.ModeSocket == 0 {
			return nil, errors.New("expected a Unix socket at " + path)
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

func (d instance) publish(c config.Config) error {
	f, err := os.CreateTemp(c.RuntimeDir, ".identity-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	record := struct {
		api.Identity
		Config string `json:"config_hash"`
	}{d.identity, c.Fingerprint()}
	if err := errors.Join(json.NewEncoder(f).Encode(record), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), c.PIDFile())
}

func (d instance) serve(parent context.Context, c config.Config) (result error) {
	d.operations = operationkit.NewManager(d.runtime.Operations)
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	local, err := d.endpoint("", cancel)
	if err != nil {
		return err
	}
	defer local.Close()
	unix, err := socket(c.Socket())
	if err != nil {
		return err
	}
	defer unix.Close()
	endpoints := map[net.Listener]*transport.Server{unix: local}
	if c.Listen != "" {
		remote, err := d.endpoint(c.TokenFile, cancel)
		if err != nil {
			return err
		}
		defer remote.Close()
		tcp, err := net.Listen("tcp", c.Listen)
		if err != nil {
			return err
		}
		defer tcp.Close()
		endpoints[tcp] = remote
	}
	if err := d.publish(c); err != nil {
		return err
	}
	defer os.Remove(c.PIDFile())
	if err := d.runtime.Start(ctx); err != nil {
		return err
	}
	d.cleanup(ctx)
	failures := make(chan error, len(endpoints))
	for l, handler := range endpoints {
		srv := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 35 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384, ErrorLog: log.New(io.Discard, "", 0)}
		defer shutdown(srv, handler)
		go func() { failures <- srv.Serve(l) }()
		d.logger.Info("listening")
	}
	defer func() { result = errors.Join(result, d.shutdownOperations(5*time.Second)) }()
	defer d.logger.Info("stopping")
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			d.cleanup(ctx)
		case <-d.runtime.Operations.CleanupNeeded():
			d.cleanup(ctx)
		case <-ctx.Done():
			return nil
		case err := <-failures:
			return err
		}
	}
}

func (d instance) cleanup(ctx context.Context) {
	if _, err := d.runtime.Operations.Cleanup(ctx, false, 0); err != nil && ctx.Err() == nil {
		d.logger.Warn("Operation cleanup incomplete", "component", "operations")
	}
}

func shutdown(s *http.Server, h *transport.Server) {
	h.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if s.Shutdown(ctx) != nil {
		s.Close()
	}
}

func (d instance) shutdownOperations(grace time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	err := d.operations.Shutdown(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	// Disconnect unresponsive providers, then drain final writes before Close.
	stopErr := d.runtime.Shutdown(context.Background())
	return errors.Join(stopErr, d.operations.Shutdown(context.Background()))
}
