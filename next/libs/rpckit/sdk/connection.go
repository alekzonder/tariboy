// Package sdk connects generated clients to one operator endpoint and identity.
package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

// Caller is implemented by both an operator connection and a private module peer.
type Caller interface {
	Call(context.Context, string, any, any) error
}

// Select exactly one credential mode. Client may supply a private CA, client
// certificate or Unix socket transport. Its redirect policy and jar are ignored.
type Options struct {
	Telemetry bool // Read signals policy during operator discovery.
	Anonymous bool
	Bearer    string
	Session   bool
	Client    *http.Client
}

type Connection struct {
	base               string
	admin              *catalogDocument
	client             http.Client
	anonymous, session bool
	telemetry          bool
	active             atomic.Pointer[account]
	pending            chan struct{}
}

// Login replaces this entire scope, so a late reply cannot reach a new account.
type account struct {
	signals atomic.Pointer[Telemetry]
	c       *Connection
	ctx     context.Context
	cancel  context.CancelFunc
	rpc     *rpckit.HTTPClient
	gate    chan struct{} // Serializes discovery, WebSocket setup and subscription changes.
	catalog atomic.Pointer[catalogDocument]
	peer    atomic.Pointer[rpckit.Peer]
	mu      sync.Mutex
	watches map[string]*watch
}

var (
	ErrIncompatible = errors.New("method, transport or API version unavailable")
	ErrCredentials  = errors.New("valid credentials required")
	tokenPattern    = regexp.MustCompile(`^[!-~]+$`)
)

func New(baseURL string, o Options) (*Connection, error) {
	u, err := url.Parse(baseURL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("expected an absolute HTTP(S) base URL without credentials, query or fragment")
	}
	if u.Scheme == "http" && !loopback(u.Hostname(), o) {
		return nil, errors.New("remote endpoints require HTTPS")
	}
	switch {
	case o.Session:
		if o.Anonymous || o.Bearer != "" || u.Scheme != "https" {
			return nil, ErrCredentials
		}
	case o.Anonymous:
		if o.Bearer != "" {
			return nil, ErrCredentials
		}
	default:
		if !tokenPattern.MatchString(o.Bearer) {
			return nil, ErrCredentials
		}
	}
	c := &Connection{base: strings.TrimRight(u.String(), "/"), anonymous: o.Anonymous, session: o.Session, telemetry: o.Telemetry, pending: make(chan struct{}, 32)}
	if o.Client != nil {
		c.client = *o.Client
	}
	c.client.Jar = nil
	c.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	transport := c.client.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	c.client.Transport = statusTransport{transport}
	c.replace(nil, o.Bearer)
	return c, nil
}

// NewAdmin uses the bundled Core contract on the loopback admin listener,
// which does not serve discovery. The caller must supply a server-verifying transport.
func NewAdmin(base, token string, verified *http.Client, contract string) (*Connection, error) {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() != "127.0.0.1" || u.Port() == "" || base != "http://"+u.Host || verified == nil || verified.Transport == nil {
		return nil, ErrCredentials
	}
	var doc catalogDocument
	if err := json.Unmarshal([]byte(contract), &doc); err != nil || len(doc.APIs) != 1 || doc.APIs["core"] == "" || len(doc.Methods) == 0 {
		return nil, errors.New("invalid admin Core contract")
	}
	c, err := New(base, Options{Bearer: token, Client: verified})
	if err != nil {
		return nil, err
	}
	c.admin = &doc
	return c, nil
}

// RPCURL identifies the selected endpoint without credentials.
func (c *Connection) RPCURL() string { return c.base + "/rpc" }

// rpckit.UnixClient conventionally uses http://local as the socket authority.
func loopback(host string, o Options) bool {
	return host == "localhost" || net.ParseIP(host).IsLoopback() || host == "local" && o.Anonymous && o.Client != nil && o.Client.Transport != nil
}

func (c *Connection) replace(old *account, token string) *account {
	ctx, cancel := context.WithCancel(context.Background())
	rpc := &rpckit.HTTPClient{Client: &c.client, URL: c.base + "/rpc", Header: http.Header{}}
	if token != "" {
		rpc.Header.Set("Authorization", "Bearer "+token)
	}
	next := &account{c: c, ctx: ctx, cancel: cancel, rpc: rpc, gate: make(chan struct{}, 1), watches: map[string]*watch{}}
	if !c.active.CompareAndSwap(old, next) {
		cancel()
		return nil
	}
	if old != nil {
		old.cancel()
	}
	return next
}

func (c *Connection) Close() error {
	if old := c.active.Swap(nil); old != nil {
		old.cancel()
	}
	return nil
}

