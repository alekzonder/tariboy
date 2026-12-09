package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/alekzonder/tariboy/internal/aiproxy"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	tasksmodule "github.com/alekzonder/tariboy/internal/modules/tasks"
	"github.com/alekzonder/tariboy/internal/plugins"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/tasks"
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
		Letters: tk.service,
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
	// The notification publisher and the Goal reconciler send as the module,
	// and the task service registers its budgets, from now on; until the
	// module API listens, their calls find it unreachable and are repeated.
	tk.mailroom.bind(modkit.NewClient(env.DaemonSocket, env.Token))
	// The module outlives the daemon context: stop ends it, after the
	// listeners have closed.
	sctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	listening := make(chan struct{})
	srv := runEmbeddedServer(func() error {
		return modkit.Serve(sctx, m.Module, nil, modkit.ServeConfig{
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

// followBudgetEvents runs the tasks module's follower of the
// ai.limit.exhausted events (tasksmodule.FollowBudgetEvents) until ctx ends:
// a refusal of the AI proxy for a spent task budget pauses or blocks the
// task. It reads through the module's core client, which startTasksModule
// bound; until the module API listens, the follower retries.
func followBudgetEvents(ctx context.Context, o Options, tk *taskParts, log *slog.Logger) {
	core, err := tk.mailroom.get()
	if err != nil {
		log.Error("task budget events not followed: the tasks module has no core client", "err", err)
		return
	}
	svc := &budgetEventHandler{Service: tk.service, hook: o.budgetEventHook, log: log}
	if err := tasksmodule.FollowBudgetEvents(ctx, core, svc, log); err != nil {
		log.Error("task budget events not followed", "err", err)
	}
}

// budgetEventHandler is the task service the budget follower calls. A
// failed reaction the follower reads again (an unreachable core) is logged
// here; the follower logs the one it skips. Nothing is logged once ctx
// ended: the daemon is stopping.
type budgetEventHandler struct {
	*tasks.Service
	hook func(key string) error
	log  *slog.Logger
}

// HandleBudgetExhausted pauses or blocks the task key.
func (h *budgetEventHandler) HandleBudgetExhausted(ctx context.Context, key string) error {
	var err error
	if h.hook != nil {
		err = h.hook(key)
	}
	if err == nil {
		err = h.Service.HandleBudgetExhausted(ctx, key)
	}
	if err != nil && ctx.Err() == nil && tasks.MailUnreachable(err) {
		h.log.Warn("task budget exhausted: pause or block failed; the event is read again", "task", key, "err", err)
	}
	return err
}

// lateCore is the module's core client for workers that are built before the
// module has its token. bind sets it once; until then every call fails with
// modkit.ErrCoreNotReady, which the workers treat as an unreachable core.
type lateCore struct {
	mu   sync.Mutex
	core modkit.Core
}

// bind makes the calls reach core.
func (c *lateCore) bind(core modkit.Core) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.core = core
}

func (c *lateCore) get() (modkit.Core, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.core == nil {
		return nil, modkit.ErrCoreNotReady
	}
	return c.core, nil
}

// SendMail implements tasks.Mailroom.
func (c *lateCore) SendMail(ctx context.Context, req modproto.MailSendRequest) (modproto.MailSendResponse, error) {
	core, err := c.get()
	if err != nil {
		return modproto.MailSendResponse{}, err
	}
	return core.SendMail(ctx, req)
}

// CloseMail implements tasks.Mailroom.
func (c *lateCore) CloseMail(ctx context.Context, req modproto.MailCloseRequest) (int, error) {
	core, err := c.get()
	if err != nil {
		return 0, err
	}
	return core.CloseMail(ctx, req)
}

// Letters implements tasks.Mailroom.
func (c *lateCore) Letters(ctx context.Context, q modproto.MailLettersQuery) ([]modproto.Letter, error) {
	core, err := c.get()
	if err != nil {
		return nil, err
	}
	return core.Letters(ctx, q)
}

// SetMailAddresses implements tasks.Mailroom.
func (c *lateCore) SetMailAddresses(ctx context.Context, addresses []string) error {
	core, err := c.get()
	if err != nil {
		return err
	}
	return core.SetMailAddresses(ctx, addresses)
}

// AddMailAddress implements tasks.Mailroom.
func (c *lateCore) AddMailAddress(ctx context.Context, address string) error {
	core, err := c.get()
	if err != nil {
		return err
	}
	return core.AddMailAddress(ctx, address)
}

// MailPosition implements tasks.Mailroom.
func (c *lateCore) MailPosition(ctx context.Context) (int64, error) {
	core, err := c.get()
	if err != nil {
		return 0, err
	}
	return core.MailPosition(ctx)
}

// SetAILimits implements tasks.Ledger.
func (c *lateCore) SetAILimits(ctx context.Context, limits []modproto.AILimit) (int, error) {
	core, err := c.get()
	if err != nil {
		return 0, err
	}
	return core.SetAILimits(ctx, limits)
}

// AIUsageSum implements tasks.Ledger.
func (c *lateCore) AIUsageSum(ctx context.Context, label string, sets []modproto.AIUsageSet) (map[string]float64, error) {
	core, err := c.get()
	if err != nil {
		return nil, err
	}
	return core.AIUsageSum(ctx, label, sets)
}

// AIUsageByLabel implements tasks.Ledger.
func (c *lateCore) AIUsageByLabel(ctx context.Context, q modproto.AIUsageQuery) ([]modproto.AIUsageRow, error) {
	core, err := c.get()
	if err != nil {
		return nil, err
	}
	return core.AIUsageByLabel(ctx, q)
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
