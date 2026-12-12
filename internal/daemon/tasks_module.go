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
	events := newIterationEvents(tk, proc.log)
	events.Completed = heldCompleted(events.Completed, proc.beforeIterationCompleted)
	// An agent's Goal selection in the middle of an iteration (POST
	// /tools/goal/set) sets the iteration's focus through the module's core
	// client, bound below before the module serves.
	goalSet := &tasksmodule.GoalSetter{Tasks: tk.service, Goals: tk.goalStore, Log: proc.log}
	m := tasksmodule.New(tasksmodule.Config{
		Version:        version.Version,
		Control:        tk.service,
		WorkflowImages: tk.workflowImages,
		BaseDir:        proc.paths.Base,
		Letters:        tk.service,
		Events:         tk.hub,
		Ledger:         tk.mailroom,
		Metrics:        tk.service,
		Assessment:     tk.service,
		Titles:         tk.service,
		Nightly:        tk.service.CleanupExpired,
		// The hooks of an iteration's start: the loop asks mail.tidy before
		// each message peek and before the letters of a preparation are
		// read, then iteration.prepare; the prompt preview asks
		// iteration.prepare with dry_run. Both apply the pending iteration
		// events first (a dry run does not).
		Prepare: &tasksmodule.Preparer{Goals: tk.goalStore, Tasks: tk.service, Workflow: tk.workflowImages,
			Drain: guardedDrain(events.Drain, proc.beforeDrain), Log: proc.log},
		// The removal check: the core asks it, before a remove or purge,
		// whether the agent still belongs to a task queue pool.
		RemoveCheck: &tasksmodule.RemovalChecker{Pools: tk.service},
		GoalSet:     goalSet,
		Log:         proc.log,
	})
	manifest, err := plugins.ManifestOf(m.FullManifest())
	if err != nil {
		return nil, fmt.Errorf("tasks module: %w", err)
	}
	manifest.OperatorDeadlines = tasksmodule.OperatorDeadlines()
	env, err := pl.host.AddEmbedded(manifest)
	if err != nil {
		return nil, fmt.Errorf("tasks module: %w", err)
	}
	// The notification publisher and the Goal reconciler send as the module,
	// and the task service registers its budgets, from now on; until the
	// module API listens, their calls find it unreachable and are repeated.
	core := modkit.NewClient(env.DaemonSocket, env.Token)
	tk.mailroom.bind(core)
	// The iteration events are read through the same client; nothing drains
	// before the module serves, and startWorkers runs the reader later.
	events.Core = core
	tk.iterationEvents = events
	// The customer follower reads through the same client; buildTasks built
	// it without one, and startWorkers runs it later.
	if tk.customerEvents != nil {
		tk.customerEvents.Core = core
	}
	goalSet.Focus = core.SetIterationFocus
	goalSet.Agents = core
	// Projection repair captures each view/revision before this drain and
	// never refreshes it afterwards (tasksmodule.ProjectionWorker.Sync).
	if tk.goalProjection != nil {
		tk.goalProjection.BeforeSync = guardedDrain(events.Drain, proc.beforeDrain)
	}
	// The module outlives the daemon context: stop ends it, after the
	// listeners have closed.
	sctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	m.BindWorkflowImages(sctx, core)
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

// newIterationEvents is the tasks module's reader of the events
// iteration.finished, agent.changed and agent.config_changed, without its core client
// (startTasksModule sets it): the end of an iteration is recorded, then the
// Goal of the agent is reconciled and the workflow dispatcher woken; a change
// of an agent, or a cursor the log moved past, wakes the Goal reconciler and
// the dispatcher; a Goal configuration transition resets the selection and
// re-selects from current tasks. Prepare preloads each finished
// iteration's Goal work before the application lock; its completion
// reconciles inline under that lock but never calls the module
// back: the Goal letter it sends reaches the core, and the core's wake of
// the engine is a signal, so a drain of the next preparation waits for it
// instead of running inside it. When the reconcile is slow, the drain returns
// at its own deadline (tasksmodule.Preparer) and the application goes on in
// the background under the reader's lifetime, the context of Run; Run, which
// the "workers" step waits for, waits for it before it returns.
func newIterationEvents(tk *taskParts, log *slog.Logger) *tasksmodule.IterationEvents {
	ev := &tasksmodule.IterationEvents{
		Cursor:  tk.service,
		End:     tk.service.RecordIterationEnd,
		Changed: tk.goalSignal,
		Resync:  tk.goalSignal,
		Log:     log,
	}
	// Completed is the workflow dispatch wake of a finished iteration,
	// after its reconcile. startTasksModule wraps it with the
	// beforeIterationCompleted seam.
	ev.Completed = func(agent, iterationID string) {
		if tk.dispatch != nil {
			tk.dispatch.Signal()
		}
	}
	ev.Prepare = func(ctx context.Context, e modproto.Event, _ uint64) (func() error, error) {
		switch e.Type {
		case modproto.EventIterationFinished:
			if tk.goal == nil {
				return func() error { return nil }, nil
			}
			iterationID, _ := e.Data["iteration"].(string)
			work, err := tk.goal.Prepare(ctx, e.Agent, iterationID)
			if err != nil {
				return nil, err
			}
			return func() error {
				err := tk.goal.Complete(ctx, work)
				if ev.Completed != nil {
					ev.Completed(e.Agent, iterationID)
				}
				return err
			}, nil
		case modproto.EventAgentConfigChanged:
			if tk.goal == nil {
				return func() error { return nil }, nil
			}
			enabled, ok := e.Data["enabled"].(bool)
			if !ok {
				return nil, fmt.Errorf("agent.config_changed for %s has no enabled value", e.Agent)
			}
			complete, err := tk.goal.PrepareGoalConfigChange(ctx, e.Agent, enabled)
			if err != nil {
				return nil, err
			}
			return func() error {
				if err := complete(); err != nil {
					return err
				}
				if tk.dispatch != nil {
					tk.dispatch.Signal()
				}
				return nil
			}, nil
		case modproto.EventAgentChanged:
			return func() error {
				if tk.goalSignal != nil {
					tk.goalSignal()
				}
				return nil
			}, nil
		}
		return func() error { return nil }, nil
	}
	return ev
}

