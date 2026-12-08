package daemon

import (
	"context"
	"errors"
	"fmt"

	"github.com/alekzonder/tariboy/internal/aiproxy"
	"github.com/alekzonder/tariboy/internal/modkit"
	tasksmodule "github.com/alekzonder/tariboy/internal/modules/tasks"
	"github.com/alekzonder/tariboy/internal/plugins"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/version"
)

// startTasksModule serves the Native Tasks module inside the daemon process:
// it registers the module with the plugin host (before StartAll, so an
// operator plugin of the same name never starts), serves it on its socket and
// activates its routes in the gateway once the socket listens. It runs after
// the API server exists, because the gateway asks the server which routes are
// taken, and before the listeners bind, so no request finds the task routes
// missing. It runs with modules off too: tasks are part of the core.
//
// The returned stop withdraws the module, revokes its token, ends the server
// and waits for it. An error is a daemon start error; what was started is
// stopped first.
func startTasksModule(ctx context.Context, proc *process, c *coreParts, tk *taskParts, pl *pluginParts) (stop func(), err error) {
	m := tasksmodule.New(tasksmodule.Config{
		Version: version.Version,
		Control: tk.service,
		Events:  tk.hub,
		Usage:   taskUsage(c.st),
		Log:     proc.log,
	})
	manifest, err := plugins.ManifestOf(m.FullManifest())
	if err != nil {
		return nil, fmt.Errorf("tasks module: %w", err)
	}
	env, err := pl.host.AddEmbedded(manifest)
	if err != nil {
		return nil, fmt.Errorf("tasks module: %w", err)
	}
	// The module outlives the daemon context: stop ends it, after the
	// listeners have closed.
	sctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	listening := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- modkit.Serve(sctx, m.Module, nil, modkit.ServeConfig{
			Name: env.Name, Socket: env.Socket, Workdir: env.Workdir,
			DaemonSocket: env.DaemonSocket, Token: env.Token,
			OnListening: func() { close(listening) },
		})
	}()
	stop = func() {
		pl.host.StopEmbedded(tasksmodule.Name)
		cancel()
		if err := <-done; err != nil {
			proc.log.Warn("tasks module stop", "err", err)
		}
	}
	select {
	case <-listening:
	case err := <-done:
		cancel()
		pl.host.StopEmbedded(tasksmodule.Name)
		if err == nil {
			err = errors.New("stopped before it listened")
		}
		return nil, fmt.Errorf("tasks module: %w", err)
	}
	if err := pl.host.ServeEmbedded(tasksmodule.Name); err != nil {
		stop()
		return nil, fmt.Errorf("tasks module: %w", err)
	}
	if proc.onTasksModule != nil {
		proc.onTasksModule(env)
	}
	return stop, nil
}

// taskUsage reads the AI usage per task and agent for tasks.activity from the
// proxy's request log, with the stored-time bounds the module passes on.
func taskUsage(st *store.Store) func(agent, since, until string) ([]tasksmodule.Usage, error) {
	return func(agent, since, until string) ([]tasksmodule.Usage, error) {
		rows, err := aiproxy.NewStore(st, nil).TaskUsage(aiproxy.UsageFilter{Agent: agent, Since: since, Until: until})
		if err != nil {
			return nil, err
		}
		out := make([]tasksmodule.Usage, 0, len(rows))
		for _, r := range rows {
			out = append(out, tasksmodule.Usage{
				TaskKey: r.TaskKey, Agent: r.Agent, Iterations: r.Iterations, Requests: r.Requests,
				Tokens: r.Tokens, CostUSD: r.CostUSD, FirstTS: r.FirstTS, LastTS: r.LastTS,
			})
		}
		return out, nil
	}
}
