package tasksmodule

import (
	"context"
	"path/filepath"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
)

// The two tables can assign the same numeric ID. Never use it alone as a key.
type observedRun struct {
	workflowIdentity
	workflow    string
	tracked     time.Time
	pid         int
	cancelled   bool
	setup       chan *workflowCompletion
	cancelSetup context.CancelFunc
	done        *workflowCompletion
	dir         string
	writing     chan error
}

func (w *worker) track(id workflowIdentity, workflow string, pid *int) *observedRun {
	if run := w.runs[id]; run != nil {
		return run
	}
	run := &observedRun{workflowIdentity: id, workflow: workflow, tracked: time.Now()}
	if pid != nil {
		run.pid = *pid
	}
	w.runs[id] = run
	if id.Kind == tasks.RunKindWatch {
		if start, err := modkit.ParseStoredTime(id.StartedAt); err == nil && start.After(w.watchStarted[workflow]) {
			w.watchStarted[workflow] = start
		}
	}
	return run
}

// No new claims until both lists are available. Keep the known rows even
// after a partial read so stop and cancellation can still reach them.
func (w *worker) enumerate(ctx context.Context) {
	if w.enumerated {
		return
	}
	scripts, err := w.s.Jobs.RunningScriptRuns(ctx)
	if err == nil {
		for _, row := range scripts {
			id := workflowIdentity{Kind: row.Kind, TaskKey: row.TaskKey, ID: row.ID, StartedAt: row.StartedAt}
			run := w.track(id, row.WorkflowName, row.PID)
			run.cancelled = run.cancelled || row.CancelRequested
		}
	} else if ctx.Err() == nil {
		w.log.Error("list running workflow scripts", "err", err)
	}
	if w.s.Sources != nil {
		sources, sourceErr := w.s.Sources.RunningSourceRuns(ctx)
		if sourceErr != nil {
			if ctx.Err() == nil {
				w.log.Error("list running workflow sources", "err", sourceErr)
			}
			return
		}
		for _, row := range sources {
			id := workflowIdentity{Kind: tasks.RunKindSource, Queue: row.Queue, Source: row.Source, ID: row.ID, StartedAt: row.StartedAt}
			w.track(id, "", row.PID)
		}
	}
	w.enumerated = err == nil
}

// A claimed row is busy but cannot be probed until the launcher either
// transfers the whole frame or abandons the launch and closes its lock.
func (w *worker) launch(ctx context.Context, run *observedRun, secrets map[string]string, prepare func(context.Context) (Spec, string)) {
	setupCtx, cancel := context.WithCancel(ctx)
	setup := make(chan *workflowCompletion, 1)
	run.setup, run.cancelSetup = setup, cancel
	id := run.workflowIdentity
	w.wg.Go(func() {
		defer cancel()
		var failed *workflowCompletion
		defer func() {
			setup <- failed
			w.notify()
		}()
		if ctx.Err() != nil {
			return
		}
		spec, reason := prepare(setupCtx)
		if ctx.Err() != nil {
			return
		}
		if setupCtx.Err() != nil {
			reason = "the run was cancelled"
		}
		state, err := id.create(w.s.BaseDir)
		if reason == "" && err == nil {
			cmd, startErr := startWorkflowRecorder(setupCtx, state, spec, secrets)
			if startErr == nil {
				go func() {
					_ = cmd.Wait()
					w.notify()
				}()
				return
			}
			if startErr == ctx.Err() {
				// Worker shutdown abandoned this claim before the recorder took ownership.
				state.Close()
				return
			}
			if startErr == setupCtx.Err() {
				reason = "the run was cancelled"
			}
			err = startErr
		}
		if reason == "" {
			reason = err.Error()
		}
		reason = tasks.RedactSecrets(reason, secretValues(secrets))
		failed = &workflowCompletion{Verdict: Verdict{Kind: tasks.VerdictFailure, Message: reason}, FinishedAt: w.clock()}
		if state != nil {
			defer state.Close()
			if err := recordWorkflowCompletion(state, id.Kind, *failed); err != nil {
				w.log.Warn("save workflow startup failure", "run_id", id.ID, "err", err)
			}
		}
		w.log.Warn("workflow run failed before it started", "run_id", id.ID, "kind", id.Kind, "reason", reason)
	})
}

func (w *worker) observe(ctx context.Context, run *observedRun) bool {
	if run.setup != nil {
		if run.cancelled {
			run.cancelSetup()
		}
		select {
		case run.done = <-run.setup:
			run.setup, run.cancelSetup = nil, nil
			run.tracked = time.Now()
		default:
			return true
		}
	}
	if run.done != nil {
		w.persist(ctx, run)
		return true
	}
	seen, err := run.probe(w.s.BaseDir)
	if err != nil {
		w.log.Warn("probe workflow run", "run_id", run.ID, "kind", run.Kind, "err", err)
		return false
	}
	run.dir, _ = run.runDir(w.s.BaseDir) // probe validated the path
	if seen.Held && run.cancelled {
		if err := run.requestStop(w.s.BaseDir, workflowCancel); err != nil {
			w.log.Warn("cancel workflow run", "run_id", run.ID, "kind", run.Kind, "err", err)
		}
	}
	w.publishPID(ctx, run, seen.PID)
	if seen.Held {
		return true
	}
	w.release(ctx, run, seen, time.Time{})
	return true
}