// newCustomerEvents is the tasks module's follower of customer.renamed,
// without its core client (startTasksModule sets it): each event renames a
// previous customer principal in the task tables, and a resync after an
// expired cursor discovers and adopts every previous principal still
// present. The daemon's barrier (CustomerEvents.Adopted) gates the
// publisher and the Goal reconciler in buildTasks.
func newCustomerEvents(svc *tasks.Service, log *slog.Logger) *tasksmodule.CustomerEvents {
	return &tasksmodule.CustomerEvents{
		Cursor: svc,
		Apply:  svc.ApplyCustomerRename,
		Resync: func(ctx context.Context) error {
			return svc.ResyncCustomerAdoption(ctx, "user:"+accountCustomerLogin())
		},
		Log: log,
	}
}

// followCustomerEvents runs the customer follower until ctx ends. It reads
// through the module's core client; until the module API listens, the
// follower retries.
func followCustomerEvents(ctx context.Context, o Options, tk *taskParts, log *slog.Logger) {
	if tk.customerEvents == nil {
		log.Error("customer events not followed: the tasks module did not build its follower")
		return
	}
	if o.beforeCustomerEvents != nil {
		o.beforeCustomerEvents(ctx)
	}
	if err := tk.customerEvents.Run(ctx); err != nil {
		log.Error("customer events not followed", "err", err)
	}
}

// gatedTaskWorker waits for the customer adoption barrier (or the end of
// ctx), records the start through the beforeTaskWorker seam, then runs the
// worker. The publisher and the Goal reconciler also wait inside Flush and
// Reconcile, so a direct call cannot bypass the barrier either.
func gatedTaskWorker(ctx context.Context, tk *taskParts, o Options, name string, run func()) {
	if tk.customerEvents != nil {
		select {
		case <-tk.customerEvents.Adopted():
		case <-ctx.Done():
			return
		}
	}
	if o.beforeTaskWorker != nil {
		o.beforeTaskWorker(name)
	}
	run()
}

// followIterationEvents runs the reader of the iteration events
// (newIterationEvents) until ctx ends. It reads through the module's core
// client; until the module API listens, the reader retries.
func followIterationEvents(ctx context.Context, o Options, tk *taskParts, log *slog.Logger) {
	if tk.iterationEvents == nil {
		log.Error("iteration events not followed: the tasks module did not start")
		return
	}
	if o.beforeIterationEvents != nil {
		o.beforeIterationEvents(ctx)
	}
	if err := tk.iterationEvents.Run(ctx); err != nil {
		log.Error("iteration events not followed", "err", err)
	}
}

// guardedDrain is drain, after before when it is set (Options.beforeDrain).
func guardedDrain(drain, before func(context.Context) error) func(context.Context) error {
	if before == nil {
		return drain
	}
	return func(ctx context.Context) error {
		if err := before(ctx); err != nil {
			return err
		}
		return drain(ctx)
	}
}

// heldCompleted is completed, after before when it is set
// (Options.beforeIterationCompleted). It wraps the dispatch wake that
// follows the Goal reconcile of Task 4's preloaded completion.
func heldCompleted(completed, before func(agent, iterationID string)) func(agent, iterationID string) {
	if before == nil {
		return completed
	}
	return func(agent, iterationID string) {
		before(agent, iterationID)
		completed(agent, iterationID)
	}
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

// Agent implements the narrow agent read of the Goal projection worker and
// of GoalSetter.
func (c *lateCore) Agent(ctx context.Context, name string) (modproto.AgentView, error) {
	core, err := c.get()
	if err != nil {
		return modproto.AgentView{}, err
	}
	return core.Agent(ctx, name)
}

// Agents implements the narrow agent list read of the Goal projection worker.
func (c *lateCore) Agents(ctx context.Context) ([]modproto.AgentView, error) {
	core, err := c.get()
	if err != nil {
		return nil, err
	}
	return core.Agents(ctx)
}

// RecentAgentIterations forwards the recent history projection of the
// Goal reconciler.
func (c *lateCore) RecentAgentIterations(ctx context.Context, name string) ([]modproto.IterationView, error) {
	core, err := c.get()
	if err != nil {
		return nil, err
	}
	return core.RecentAgentIterations(ctx, name)
}

// TerminalAgentIterations forwards the terminal history projection of the
// Goal reconciler.
func (c *lateCore) TerminalAgentIterations(ctx context.Context, name string) ([]modproto.IterationView, error) {
	core, err := c.get()
	if err != nil {
		return nil, err
	}
	return core.TerminalAgentIterations(ctx, name)
}

// ProjectAgentField implements the Goal projection write of the worker.
func (c *lateCore) ProjectAgentField(ctx context.Context, agent, field string, req modproto.AgentFieldProjectionRequest) (modproto.AgentView, error) {
	core, err := c.get()
	if err != nil {
		return modproto.AgentView{}, err
	}
	return core.ProjectAgentField(ctx, agent, field, req)
}

// AIUsageByLabel implements tasks.Ledger.
func (c *lateCore) AIUsageByLabel(ctx context.Context, q modproto.AIUsageQuery) ([]modproto.AIUsageRow, error) {
	core, err := c.get()
	if err != nil {
		return nil, err
	}
	return core.AIUsageByLabel(ctx, q)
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
