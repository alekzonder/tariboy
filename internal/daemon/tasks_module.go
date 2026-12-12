package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	tasksmodule "github.com/alekzonder/tariboy/internal/modules/tasks"
	"github.com/alekzonder/tariboy/internal/plugins"
)

// DispatchWorkflowRecorder handles the private Tasks invocation before daemon startup.
func DispatchWorkflowRecorder() { tasksmodule.DispatchWorkflowRecorder() }

// startTasksModule serves the Native Tasks module inside the daemon process:
// it registers the module with the plugin host (before StartAll, so an
// operator plugin of the same name never starts), serves it on its socket and
// activates its routes in the gateway once the socket listens. It runs after
// the API server exists, because the gateway asks the server which routes are
// taken, and before the operator listeners bind, so no request finds the task routes
// missing. It runs with modules off too: tasks are part of the core.
//
// The returned stop withdraws the module, revokes its token, ends the server
// and waits for it. An error is a daemon start error; what was started is
// stopped first.
func startTasksModule(ctx context.Context, proc *process, tk *taskParts, pl *pluginParts, coreSocket string) (stop func(), err error) {
	m := tk.module
	manifest, err := plugins.ManifestOf(m.FullManifest())
	if err != nil {
		return nil, fmt.Errorf("tasks module: %w", err)
	}
	manifest.OperatorDeadlines = tasksmodule.OperatorDeadlines()
	env, err := pl.host.AddEmbedded(manifest)
	if err != nil {
		return nil, fmt.Errorf("tasks module: %w", err)
	}
	env.DaemonSocket = coreSocket
	// The module outlives the daemon context: stop ends it, after the
	// operator and agent listeners have closed.
	sctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	tk.runtime.Bind(ctx, sctx, modkit.NewClient(env.DaemonSocket, env.Token))
	listening := make(chan struct{})
	srv := runEmbeddedServer(func() error {
		defer m.StopWorkflowImages() // also covers failure before Serve starts the callback
		return modkit.Serve(sctx, m.Module, func(ctx context.Context, _ modkit.Env) error {
			// On listener loss Serve cancels this context before closing stalled connections.
			<-ctx.Done()
			m.StopWorkflowImages()
			return nil
		}, modkit.ServeConfig{
			Name: env.Name, Socket: env.Socket, Workdir: env.Workdir,
			DaemonSocket: env.DaemonSocket, Token: env.Token,
			OnListening: func() { close(listening) },
		})
	})
	stop = func() {
		srv.markStopping()
		pl.host.StopEmbedded(tasksmodule.Name)
		cancel()
		if err := srv.wait(); err != nil {
			proc.log.Warn("tasks module stop", "err", err)
		}
	}
	select {
	case <-listening:
	case <-srv.finished:
		cancel()
		pl.host.StopEmbedded(tasksmodule.Name)
		err := srv.err
		if err == nil {
			err = errors.New("stopped before it listened")
		}
		return nil, fmt.Errorf("tasks module: %w", err)
	}
	if err := pl.host.ServeEmbedded(tasksmodule.Name); err != nil {
		stop()
		return nil, fmt.Errorf("tasks module: %w", err)
	}
	// A server that ends on its own is logged as an error and the module is
	// marked down (MarkEmbeddedDown): its token is revoked and plugin.ls
	// shows it stopped, but its manifest stays active in the gateway, so the
	// operator task routes and an agent's /tools/tasks/ calls answer 503
	// module_unavailable until the daemon restarts. The stop step still
	// withdraws it.
	go srv.watch(embeddedDied(proc.log, pl.host, tasksmodule.Name))
	if proc.onTasksModule != nil {
		proc.onTasksModule(env)
	}
	return stop, nil
}

// observedPrepare is prepare, with before called before each call and
// observe after it when they are set (Options.beforePrepare,
// Options.onPrepare).
func observedPrepare(prepare func(context.Context, modproto.IterationPrepareRequest) (modproto.IterationPrepareResponse, bool, error),
	before func(modproto.IterationPrepareRequest),
	observe func(modproto.IterationPrepareRequest, modproto.IterationPrepareResponse, bool, error),
) func(context.Context, modproto.IterationPrepareRequest) (modproto.IterationPrepareResponse, bool, error) {
	if before == nil && observe == nil {
		return prepare
	}
	return func(ctx context.Context, req modproto.IterationPrepareRequest) (modproto.IterationPrepareResponse, bool, error) {
		if before != nil {
			before(req)
		}
		resp, handled, err := prepare(ctx, req)
		if observe != nil {
			observe(req, resp, handled, err)
		}
		return resp, handled, err
	}
}

// embeddedMarker is the part of the plugin host the watcher of an embedded
// module server uses.
type embeddedMarker interface{ MarkEmbeddedDown(name string) }

// embeddedDied is the watcher's callback for the server of the embedded
// module name: it logs the death as an error and marks the module down.
func embeddedDied(log *slog.Logger, host embeddedMarker, name string) func(error) {
	return func(err error) {
		log.Error("embedded module server stopped", "scope", "tasks-module", "module", name, "err", err)
		host.MarkEmbeddedDown(name)
	}
}

// embeddedServer is the server goroutine of an embedded module.
type embeddedServer struct {
	// finished is closed once serve has returned; err is its result.
	finished chan struct{}
	err      error
	// stopping is closed by markStopping, before the daemon ends the server.
	stopping chan struct{}
	once     sync.Once
}

// runEmbeddedServer runs serve in a goroutine.
func runEmbeddedServer(serve func() error) *embeddedServer {
	s := &embeddedServer{finished: make(chan struct{}), stopping: make(chan struct{})}
	go func() {
		s.err = serve()
		close(s.finished)
	}()
	return s
}

// markStopping records that the daemon is ending the server.
func (s *embeddedServer) markStopping() { s.once.Do(func() { close(s.stopping) }) }

// wait waits for serve to return and returns its result.
func (s *embeddedServer) wait() error {
	<-s.finished
	return s.err
}

// watch calls died with the result of serve when serve returns before
// markStopping, and returns without calling it once the daemon stops the
// server.
func (s *embeddedServer) watch(died func(error)) {
	select {
	case <-s.finished:
		select {
		case <-s.stopping:
			return
		default:
		}
		err := s.err
		if err == nil {
			err = errors.New("the module server returned")
		}
		died(err)
	case <-s.stopping:
	}
}
