package remote

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	contract "github.com/alekzonder/tariboy/next/api/core"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/alekzonder/tariboy/next/libs/rpckit/sdk"
	api "github.com/alekzonder/tariboy/next/sdk/go/core"
)

var ErrProfileChanged = errors.New("connection profile changed")

type workspaceKey struct{}

type workspaceConnection struct {
	mu       sync.Mutex
	cancel   context.CancelCauseFunc
	client   *rpckit.HTTPClient
	conn     *sdk.Connection
	key      string
	identity api.DaemonIdentityResult
}

// WithWorkspace pins one connection to this workspace's lifetime and credentials.
func WithWorkspace(parent context.Context) context.Context {
	ctx, cancel := context.WithCancelCause(parent)
	w := &workspaceConnection{cancel: cancel}
	context.AfterFunc(ctx, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.conn != nil {
			w.conn.Close()
			w.client.Client.CloseIdleConnections()
		}
	})
	return context.WithValue(ctx, workspaceKey{}, w)
}

// A terminal child must still address the profile that owns the open form.
func WithTerminalProfile(ctx context.Context, key string) context.Context {
	ctx = WithWorkspace(ctx)
	ctx.Value(workspaceKey{}).(*workspaceConnection).key = key
	return ctx
}

func WorkspaceProfile(ctx context.Context, c config.Config) (string, error) {
	w, ok := ctx.Value(workspaceKey{}).(*workspaceConnection)
	// Login also needs a stable destination when the profile has no session yet.
	if named(c.Context) {
		p, err := userProfile(c.Context)
		if err != nil {
			return "", err
		}
		key := p.fingerprint()
		if !ok {
			return key, nil
		}
		w.mu.Lock()
		defer w.mu.Unlock()
		return key, w.pin(key)
	}
	if !ok {
		return "", nil
	}
	if _, _, err := w.resolve(ctx, c); err != nil {
		return "", err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.key, nil
}

func resolveProfile(c config.Config) (*rpckit.HTTPClient, string, error) {
	if named(c.Context) || c.Context == "@direct" {
		p, err := userProfile(c.Context)
		if err != nil {
			return nil, "", err
		}
		cl, err := p.client(false)
		return cl, p.fingerprint(), err
	}
	cl, err := Client(c)
	if err != nil {
		return nil, "", err
	}
	var target string
	if c.Context == "root" {
		target, err = config.ReadToken(filepath.Join(c.RuntimeDir, "admin.key"))
	} else if cl.URL == "http://local/rpc" {
		target = c.Socket()
	}
	key := sha256.Sum256([]byte(cl.URL + "\x00" + target + "\x00" + cl.Header.Get("Authorization")))
	return cl, fmt.Sprintf("%x", key), err
}

func (w *workspaceConnection) pin(key string) error {
	if w.key != "" && w.key != key {
		w.cancel(ErrProfileChanged)
		return ErrProfileChanged
	}
	w.key = key
	return nil
}

func (w *workspaceConnection) resolve(ctx context.Context, c config.Config) (*rpckit.HTTPClient, *sdk.Connection, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	cl, key, err := resolveProfile(c)
	if key != "" {
		if e := w.pin(key); e != nil {
			return nil, nil, e
		}
	}
	if err != nil {
		if w.conn != nil {
			w.cancel(ErrProfileChanged)
		}
		return nil, nil, err
	}
	if w.conn != nil {
		return w.client, w.conn, nil
	}
	conn, err := newConnection(c, cl)
	if err != nil {
		return nil, nil, err
	}
	w.client, w.conn = cl, conn
	return cl, conn, nil
}

// WorkspaceClient is for explicit raw RPCs and runtime-discovered commands.
func WorkspaceClient(ctx context.Context, c config.Config) (*rpckit.HTTPClient, error) {
	if w, ok := ctx.Value(workspaceKey{}).(*workspaceConnection); ok {
		cl, _, err := w.resolve(ctx, c)
		return cl, err
	}
	return Client(c)
}

// Connection returns the workspace connection or one owned by the caller's context.
func Connection(ctx context.Context, c config.Config) (*sdk.Connection, error) {
	if w, ok := ctx.Value(workspaceKey{}).(*workspaceConnection); ok {
		_, conn, err := w.resolve(ctx, c)
		return conn, err
	}
	conn, err := SDK(c)
	if err == nil {
		context.AfterFunc(ctx, func() { conn.Close() })
	}
	return conn, err
}

func ValidateWorkspace(ctx context.Context, c config.Config) error {
	_, err := WorkspaceProfile(ctx, c)
	return err
}

func Reconnect(ctx context.Context, c config.Config, conn *sdk.Connection) error {
	if err := ValidateWorkspace(ctx, c); err != nil {
		return err
	}
	if err := conn.Refresh(ctx); err != nil {
		return err
	}
	return CheckIdentity(ctx, c, conn)
}

// CheckIdentity keeps drafts scoped to the verified operator across reconnects.
func CheckIdentity(ctx context.Context, c config.Config, conn *sdk.Connection) error {
	w, ok := ctx.Value(workspaceKey{}).(*workspaceConnection)
	if !ok || c.Context == "root" {
		return nil
	}
	id, err := api.NewClient(conn).Daemon.Identity(ctx, api.DaemonIdentityParams{})
	if err != nil || strings.TrimSpace(id.InstallationId) == "" || strings.TrimSpace(id.PrincipalId) == "" {
		// Identity-less listeners can still serve the workspace with temporary preferences.
		return ctx.Err()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.identity.InstallationId != "" && w.identity != id {
		w.cancel(ErrProfileChanged)
		return ErrProfileChanged
	}
	w.identity = id
	return nil
}

// SDK creates a standalone operator connection. The caller owns Close.
func SDK(c config.Config) (*sdk.Connection, error) {
	cl, err := Client(c)
	if err != nil {
		return nil, err
	}
	return newConnection(c, cl)
}

func newConnection(c config.Config, cl *rpckit.HTTPClient) (*sdk.Connection, error) {
	base := strings.TrimSuffix(cl.URL, "/rpc")
	token := strings.TrimPrefix(cl.Header.Get("Authorization"), "Bearer ")
	if c.Context == "root" {
		return sdk.NewAdmin(base, token, cl.Client, contract.OpenRPC)
	}
	return sdk.New(base, sdk.Options{Client: cl.Client, Bearer: token, Anonymous: token == "", Telemetry: true})
}
