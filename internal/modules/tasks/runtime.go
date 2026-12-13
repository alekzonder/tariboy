package tasksmodule

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
)

// RuntimeConfig supplies the host resources used by embedded Tasks.
type RuntimeConfig struct {
	DB, Read                                *sql.DB
	BaseDir, WorkflowsDir                   string // Absolute paths selected by the host.
	Version, CustomerLogin, LegacyPrincipal string
	Log                                     *slog.Logger
	StopReason                              func() string
	// PendingPrincipals returns after closing all event rows on the shared writer.
	PendingPrincipals func(int64) (map[string]bool, error)
	Hooks             RuntimeHooks
}

// RuntimeHooks are optional test callbacks for the embedded worker lifecycle.
type RuntimeHooks struct {
	BeforeLimitsSync         func(context.Context)
	BeforeDrain              func(context.Context) error
	BeforeIterationCompleted func(agent, iterationID string)
	BeforeGoalReconcile      func()
	BeforeCustomerEvents     func(context.Context)
	BeforeTaskWorker         func(name string)
	BeforeIterationEvents    func(context.Context)
	BudgetEventHook          func(key string) error
}

// Runtime owns the Tasks service and its workers. The host opens the module
// after preparing its image store, binds the client, then launches workers.
type Runtime struct {
	cfg             RuntimeConfig
	service         *tasks.Service
	hub             *tasks.Hub
	mailroom        lateCore
	publisher       *Publisher
	goal            *Reconciler
	goalStore       *GoalStore
	goalProjection  *ProjectionWorker
	dispatch        *workflowIngressSignal
	customerEvents  *CustomerEvents
	iterationEvents *IterationEvents
	module          *Module
}

