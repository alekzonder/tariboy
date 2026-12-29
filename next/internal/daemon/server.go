package daemon

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/api"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/internal/daemon/transport"
	"github.com/alekzonder/tariboy/next/libs/aiproxy"
	"github.com/alekzonder/tariboy/next/libs/authkit"
	"github.com/alekzonder/tariboy/next/libs/operationkit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

type instance struct {
	settings     *transport.Settings
	runtime      *core.Runtime
	operations   *operationkit.Manager
	proxy        *aiproxy.Proxy
	logger       *slog.Logger
	identity     api.Identity
	installation string
}

func (d instance) endpoint(access transport.Access, stop context.CancelFunc) (*transport.Server, error) {
	var err error
	var app *api.API
	if access.Kind == transport.Admin && d.settings != nil && d.settings.Log != nil {
		d.logger = d.settings.Log.Logger
	}
	if access.Recovery {
		app = &api.API{Registry: new(rpckit.Registry)}
		err = rpckit.Register(app.Registry, "daemon.status", func(context.Context, struct{}) (api.Identity, error) { return d.identity, nil })
	} else {
		app, err = api.NewWithLogger(d.runtime, d.identity, d.proxy, d.logger, d.operations)
	}
	if err != nil {
		return nil, err
	}
	if access.Kind == transport.Unix || access.Kind == transport.Admin {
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
	access.Logger = d.logger
	access.Settings = d.settings
	access.InstallationID = d.installation
	return transport.New(d.runtime, app.Registry, watches, access, d.operations, app.Commands...)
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
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	if !c.AuthRecovery {
		var err error
		d.installation, err = installationID(c.BaseDir)
		if err != nil {
			return err
		}
		d.operations = operationkit.NewManager(d.runtime.Operations)
		defer func() { result = errors.Join(result, d.shutdownOperations(5*time.Second)) }()
	}
	var store *authkit.Store
	if c.Mode == "secure" {
		var err error
		store, err = authkit.Open(c.BaseDir, c.Auth)
		if err != nil {
			return err
		}
		defer store.Close()
	}
	endpoints := make(map[net.Listener]*transport.Server)
	defer func() {
		for l, h := range endpoints {
			l.Close()
			h.Close()
		}
	}()
	if err := d.bind(endpoints, c, store, cancel); err != nil {
		return err
	}
	if err := d.publish(c); err != nil {
		return err
	}
	defer os.Remove(c.PIDFile())
	var restart <-chan struct{}
	var cleanup <-chan struct{}
	if !c.AuthRecovery {
		if err := d.runtime.Start(ctx); err != nil {
			return err
		}
		if d.settings != nil {
			restart = d.settings.Restart
		}
		d.cleanup(ctx)
		cleanup = d.runtime.Operations.CleanupNeeded()
	}
	failures := make(chan error, len(endpoints))
	for l, handler := range endpoints {
		srv := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 35 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384, ErrorLog: log.New(io.Discard, "", 0)}
		defer shutdown(srv, handler)
		go func() { failures <- srv.Serve(l) }()
		d.logger.Info("listening")
	}

	defer d.logger.Info("stopping")
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			if !c.AuthRecovery {
				d.cleanup(ctx)
			}
		case <-restart:
			return nil
		case <-cleanup:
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

func (d instance) bind(endpoints map[net.Listener]*transport.Server, c config.Config, store *authkit.Store, cancel context.CancelFunc) error {
	add := func(addr string, a transport.Access) error {
		if c.AllowedOrigins != "" {
			a.AllowedOrigins = strings.Split(c.AllowedOrigins, ",")
		}
		h, err := d.endpoint(a, cancel)
		if err != nil {
			return err
		}
		var l net.Listener
		switch a.Kind {
		case transport.Unix:
			l, err = socket(addr)
		case transport.Public:
			var cfg *tls.Config
			cfg, err = store.TLS()
			if err == nil {
				l, err = tls.Listen("tcp", addr, cfg)
			}
		default:
			l, err = net.Listen("tcp", addr)
		}
		if err != nil {
			h.Close()
			return err
		}
		endpoints[l] = h
		return nil
	}
	if store != nil {
		if !c.AuthRecovery {
			if err := add(c.Listen, transport.Access{Kind: transport.Public, Store: store}); err != nil {
				return err
			}
		}
		key, err := config.NewProof(c)
		if err != nil {
			return err
		}
		return add(c.AdminListen, transport.Access{Kind: transport.Admin, Store: store, Proof: config.AdminProof(key), Recovery: c.AuthRecovery})
	}
	if err := add(c.Socket(), transport.Access{Kind: transport.Unix}); err != nil {
		return err
	}
	if c.Listen == "" {
		return nil
	}
	if c.Mode == "local" {
		return add(c.Listen, transport.Access{Kind: transport.Local})
	}
	return add(c.Listen, transport.Access{Kind: transport.Legacy, TokenFile: c.TokenFile})
}