func (w *worker) release(ctx context.Context, run *observedRun, seen workflowObservation, stopDeadline time.Time) {
	run.done = seen.Done
	if run.done != nil {
		w.persist(ctx, run)
		return
	}
	run.done = &workflowCompletion{Interrupted: true}
	pid := run.pid
	if seen.PID > 0 {
		pid = seen.PID
	}
	recoverLost := func() {
		if pid > 0 {
			w.terminateIfOrphan(pid, filepath.Join(run.dir, "result.json"), stopDeadline, "run_id", run.ID, "kind", run.Kind)
		}
		w.persist(ctx, run)
	}
	if stopDeadline.IsZero() {
		recoverLost()
	} else {
		// Stop all proven groups concurrently within the same grace period.
		w.wg.Go(recoverLost)
	}
}

func (w *worker) publishPID(ctx context.Context, run *observedRun, pid int) {
	if pid <= 0 || pid == run.pid {
		return
	}
	var err error
	if run.Kind == tasks.RunKindSource {
		err = w.s.Sources.SetSourceRunPID(ctx, run.ID, pid, filepath.Join(run.dir, "run.log"))
	} else {
		err = w.s.Jobs.SetScriptRunPID(ctx, run.ID, pid)
	}
	if err == nil {
		run.pid = pid
		w.log.Info("workflow script started", "run_id", run.ID, "kind", run.Kind, "pid", pid, "task", run.TaskKey, "queue", run.Queue, "source", run.Source)
	} else if ctx.Err() == nil {
		w.log.Warn("record workflow pid", "run_id", run.ID, "err", err)
	}
}

// Run persistence independently of scheduling. A slow or failed transaction
// keeps only this owner busy and cannot remove a newer watch's exclusion.
func (w *worker) persist(ctx context.Context, run *observedRun) {
	if run.writing != nil {
		select {
		case err := <-run.writing:
			if err == nil {
				delete(w.runs, run.workflowIdentity)
				w.removeRunDir(w.rememberQuiet(run))
				return
			}
			w.log.Error("record workflow run; retrying", "run_id", run.ID, "kind", run.Kind, "err", err)
		default:
			return
		}
	}
	writing := make(chan error, 1)
	run.writing = writing
	w.wg.Go(func() {
		cctx, cancel := context.WithTimeout(ctx, completeTimeout)
		defer cancel()
		var err error
		logPath := ""
		if run.dir != "" {
			logPath = filepath.Join(run.dir, "run.log")
		}
		if run.Kind == tasks.RunKindSource {
			err = w.finishSource(cctx, run.ID, *run.done, logPath)
		} else {
			err = w.finish(cctx, run.ID, *run.done, logPath)
		}
		if tasks.ErrorCode(err) == "run_not_found" {
			err = nil
		}
		writing <- err
		if err == nil {
			w.log.Info("workflow run recorded", "run_id", run.ID, "kind", run.Kind,
				"task", run.TaskKey, "queue", run.Queue, "source", run.Source,
				"verdict", run.done.Kind, "interrupted", run.done.Interrupted)
			w.notify()
		}
	})
}

// Join every claim, transfer and store write before letting another worker
// take over. On a regular stop all recorders share one grace period.
func (w *worker) shutdown(ctx context.Context) {
	w.wg.Wait()
	if context.Cause(ctx) == workflowHandoff {
		return
	}
	stop, cancel := context.WithTimeout(context.Background(), killGrace+time.Second)
	deadline, _ := stop.Deadline()
	defer cancel()
	defer w.wg.Wait()
	tick := time.NewTicker(orphanPoll)
	defer tick.Stop()
	for {
		w.enumerate(stop)
		pending := !w.enumerated
		for _, run := range w.runs {
			if run.setup != nil {
				run.done, run.setup = <-run.setup, nil
				if run.done != nil {
					w.persist(stop, run)
				}
			}
			if run.done != nil {
				continue
			}
			seen, err := run.probe(w.s.BaseDir)
			switch {
			case err != nil:
				pending = true
			case seen.Held:
				pending = true
				if err := run.requestStop(w.s.BaseDir, workflowShutdown); err != nil {
					w.log.Warn("stop workflow run", "run_id", run.ID, "err", err)
				}
			case seen.Done == nil || seen.Done.Interrupted:
				run.dir, _ = run.runDir(w.s.BaseDir)
				w.publishPID(stop, run, seen.PID)
				w.release(stop, run, seen, deadline)
			}
		}
		if !pending {
			return
		}
		select {
		case <-stop.Done():
			w.log.Warn("timed out stopping workflow runs")
			return
		case <-tick.C:
		}
	}
}