// NewRuntime migrates task keys and prepares the service before the core API listens.
func NewRuntime(ctx context.Context, cfg RuntimeConfig) (*Runtime, error) {
	if !filepath.IsAbs(cfg.BaseDir) {
		return nil, fmt.Errorf("task data directory must be absolute")
	}
	if !filepath.IsAbs(cfg.WorkflowsDir) {
		return nil, fmt.Errorf("workflow image directory must be absolute")
	}
	if err := tasks.MigrateLegacyKeys(cfg.DB, time.Now); err != nil {
		return nil, fmt.Errorf("migrate task keys: %w", err)
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	svc := tasks.NewService(cfg.DB, cfg.CustomerLogin, time.Now)
	r := &Runtime{cfg: cfg, service: svc, hub: tasks.NewHub(svc), dispatch: newWorkflowIngressSignal()}
	svc.SetReader(cfg.Read)
	svc.SetHub(r.hub)
	svc.SetRunBaseDir(cfg.BaseDir)
	svc.SetLogger(cfg.Log)
	svc.SetMailroom(&r.mailroom)
	svc.SetLedger(&r.mailroom)
	r.customerEvents = &CustomerEvents{
		Cursor: svc, Apply: svc.ApplyCustomerRename, Log: cfg.Log,
		Resync: func(ctx context.Context) error { return svc.ResyncCustomerAdoption(ctx, cfg.LegacyPrincipal) },
	}
	adopted := r.customerEvents.Adopted()
	r.publisher = NewPublisher(cfg.DB, &r.mailroom, time.Now, cfg.Log)
	r.publisher.SetAdoptionBarrier(adopted)
	r.publisher.SetCloser(svc)
	r.publisher.SetQueueAddresses(svc)
	r.publisher.SetLimits(hookedLimits(svc, cfg.Hooks.BeforeLimitsSync))
	svc.SetOutboxSignal(r.publisher.Signal)

	r.goalStore = NewGoalStore(cfg.DB, cfg.Read)
	r.goalProjection = &ProjectionWorker{
		Store: r.goalStore, Agents: &r.mailroom, Project: r.mailroom.ProjectAgentField, Log: cfg.Log,
	}
	r.goalStore.SetProjectionSink(r.goalProjection)
	r.goal = NewReconciler(ReconcilerConfig{
		Agents: &r.mailroom, GoalStore: r.goalStore, Mail: &r.mailroom, Clock: time.Now, Log: cfg.Log,
		Adopted: adopted, BeforeReconcile: cfg.Hooks.BeforeGoalReconcile,
	})
	r.publisher.SetAfterCloses(r.goal.Signal)
	signal := withWorkflowDispatch(r.goal.Signal, r.dispatch.Signal)
	svc.SetGoalSignal(signal)
	r.iterationEvents = r.newIterationEvents(signal)
	if err := svc.EnsureDefaultQueue(ctx); err != nil {
		cfg.Log.Error("seed default task queue", "err", err)
	}
	return r, nil
}

// A failed projection cannot stand in for an empty registry. A pending
// rename protects any open wait that the customer follower must adopt.
func (r *Runtime) closeOrphanWaits(ctx context.Context, core *modkit.Client) {
	cfg := r.cfg
	agents, err := core.Agents(ctx)
	if err != nil {
		cfg.Log.Error("build startup agent snapshot, skipping orphan wait cleanup", "err", err)
		return
	}
	groups, err := core.Groups(ctx)
	if err != nil {
		cfg.Log.Error("build startup agent snapshot, skipping orphan wait cleanup", "err", err)
		return
	}
	cursor, err := r.service.EventCursor(customerCursor)
	if err != nil {
		cfg.Log.Error("read the customer cursor, skipping orphan wait cleanup", "err", err)
		return
	}
	previous, err := cfg.PendingPrincipals(cursor)
	var pending bool
	if err == nil {
		pending, err = pendingCustomerWaits(ctx, cfg.DB, previous)
	}
	switch {
	case err != nil:
		cfg.Log.Error("read pending customer renames, skipping orphan wait cleanup", "err", err)
	case pending:
		cfg.Log.Info("skipping orphan wait cleanup until the customer adoption is applied")
	default:
		snapshot := tasks.NewAgentSnapshot(agents, groups)
		if _, err := tasks.CloseOrphanWaits(ctx, cfg.DB, snapshot, nil, cfg.CustomerLogin, time.Now, cfg.Log); err != nil {
			cfg.Log.Error("close waits on missing principals", "err", err)
		}
	}
}

// OpenModule opens the workflow store shared by handlers, preparation and scripts.
func (r *Runtime) OpenModule(ctx context.Context) *Module {
	svc := r.service
	images := svc.OpenWorkflowImages(ctx, r.cfg.WorkflowsDir)
	r.module = New(Config{
		Version: r.cfg.Version, Control: svc, WorkflowImages: images, BaseDir: r.cfg.BaseDir,
		Letters: svc, Events: r.hub, Ledger: &r.mailroom,
		Metrics: svc, Assessment: svc, Titles: svc, Nightly: svc.CleanupExpired,
		Prepare:     &Preparer{Goals: r.goalStore, Tasks: svc, Workflow: images, Log: r.cfg.Log},
		RemoveCheck: &RemovalChecker{Pools: svc},
		GoalSet:     &GoalSetter{Tasks: svc, Goals: r.goalStore, Log: r.cfg.Log},
		Log:         r.cfg.Log,
	})
	return r.module
}

// Bind attaches the authenticated client once, before the module serves.
// Only synchronous startup work uses the startup context. The module stays
// available to accepted tool calls until the manager has closed.
func (r *Runtime) Bind(startup, lifetime context.Context, core *modkit.Client) {
	r.service.SetAgentSource(core)
	r.service.SetLegacyCloseResolver(legacyCloseResolver(core))
	r.service.SetGlobalEnv(core.GlobalShellEnv)
	if err := r.service.FollowQueueWorkflows(startup, ""); err != nil {
		r.cfg.Log.Warn("follow queue workflows", "err", err)
	}
	r.closeOrphanWaits(startup, core)
	r.mailroom.bind(core)
	r.customerEvents.Core = core
	r.iterationEvents.Core = core
	r.goal.auditRedelivery = core.AuditRedelivery
	r.module.cfg.GoalSet.Focus = core.SetIterationFocus
	r.module.cfg.GoalSet.Agents = core
	r.module.cfg.Prepare.Drain = r.drainIterationEvents
	// ProjectionWorker captures the view and revision before this drain.
	r.goalProjection.BeforeSync = r.drainIterationEvents
	r.module.BindWorkflowImages(lifetime, core)
}

func (r *Runtime) drainIterationEvents(ctx context.Context) error {
	if before := r.cfg.Hooks.BeforeDrain; before != nil {
		if err := before(ctx); err != nil {
			return err
		}
	}
	// Reattached agents can prepare before StartWorkers. A completion
	// waiting for customer adoption must have a cancellable worker lifetime.
	life := r.iterationEvents.lifetime()
	if life == nil {
		return modkit.ErrCoreNotReady
	}
	if err := life.Err(); err != nil {
		return err
	}
	return r.iterationEvents.drain(ctx, life)
}

// limitsWithHook runs a test-only hook before each sync of the budget limits.
type limitsWithHook struct {
	Limits
	hook func(context.Context)
}

func (l limitsWithHook) SyncBudgetLimits(ctx context.Context) error {
	l.hook(ctx)
	return l.Limits.SyncBudgetLimits(ctx)
}

// hookedLimits is limits, with hook run before each sync when it is set.
func hookedLimits(limits Limits, hook func(context.Context)) Limits {
	if hook == nil {
		return limits
	}
	return limitsWithHook{Limits: limits, hook: hook}
}
