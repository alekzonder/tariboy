package tasksmodule

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
)

// StartWorkers adds each worker to the host's shutdown group. Only the
// publisher and Goal reconciler must wait for initial customer adoption.
func (r *Runtime) StartWorkers(ctx context.Context, launch func(func())) {
	// Enable drains once customer adoption can progress, before projection repair.
	launch(func() { r.followCustomerEvents(ctx) })
	if r.iterationEvents != nil {
		r.iterationEvents.setLifetime(ctx)
	}
	launch(func() { r.gatedTaskWorker(ctx, "publisher", r.publisher.Run) })
	launch(func() { r.followBudgetEvents(ctx) })
	launch(func() { r.followIterationEvents(ctx) })
	launch(func() { r.gatedTaskWorker(ctx, "goal", r.goal.Run) })
	launch(func() {
		if r.waitGoals(ctx) {
			r.goalProjection.Run(ctx)
		}
	})
	launch(func() { runWorkflowDispatcher(ctx, r.service, r.dispatch.C(), workflowDispatchInterval, r.cfg.Log) })

	if r.module.workflowCore == nil {
		return
	}
	wake, unsubscribe := r.hub.Subscribe()
	runner := &Supervisor{
		Jobs: r.service, Sources: r.service, Images: r.module.cfg.WorkflowImages, BaseDir: r.cfg.BaseDir,
		BaseEnv: r.module.workflowCore.GlobalShellEnv, AgentRuntime: r.module.workflowCore.ScriptRuntime,
		Clock: time.Now, Wake: wake, Log: r.cfg.Log,
	}
	launch(func() {
		defer unsubscribe()
		runner.Run(r.cfg.workflowContext(ctx))
	})
}

const workflowHandoff workflowStop = modproto.StopReasonHandoff

// Resolve the marker once before cancellation reaches the supervisor or
// any launch in progress. A late-starting worker must see shutdown at once.
func (cfg RuntimeConfig) workflowContext(parent context.Context) context.Context {
	ctx, cancel := context.WithCancelCause(context.WithoutCancel(parent))
	context.AfterFunc(parent, func() {
		if cfg.StopReason != nil && cfg.StopReason() == modproto.StopReasonHandoff {
			cancel(workflowHandoff)
			return
		}
		cancel(workflowShutdown)
	})
	if parent.Err() != nil {
		<-ctx.Done()
	}
	return ctx
}

// QueueAddressesSynced closes after the initial address and budget sync.
func (r *Runtime) QueueAddressesSynced() <-chan struct{} { return r.publisher.QueueAddressesSynced() }

func (r *Runtime) followCustomerEvents(ctx context.Context) {
	if before := r.cfg.Hooks.BeforeCustomerEvents; before != nil {
		before(ctx)
	}
	if err := r.customerEvents.Run(ctx); err != nil {
		r.cfg.Log.Error("customer events not followed", "err", err)
	}
}

func (r *Runtime) gatedTaskWorker(ctx context.Context, name string, run func(context.Context)) {
	select {
	case <-r.customerEvents.Adopted():
	case <-ctx.Done():
		return
	}
	if !r.waitGoals(ctx) {
		return
	}
	if before := r.cfg.Hooks.BeforeTaskWorker; before != nil {
		before(name)
	}
	run(ctx)
}

func (r *Runtime) followIterationEvents(ctx context.Context) {
	if r.iterationEvents == nil || r.iterationEvents.Core == nil {
		r.cfg.Log.Error("iteration events not followed: the tasks module did not start")
		return
	}
	if before := r.cfg.Hooks.BeforeIterationEvents; before != nil {
		before(ctx)
	}
	if err := r.iterationEvents.Run(ctx); err != nil {
		r.cfg.Log.Error("iteration events not followed", "err", err)
	}
}

// Prepare preloads Goal work outside the application lock. The completion
// runs inline after End and before cursor save. Never call back into the
// module here: preparation can be waiting on this very drain.
func (r *Runtime) newIterationEvents(signal func()) *IterationEvents {
	ev := &IterationEvents{
		Cursor: r.service, End: r.service.RecordIterationEnd, Changed: signal, Resync: signal, Log: r.cfg.Log,
		Completed: func(agent, iterationID string) {
			if before := r.cfg.Hooks.BeforeIterationCompleted; before != nil {
				before(agent, iterationID)
			}
			r.dispatch.Signal()
		},
	}
	if r.goal != nil {
		ev.goals = r.goal.store
		if ev.goals != nil && ev.goals.private {
			ev.recovery = &iterationRecovery{goal: r.goal}
			ev.recovery.shutdown, ev.recovery.stop = context.WithCancel(context.Background())
			r.goal.recoverGoals = ev.recoverGoals
			r.gatePublication(ev)
		}
	}
	ev.PrepareEnd = func(ctx context.Context, e modproto.Event) (*modproto.AgentView, func() error, error) {
		iterationID, _ := e.Data["iteration"].(string)
		view, work, preloadErr := r.goal.prepareEventGoal(ctx, e.Agent, iterationID, e.Seq)
		// Report a preload failure from completion so End and dispatch
		// still run, in order, before the cursor is saved.
		return view, func() error {
			defer ev.Completed(e.Agent, iterationID)
			if ev.recovery != nil {
				return r.goal.completePrivateEnd(ctx, e, view, work, preloadErr)
			}
			err := preloadErr
			if work != nil {
				err = r.goal.Complete(ctx, *work)
			}
			return err
		}, nil
	}
	ev.Prepare = func(ctx context.Context, e modproto.Event, _ uint64) (func() error, error) {
		switch e.Type {
		case modproto.EventAgentConfigChanged:
			enabled, ok := e.Data["enabled"].(bool)
			if !ok {
				return nil, fmt.Errorf("agent.config_changed for %s has no enabled value", e.Agent)
			}
			var complete func() error
			var err error
			if ev.goals != nil && ev.goals.private {
				complete, err = r.goal.prepareTransition(ctx, e)
			} else {
				complete, err = r.goal.PrepareGoalConfigChange(ctx, e.Agent, enabled, e.Seq)
			}
			if err != nil {
				return nil, err
			}
			return func() error {
				if err := complete(); err != nil {
					return err
				}
				r.dispatch.Signal()
				return nil
			}, nil
		case modproto.EventAgentChanged:
			return func() error {
				signal()
				return nil
			}, nil
		}
		return func() error { return nil }, nil
	}
	return ev
}

func (r *Runtime) followBudgetEvents(ctx context.Context) {
	log := r.cfg.Log
	core, err := r.mailroom.get()
	if err != nil {
		log.Error("task budget events not followed: the tasks module has no core client", "err", err)
		return
	}
	svc := &budgetEventHandler{Service: r.service, hook: r.cfg.Hooks.BudgetEventHook, log: log}
	if err := FollowBudgetEvents(ctx, core, svc, log); err != nil {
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
