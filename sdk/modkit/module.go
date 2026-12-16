package modkit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"syscall"
	"time"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// maxRequestBody bounds the body of a command or hook call.
const maxRequestBody = 32 << 20

// shutdownGrace bounds the graceful HTTP shutdown when the context ends.
const shutdownGrace = 2 * time.Second

// HookFunc serves one hook. body is the raw request body; the result is the
// hook's answer, wrapped by WriteOK.
type HookFunc func(ctx context.Context, body json.RawMessage) (any, error)

// Module describes a module: its manifest, commands, services, routes and hooks.
type Module struct {
	// Name and Version fill the manifest and the handshake when the manifest
	// function leaves them empty.
	Name, Version string
	// Manifest returns the manifest the module declares. FullManifest (the
	// method) fills api.commands from Commands, api.service_routes from Services,
	// hooks from Hooks and the protocol version, so the manifest cannot drift
	// from the code.
	Manifest func() modproto.Manifest
	// Commands are the operator commands, served at POST /commands/<path>.
	Commands []Command
	// Services are the core-to-module services, served at POST /services/<name>.
	Services []Service
	// Routes registers the raw operator routes and the agent routes on mux,
	// with the method and path the manifest declares for them.
	Routes func(mux *http.ServeMux)
	// Hooks are the hooks the module serves, by name, at POST /hooks/<name>.
	Hooks map[string]HookFunc
	// Deliver receives, at POST /deliver, a letter to an address the module
	// registered; the daemon sends them one at a time in seq order. A nil
	// error answers 200 and the daemon moves on; an error answers 500 (an
	// Error its own status) and the daemon offers the same letter again
	// later. Without Deliver the route answers 404.
	Deliver func(ctx context.Context, l modproto.Letter) error
}

// FullManifest returns the module's manifest: the user-supplied one with the name,
// version, protocol, api.commands, api.service_routes and hooks filled in from
// the module itself.
func (m *Module) FullManifest() modproto.Manifest {
	var mf modproto.Manifest
	if m.Manifest != nil {
		mf = m.Manifest()
	}
	if mf.Name == "" {
		mf.Name = m.Name
	}
	if mf.Version == "" {
		mf.Version = m.Version
	}
	mf.ProtocolVersion = modproto.ProtocolV2
	mf.API.Commands = make([]modproto.Command, 0, len(m.Commands))
	for _, c := range m.Commands {
		mf.API.Commands = append(mf.API.Commands, c.Command)
	}
	mf.API.ServiceRoutes = make([]modproto.ServiceRoute, 0, len(m.Services))
	for _, s := range m.Services {
		mf.API.ServiceRoutes = append(mf.API.ServiceRoutes, s.ServiceRoute)
	}
	slices.SortFunc(mf.API.ServiceRoutes, func(a, b modproto.ServiceRoute) int {
		return strings.Compare(a.Name, b.Name)
	})
	mf.Hooks = make([]string, 0, len(m.Hooks))
	for name := range m.Hooks {
		mf.Hooks = append(mf.Hooks, name)
	}
	slices.Sort(mf.Hooks)
	nilToEmpty(&mf.Permissions)
	nilToEmpty(&mf.Capabilities)
	nilToEmpty(&mf.Events)
	nilToEmpty(&mf.Mail.Senders)
	nilToEmpty(&mf.API.Groups)
	nilToEmpty(&mf.API.RawRoutes)
	nilToEmpty(&mf.API.AgentRoutes)
	if mf.Requires.Modules == nil {
		mf.Requires.Modules = map[string]string{}
	}
	return mf
}

func nilToEmpty[T any](s *[]T) {
	if *s == nil {
		*s = []T{}
	}
}

// Handler serves the module protocol: /health, POST /commands/<path> for each
// command, POST /services/<name> for each service, the routes of Routes,
// POST /hooks/<name> for each hook and, with Deliver, POST /deliver. A path
// nothing serves answers 404 not_found in the operator envelope.
func (m *Module) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) { WriteOK(w, map[string]any{}) })
	for _, c := range m.Commands {
		mux.HandleFunc("POST /commands/"+c.Path, commandHandler(c))
	}
	for _, s := range m.Services {
		mux.HandleFunc("POST /services/"+s.Name, serviceHandler(s.Handler))
	}
	for name, h := range m.Hooks {
		mux.HandleFunc("POST /hooks/"+name, hookHandler(h))
	}
	if m.Deliver != nil {
		mux.HandleFunc("POST /deliver", deliverHandler(m.Deliver))
	}
	if m.Routes != nil {
		m.Routes(mux)
	}
	return notFoundFallback(mux)
}