func (c *Connection) current() (*account, error) {
	s := c.active.Load()
	if s == nil {
		return nil, net.ErrClosed
	}
	if !c.anonymous && len(s.rpc.Header) == 0 {
		return s, ErrCredentials
	}
	return s, nil
}

func (s *account) deadline(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	unlink := context.AfterFunc(s.ctx, cancel)
	return ctx, func() { unlink(); cancel() }
}

func (s *account) lock(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case s.gate <- struct{}{}:
		return nil
	}
}

func (s *account) unlock() { <-s.gate }

type catalogDocument struct {
	APIs    map[string]string `json:"x-tariboy-apis"`
	Methods []struct {
		Name       string         `json:"name"`
		Transports []string       `json:"x-tariboy-transports"`
		Direction  string         `json:"x-tariboy-direction"`
		Stream     *rpckit.Stream `json:"x-tariboy-stream"`
		Watch      *struct {
			Subscribe string `json:"subscribe"`
		} `json:"x-tariboy-watch"`
	} `json:"methods"`
}

func (s *account) discover(ctx context.Context) error {
	if s.c.admin != nil {
		s.catalog.Store(s.c.admin)
		return nil
	}
	if t := s.signals.Swap(nil); t != nil {
		t.retired.Store(true)
	}
	var doc catalogDocument
	if err := s.request(ctx, "/openrpc.json", nil, &doc); err != nil {
		return err
	}
	if doc.APIs == nil || doc.Methods == nil {
		return errors.New("invalid OpenRPC catalog")
	}
	if s.c.telemetry {
		s.signals.Store(DiscoverTelemetry(ctx, s.rpc))
	}
	s.catalog.Store(&doc)
	return nil
}

// Refresh discards the cached method catalog and reads it again.
func (c *Connection) Refresh(ctx context.Context) error {
	s, err := c.current()
	if err != nil {
		return err
	}
	ctx, cancel := s.deadline(ctx)
	defer cancel()
	if err := s.lock(ctx); err != nil {
		return err
	}
	defer s.unlock()
	s.catalog.Store(nil)
	return s.discover(ctx)
}

func (s *account) check(ctx context.Context, method, transport string, watch bool) error {
	doc := s.catalog.Load()
	if doc == nil {
		if err := s.discover(ctx); err != nil {
			return err
		}
		doc = s.catalog.Load()
	}
	owner, _, _ := strings.Cut(method, ".")
	if owner == "daemon" {
		owner = "core"
	}
	if doc != nil && rpckit.CompatibleAPI(doc.APIs[owner], rpckit.APIVersion(ctx)) {
		for _, m := range doc.Methods {
			if m.Name == method && m.Direction == "" && slices.Contains(m.Transports, transport) && (!watch || m.Watch != nil && m.Watch.Subscribe == "daemon.watch") {
				return nil
			}
		}
	}
	s.catalog.Store(nil)
	return fmt.Errorf("%w: %s", ErrIncompatible, method)
}

type webSocketKey struct{}

// WithWebSocket opts this call into the target's shared RPC WebSocket.
func WithWebSocket(ctx context.Context) context.Context {
	return context.WithValue(ctx, webSocketKey{}, true)
}

func (s *account) caller(ctx context.Context, method string) (Caller, error) {
	if err := s.lock(ctx); err != nil {
		return nil, err
	}
	defer s.unlock()
	transport := "http"
	if ctx.Value(webSocketKey{}) == true {
		transport = "ws"
	}
	if err := s.check(ctx, method, transport, false); err != nil {
		return nil, err
	}
	if transport == "http" {
		return s.rpc, nil
	}
	return s.socket(ctx)
}

// Call checks the method and rpckit.WithAPIVersion requirement before dispatch.
func (c *Connection) Call(ctx context.Context, method string, params, result any) (err error) {
	s, err := c.current()
	if err != nil {
		return err
	}
	ctx, cancel := s.deadline(ctx)
	defer cancel()
	var end func(error)
	select {
	case c.pending <- struct{}{}:
		defer func() {
			<-c.pending
			if end != nil && s.ctx.Err() == nil {
				end(err)
			}
		}()
	default:
		return rpckit.ErrBusy
	}
	caller, err := s.caller(ctx, method)
	if err != nil {
		return err
	}
	if s.ctx.Err() != nil {
		return net.ErrClosed
	}
	ctx, end = s.signals.Load().Begin(ctx, method)
	err = caller.Call(ctx, method, params, result)
	if e, ok := errors.AsType[*rpckit.Error](err); ok && (e.Code == rpckit.IncompatibleAPI || e.Code == -32601 || e.Code == -32003) {
		s.catalog.Store(nil)
		if e.Code == rpckit.IncompatibleAPI {
			return errors.Join(ErrIncompatible, err)
		}
	}
	return s.checkError(err)
}
