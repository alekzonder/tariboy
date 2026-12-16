package tasksmodule

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// A source has no run ID yet. A replacement script request has a new ID
// even when it uses the same task and script.
type preparationKey struct {
	kind                   tasks.RunKind
	task, workflow         string
	id                     int64
	source, digest, script string
}

func scriptKey(job tasks.RunJob) preparationKey {
	return preparationKey{kind: job.Run.Kind, task: job.Run.TaskKey, workflow: job.WorkflowName, id: job.Run.ID}
}

func sourceKey(job tasks.SourceJob) preparationKey {
	return preparationKey{kind: tasks.RunKindSource, source: job.Key(), digest: job.WorkflowDigest, script: job.Script}
}

// Only the observer executes a claim. A nil claim means preparation was
// unavailable and left no durable work to finish.
type claim func(context.Context) bool

type preparation struct {
	ctx    context.Context
	cancel context.CancelFunc
	ready  chan claim
}

type candidate struct {
	key          preparationKey
	watchSpacing time.Duration
	prepare      func(context.Context) claim
}

// Only reconcile the list we successfully read. An absent request or
// changed source cancels its pending read and retires its retry history.
func (w *worker) reconcilePreparations(jobs []candidate, sources bool) {
	if len(w.preparing) == 0 && len(w.eligibleAt) == 0 {
		return
	}
	pending := make(map[preparationKey]bool, len(jobs))
	for _, job := range jobs {
		pending[job.key] = true
	}
	for key, p := range w.preparing {
		if (key.kind == tasks.RunKindSource) == sources && !pending[key] {
			p.cancel()
		}
	}
	for key := range w.eligibleAt {
		if (key.kind == tasks.RunKindSource) == sources && !pending[key] {
			delete(w.eligibleAt, key)
		}
	}
}

// Keep each job's first eligible time while it waits for a slot. A failure
// moves it behind work already waiting, but a newly due source cannot jump
// ahead of an overdue retry. Checks win ties across the two lists.
func (w *worker) schedule(ctx context.Context, jobs []candidate) {
	now := w.clock()
	for _, job := range jobs {
		if _, waiting := w.eligibleAt[job.key]; !waiting && w.preparing[job.key] == nil {
			w.eligibleAt[job.key] = now
		}
	}
	sort.SliceStable(jobs, func(i, j int) bool {
		a, b := jobs[i].key, jobs[j].key
		if order := w.eligibleAt[a].Compare(w.eligibleAt[b]); order != 0 {
			return order < 0
		}
		return a.kind == tasks.RunKindCheck && b.kind != tasks.RunKindCheck
	})
	for _, job := range jobs {
		all, nonCheck := w.load()
		if ctx.Err() != nil || all >= w.parallel {
			return
		}
		if job.key.kind != tasks.RunKindCheck && w.parallel > 1 && nonCheck >= w.parallel-1 {
			continue
		}
		if now.Before(w.eligibleAt[job.key]) || w.busy(job, now) {
			continue
		}
		delete(w.eligibleAt, job.key)
		w.prepareAsync(ctx, job)
	}
}

func (w *worker) prepareAsync(ctx context.Context, job candidate) {
	setup, cancel := context.WithCancel(ctx)
	p := &preparation{ctx: setup, cancel: cancel, ready: make(chan claim, 1)}
	w.preparing[job.key] = p
	w.wg.Go(func() {
		var start claim
		if setup.Err() == nil {
			start = job.prepare(setup)
		}
		p.ready <- start
		w.notify()
	})
}

// Retain the slot through cancellation until the read actually returns.
func (w *worker) claimPrepared(ctx context.Context) {
	for key, p := range w.preparing {
		select {
		case start := <-p.ready:
			delete(w.preparing, key)
			stale := p.ctx.Err() != nil
			p.cancel()
			if stale || ctx.Err() != nil {
				continue
			}
			if start == nil || !start(ctx) {
				// Wakes for other jobs must not spin on an unavailable core
				// or a refused claim. Let the next job use this slot now.
				w.eligibleAt[key] = w.clock().Add(w.interval)
			}
		default:
		}
	}
}

var errEnvironmentUnavailable = errors.New("workflow environment unavailable")

// Only a confirmed setup error carries a safe message. Transport errors,
// ambiguous replies and cancellation never become script failures.
func environmentError(err error) error {
	if failure, ok := errors.AsType[*modproto.LaunchError](err); ok {
		return failure
	}
	return errEnvironmentUnavailable
}