func notFoundFallback(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, pattern := mux.Handler(r); pattern == "" {
			WriteError(w, Error{Status: http.StatusNotFound, Code: "not_found",
				Msg: "unknown route " + r.Method + " " + r.URL.Path})
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func commandHandler(c Command) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Params map[string]any `json:"params"`
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBody))
		if err == nil && len(strings.TrimSpace(string(raw))) > 0 {
			err = json.Unmarshal(raw, &body)
		}
		if err != nil {
			WriteError(w, Error{Status: 400, Code: "bad_request", Msg: "invalid command body: " + err.Error()})
			return
		}
		if body.Params == nil {
			body.Params = map[string]any{}
		}
		req := Request{Params: body.Params}
		req.Caller, req.Principal, req.Agent, req.Iteration = Identity(r)
		result, err := safely(func() (any, error) { return c.Handler(r.Context(), req) })
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteOK(w, result)
	}
}

func hookHandler(h HookFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBody))
		if err != nil {
			WriteError(w, Error{Status: 400, Code: "bad_request", Msg: "invalid hook body: " + err.Error()})
			return
		}
		result, err := safely(func() (any, error) { return h(r.Context(), raw) })
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteOK(w, result)
	}
}

// deliverHandler serves POST /deliver: the body is modproto.DeliverRequest.
func deliverHandler(deliver func(context.Context, modproto.Letter) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body modproto.DeliverRequest
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBody))
		if err == nil {
			err = json.Unmarshal(raw, &body)
		}
		if err != nil {
			WriteError(w, Error{Status: 400, Code: "bad_request", Msg: "invalid deliver body: " + err.Error()})
			return
		}
		_, err = safely(func() (any, error) { return nil, deliver(r.Context(), body.Letter) })
		if err != nil {
			WriteError(w, err)
			return
		}
		WriteOK(w, map[string]any{})
	}
}

// safely turns a handler panic into an error, so one bad call does not end the
// whole module. The error is a *panicError: WriteError answers it 500
// internal and logs the stack it carries.
func safely(f func() (any, error)) (result any, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = &panicError{value: p, stack: debug.Stack()}
		}
	}()
	return f()
}

// panicError is a handler panic with the stack of the goroutine that
// panicked.
type panicError struct {
	value any
	stack []byte
}

func (e *panicError) Error() string { return fmt.Sprintf("handler panic: %v", e.value) }

// Env is what Run hands to the start function.
type Env struct {
	// Workdir is the module's own directory (TARIBOY_MODULE_WORKDIR).
	Workdir string
	// Core is the client of the daemon's module API.
	Core Core
}

// handshake is the protocol 2 JSON line printed to stdout.
type handshake struct {
	Name            string   `json:"name"`
	Version         string   `json:"version"`
	Types           []string `json:"types"`
	ProtocolVersion int      `json:"protocol_version"`
	Socket          string   `json:"socket"`
}

// ServeConfig is the explicit configuration of Serve. Run fills it from the
// process environment; a host that runs a module in its own process (the
// daemon) or a test sets it directly.
type ServeConfig struct {
	// Name is the module name in the handshake; empty means Module.Name.
	Name string
	// Socket is the path of the module's Unix socket; its directory must be
	// private (ErrSocketDirNotPrivate).
	Socket string
	// Workdir is the module's own directory; it holds module.lock.
	Workdir string
	// DaemonSocket and Token address the daemon's module API for Env.Core.
	DaemonSocket, Token string
	// Handshake receives the protocol 2 handshake line; nil prints none.
	Handshake io.Writer
	// OnListening, when set, is called once the socket listens, before the
	// handshake line and before start runs.
	OnListening func()
}

// Run serves m until ctx ends. It reads the module launch variables and
// TARIBOY_DAEMON_SOCKET, takes the exclusive lock of <workdir>/module.lock
// (ErrLocked when another process holds it), listens on the socket (mode
// 0600), prints the protocol 2 handshake line and serves. start runs after the
// handshake; when it returns an error Run shuts the server down and returns
// it. When ctx ends Run shuts the server down gracefully (2 s) and returns nil
// once start has returned, so start must watch its context.
func Run(ctx context.Context, m *Module, start func(ctx context.Context, env Env) error) error {
	cfg := ServeConfig{DaemonSocket: os.Getenv("TARIBOY_DAEMON_SOCKET"), Handshake: os.Stdout}
	for _, field := range []struct {
		key  modproto.LaunchVariable
		dest *string
	}{
		{modproto.ModuleNameEnv, &cfg.Name}, {modproto.ModuleSocketEnv, &cfg.Socket},
		{modproto.ModuleWorkdirEnv, &cfg.Workdir}, {modproto.ModuleTokenEnv, &cfg.Token},
	} {
		value, err := field.key.Lookup()
		if err != nil {
			return err
		}
		*field.dest = value
	}
	return Serve(ctx, m, start, cfg)
}

