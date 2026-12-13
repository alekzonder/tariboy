package tasksmodule

import (
	"context"
	"errors"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

const (
	projectionUnreachableRetry = time.Second
	projectionFailureRetry     = time.Minute
)

type moduleAgentReader interface {
	Agent(context.Context, string) (modproto.AgentView, error)
	Agents(context.Context) ([]modproto.AgentView, error)
}

// ProjectionWorker repairs the core's Goal projection after Tasks commits.
// pending holds a generation per agent, so a commit made during a sync is never
// mistaken for the value that sync just published. wake is buffered and coalesces
// any number of commits into one pass.
type ProjectionWorker struct {
	Store      *GoalStore
	Agents     moduleAgentReader
	Project    func(context.Context, string, string, modproto.AgentFieldProjectionRequest) (modproto.AgentView, error)
	Log        *slog.Logger
	BeforeSync func(context.Context) error // Task 4: IterationEvents.Drain; nil in isolated GoalStore tests.

	once       sync.Once
	mu         sync.Mutex
	pending    map[string]uint64
	retryAt    map[string]time.Time
	allRetryAt time.Time
	wake       chan struct{}
	now        func() time.Time
	after      func(time.Duration) <-chan time.Time
}

func (w *ProjectionWorker) init() {
	w.once.Do(func() {
		w.pending = map[string]uint64{}
		w.retryAt = map[string]time.Time{}
		w.wake = make(chan struct{}, 1)
		if w.Log == nil {
			w.Log = slog.Default()
		}
		if w.now == nil {
			w.now = time.Now
		}
		if w.after == nil {
			w.after = time.After
		}
	})
}

// Enqueue records a new committed generation. It never calls the core.
func (w *ProjectionWorker) Enqueue(agent string) {
	w.init()
	w.mu.Lock()
	w.pending[agent]++
	w.mu.Unlock()
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func validProjectionView(view modproto.AgentView) bool {
	return strings.TrimSpace(view.Name) != "" && modproto.ValidAgentIncarnation(view.Incarnation)
}

// Sync captures the lifetime and revision before draining events. A replacement
// or a configuration change after this read must conflict with the PUT.
func (w *ProjectionWorker) Sync(ctx context.Context, agent string) error {
	w.init()
	ctx, err := w.Store.captureOwner(ctx)
	if err != nil {
		return err
	}
	view, err := w.Agents.Agent(ctx, agent)
	if err != nil {
		return err
	}
	if view.Name != agent || !validProjectionView(view) {
		return errors.New("invalid agent view for Goal projection")
	}
	if view.RestoreRevision != nil {
		return errGoalRestoring
	}
	if w.BeforeSync != nil {
		if err := w.BeforeSync(ctx); err != nil {
			return err
		}
	}
	return w.syncCaptured(ctx, view)
}

// syncCaptured reads the latest owned pair after the drain, retaining both
// guards from the original view. Only a separate retry may read a new view.
func (w *ProjectionWorker) syncCaptured(ctx context.Context, view modproto.AgentView) error {
	state, err := w.Store.goalState(ctx, view)
	if err != nil {
		return err
	}
	if err := w.Store.readiness.Check(ctx); err != nil {
		return err
	}
	_, err = w.Project(ctx, view.Name, modproto.AgentFieldCurrentGoalTaskKey, modproto.AgentFieldProjectionRequest{
		Value: state.CurrentTaskKey, LastDeliveryAt: state.LastDeliveryAt,
		GoalConfigRevision: view.GoalConfigRevision, Incarnation: view.Incarnation,
	})
	if err != nil {
		return err
	}
	return w.Store.recheckOwner(ctx, view)
}

// SyncAll captures every view before the barrier, lazily seeds rows missing
// from old archives, then projects only with those captured views/revisions.
func (w *ProjectionWorker) SyncAll(ctx context.Context) error {
	w.init()
	ctx, err := w.Store.captureOwner(ctx)
	if err != nil {
		return err
	}
	views, err := w.Agents.Agents(ctx)
	if err != nil {
		return err
	}
	views = append([]modproto.AgentView(nil), views...)
	for _, view := range views {
		if !validProjectionView(view) {
			return errors.New("invalid agent view for Goal projection")
		}
	}
	if w.BeforeSync != nil {
		if err := w.BeforeSync(ctx); err != nil {
			return err
		}
	}
	var failures []error
	for _, view := range views {
		if err := w.Store.EnsureGoalState(ctx, view); err != nil {
			failures = append(failures, err)
			continue
		}
		if err := w.syncCaptured(ctx, view); err != nil {
			if modkit.IsNotFound(err) {
				// The agent was deleted after its view was captured:
				// there is no projection left to repair.
				w.Log.Debug("skip the Goal projection of a deleted agent", "agent", view.Name, "err", err)
				continue
			}
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// Run performs the initial restore/missing-row sync, then coalesces per-agent
// commits. Unreachable core calls retry after one second; core answers and
// other failures retry on a bounded one-minute cadence.
func (w *ProjectionWorker) Run(ctx context.Context) {
	w.init()
	if err := w.SyncAll(ctx); err != nil && ctx.Err() == nil {
		w.logFailure("initial Goal projection sync", err)
		w.mu.Lock()
		w.allRetryAt = w.now().Add(projectionRetryDelay(err))
		w.mu.Unlock()
	}
	w.syncReady(ctx)
	for ctx.Err() == nil {
		delay, ok := w.nextDelay()
		var retry <-chan time.Time
		if ok {
			retry = w.after(delay)
		}
		select {
		case <-ctx.Done():
			return
		case <-w.wake:
		case <-retry:
		}
		w.syncReady(ctx)
	}
}

// syncReady syncs the initial pass when due and every pending agent whose own
// retry is due. Other agents continue when one fails.
func (w *ProjectionWorker) syncReady(ctx context.Context) {
	w.mu.Lock()
	allDue := !w.allRetryAt.IsZero() && !w.now().Before(w.allRetryAt)
	w.mu.Unlock()
	if allDue && ctx.Err() == nil {
		err := w.SyncAll(ctx)
		w.mu.Lock()
		if err == nil {
			w.allRetryAt = time.Time{}
		} else {
			w.allRetryAt = w.now().Add(projectionRetryDelay(err))
		}
		w.mu.Unlock()
		if err != nil && ctx.Err() == nil {
			w.logFailure("Goal projection sync", err)
		}
	}

	for _, job := range w.readyJobs() {
		if ctx.Err() != nil {
			return
		}
		err := w.Sync(ctx, job.agent)
		w.mu.Lock()
		if err == nil {
			if w.pending[job.agent] == job.generation {
				delete(w.pending, job.agent)
			}
			delete(w.retryAt, job.agent)
		} else if modkit.IsNotFound(err) {
			// A deleted agent has no projection to repair: drop its
			// pending entry instead of retrying and warning every minute.
			if w.pending[job.agent] == job.generation {
				delete(w.pending, job.agent)
			}
			delete(w.retryAt, job.agent)
		} else {
			w.retryAt[job.agent] = w.now().Add(projectionRetryDelay(err))
		}
		w.mu.Unlock()
		if err != nil && ctx.Err() == nil {
			if modkit.IsNotFound(err) {
				w.Log.Debug("drop the Goal projection of a deleted agent", "agent", job.agent, "err", err)
			} else {
				w.logFailure("project agent Goal", err, "agent", job.agent)
			}
		}
	}
}

type projectionJob struct {
	agent      string
	generation uint64
}

func (w *ProjectionWorker) readyJobs() []projectionJob {
	w.mu.Lock()
	defer w.mu.Unlock()
	jobs := make([]projectionJob, 0, len(w.pending))
	for agent, generation := range w.pending {
		retry, set := w.retryAt[agent]
		if set && w.now().Before(retry) {
			continue
		}
		jobs = append(jobs, projectionJob{agent: agent, generation: generation})
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].agent < jobs[j].agent })
	return jobs
}

// nextDelay returns the time until the earliest pending retry. Zero means work
// is ready now; false means no work and a nil timer channel.
func (w *ProjectionWorker) nextDelay() (time.Duration, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	var next time.Time
	found := false
	consider := func(at time.Time) {
		if !found || at.Before(next) {
			next = at
		}
		found = true
	}
	if !w.allRetryAt.IsZero() {
		consider(w.allRetryAt)
	}
	for agent := range w.pending {
		consider(w.retryAt[agent])
	}
	if next.IsZero() {
		return 0, false
	}
	return max(0, next.Sub(w.now())), true
}

func projectionRetryDelay(err error) time.Duration {
	if modkit.IsUnreachable(err) {
		return projectionUnreachableRetry
	}
	return projectionFailureRetry
}

func (w *ProjectionWorker) logFailure(message string, err error, args ...any) {
	args = append(args, "err", err)
	if modkit.IsUnreachable(err) {
		w.Log.Debug(message, args...)
		return
	}
	w.Log.Warn(message, args...)
}