// Serve is Run with an explicit configuration: the same socket directory
// check, lock, listening, handshake (only when cfg.Handshake is set), start
// and shutdown.
func Serve(ctx context.Context, m *Module, start func(ctx context.Context, env Env) error, cfg ServeConfig) error {
	if cfg.Socket == "" || cfg.Workdir == "" {
		return errors.New("modkit: TARIBOY_MODULE_SOCKET and TARIBOY_MODULE_WORKDIR must be set")
	}
	if err := checkSocketDir(filepath.Dir(cfg.Socket)); err != nil {
		return err
	}
	if err := os.MkdirAll(cfg.Workdir, 0o700); err != nil {
		return err
	}
	unlock, err := lockWorkdir(cfg.Workdir)
	if err != nil {
		return err
	}
	defer unlock()
	ln, err := listenUnix(cfg.Socket)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: m.Handler(), ReadHeaderTimeout: 10 * time.Second}
	served := make(chan struct{})
	var serveResult error
	go func() {
		serveResult = srv.Serve(ln)
		close(served)
	}()
	stop := func() {
		sctx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
		defer cancel()
		if srv.Shutdown(sctx) != nil {
			_ = srv.Close()
		}
		<-served
	}
	if cfg.OnListening != nil {
		cfg.OnListening()
	}
	name := cfg.Name
	if name == "" {
		name = m.Name
	}
	if cfg.Handshake != nil {
		line, _ := json.Marshal(handshake{Name: name, Version: m.FullManifest().Version, Types: []string{},
			ProtocolVersion: modproto.ProtocolV2, Socket: cfg.Socket})
		if _, err := fmt.Fprintf(cfg.Handshake, "%s\n", line); err != nil {
			stop()
			return err
		}
	}
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	startDone := make(chan error, 1)
	go func() {
		if start == nil {
			<-sctx.Done()
			startDone <- nil
			return
		}
		startDone <- start(sctx, Env{Workdir: cfg.Workdir, Core: NewClient(cfg.DaemonSocket, cfg.Token)})
	}()
	return supervise(ctx, cancel, stop, served, &serveResult, startDone)
}

// supervise waits for the context, a dead server or a start that failed, then
// stops the server and waits for start to return. A start that returns nil
// leaves the server running until the context ends.
func supervise(ctx context.Context, cancelStart context.CancelFunc, stop func(), served <-chan struct{},
	serveResult *error, startDone chan error) error {
	var result error
	startReturned := false
wait:
	for {
		select {
		case <-ctx.Done():
			break wait
		case <-served:
			result = *serveResult
			break wait
		case err := <-startDone:
			startReturned = true
			if err != nil {
				result = err
				break wait
			}
			startDone = nil // start finished cleanly: keep serving
		}
	}
	cancelStart()
	stop()
	if !startReturned && startDone != nil {
		if err := <-startDone; result == nil {
			result = err
		}
	}
	return result
}

// ErrSocketDirNotPrivate means the directory of the module socket is open to
// group or other, or is not owned by the current user.
var ErrSocketDirNotPrivate = errors.New("modkit: socket directory is not private")

// checkSocketDir requires dir to be owned by the current user with no group or
// other access, so the socket is never reachable between Listen and Chmod. It
// does not touch the process umask, which is process-global.
func checkSocketDir(dir string) error {
	fi, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%w: %s has mode %04o", ErrSocketDirNotPrivate, dir, fi.Mode().Perm())
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return fmt.Errorf("%w: %s is owned by uid %d", ErrSocketDirNotPrivate, dir, st.Uid)
	}
	return nil
}

// listenUnix removes a stale socket file (the caller holds the lock, so it is
// not a live module's) and listens with mode 0600.
func listenUnix(path string) (net.Listener, error) {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

// Main is the main function of a module binary. With the single argument
// "manifest" it prints the manifest JSON to stdout and returns, which is how
// the daemon discovers a bundled module. Otherwise it runs the module until
// SIGTERM or SIGINT, and exits with status 1 when Run fails.
func Main(m *Module, start func(ctx context.Context, env Env) error) {
	os.Exit(realMain(os.Args[1:], os.Stdout, os.Stderr, m, start))
}

func realMain(args []string, stdout, stderr io.Writer, m *Module, start func(ctx context.Context, env Env) error) int {
	if len(args) == 1 && args[0] == "manifest" {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(m.FullManifest()); err != nil {
			fmt.Fprintln(stderr, "manifest:", err)
			return 1
		}
		return 0
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer cancel()
	if err := Run(ctx, m, start); err != nil {
		fmt.Fprintln(stderr, "module:", err)
		return 1
	}
	return 0
}
