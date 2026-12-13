package tasksmodule

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/scriptproto"
	"github.com/alekzonder/tariboy/internal/workflowproto/workflowfile"
)

// Defaults of a Supervisor that leaves a field zero.
const (
	DefaultInterval = 2 * time.Second
	DefaultParallel = 4
)

// completeTimeout bounds one attempt to record a finished run. A completion
// that fails is kept and tried again on every pass until it is recorded.
const completeTimeout = 10 * time.Second

// protocolNames are the TARIBOY_* names the protocol owns. No other layer may
// set one, including TARIBOY_WORKFLOW_OUTCOME on a run that has no outcome.
var protocolNames = func() []string {
	var names []string
	for _, kv := range ProtocolEnv(EnvValues{Outcome: "-"}) {
		name, _, _ := strings.Cut(kv, "=")
		names = append(names, name)
	}
	return names
}()

// procRoot is where the worker reads a process's environment to prove that a
// recorded PID is still a run's script; a test points it elsewhere.
var procRoot = "/proc"

// defaultPath is the PATH of a queue run whose environment names none.
const defaultPath = "PATH=/usr/bin:/bin"

// Jobs is the part of the task service the worker uses.
type Jobs interface {
	PendingRunJobs(ctx context.Context) ([]tasks.RunJob, error)
	ClaimScriptRun(ctx context.Context, id int64, startedAt time.Time, logPath string) (bool, error)
	SetScriptRunPID(ctx context.Context, id int64, pid int) error
	CompleteScriptRun(ctx context.Context, id int64, done tasks.RunCompletion) error
	ScheduleDueWatches(ctx context.Context, now time.Time) (int, error)
	CancelRequestedRuns(ctx context.Context) ([]tasks.ScriptRun, error)
	RunningScriptRuns(ctx context.Context) ([]tasks.ScriptRun, error)
	RecoverScriptRun(ctx context.Context, id int64, finishedAt time.Time) error
}

// ImageFiles locates the pinned workflow files used by scripts.
type ImageFiles interface {
	FilePath(name, digest, rel string) (string, error)
	ContentDir(name, digest string) string
}

// Supervisor is the daemon worker that executes pending workflow script runs.
type Supervisor struct {
	Jobs         Jobs
	Sources      SourceJobs // optional; nil runs no workflow sources
	Images       ImageFiles
	BaseDir      string
	BaseEnv      func(context.Context) ([]string, error) // daemon baseline after global-agent-shell.sh
	AgentRuntime func(ctx context.Context, agent string) (cwd string, env []string, err error)
	Clock        func() time.Time
	Wake         <-chan struct{} // optional nudge
	Interval     time.Duration   // poll fallback, default 2s
	Parallel     int             // concurrent runs, default 4
	Log          *slog.Logger
}

// The Run loop alone owns these maps. The wait group covers setup and
// persistence, never the lifetime of a transferred recorder.
type worker struct {
	s            *Supervisor
	log          *slog.Logger
	clock        func() time.Time
	parallel     int
	interval     time.Duration
	preparing    map[preparationKey]*preparation
	eligibleAt   map[preparationKey]time.Time
	finished     chan struct{}
	wg           sync.WaitGroup
	runs         map[workflowIdentity]*observedRun
	watchStarted map[string]time.Time
	quietDirs    map[string][]string
	enumerated   bool
}

// Run observes existing and newly claimed runs until cancellation. On
// handoff the next worker takes over by reading the same running rows.
func (s *Supervisor) Run(ctx context.Context) { s.newWorker().run(ctx) }

func (s *Supervisor) newWorker() *worker {
	w := &worker{s: s, log: s.Log, clock: s.Clock, parallel: s.Parallel,
		preparing: make(map[preparationKey]*preparation), eligibleAt: make(map[preparationKey]time.Time),
		finished: make(chan struct{}, 1), runs: make(map[workflowIdentity]*observedRun),
		quietDirs: map[string][]string{}, watchStarted: map[string]time.Time{}}
	if w.log == nil {
		w.log = slog.Default()
	}
	if w.clock == nil {
		w.clock = time.Now
	}
	if w.parallel <= 0 {
		w.parallel = DefaultParallel
	}
	w.interval = s.Interval
	if w.interval <= 0 {
		w.interval = DefaultInterval
	}
	return w
}

func (w *worker) run(ctx context.Context) {
	defer w.shutdown(ctx)
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	wake := w.s.Wake
	for ctx.Err() == nil {
		w.pass(ctx)
		var prompt <-chan time.Time
		// Publish a fresh PID without waiting a whole scheduling interval.
		for _, run := range w.runs {
			if run.done == nil && run.pid == 0 && run.setup == nil && time.Since(run.tracked) < w.interval {
				prompt = time.After(orphanPoll)
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case _, ok := <-wake:
			if !ok {
				wake = nil
			}
		case <-w.finished:
		case <-ticker.C:
		case <-prompt:
		}
	}
}

func (w *worker) pass(ctx context.Context) {
	ready := w.observeRunning(ctx)
	if ctx.Err() != nil {
		return
	}
	var jobs []candidate
	if ready {
		w.claimPrepared(ctx)
		jobs = w.passScripts(ctx)
	}
	sources := w.passSources(ctx)
	if ready {
		w.schedule(ctx, append(jobs, sources...))
	}
}

// Account for every running check, watch and source without claiming work.
func (w *worker) observeRunning(ctx context.Context) bool {
	w.enumerate(ctx)
	cancels, err := w.s.Jobs.CancelRequestedRuns(ctx)
	if err != nil && ctx.Err() == nil {
		w.log.Error("list cancelled workflow script runs", "err", err)
	}
	for _, run := range w.runs {
		if run.Kind != tasks.RunKindSource && slices.ContainsFunc(cancels, func(row tasks.ScriptRun) bool { return row.ID == run.ID }) {
			run.cancelled = true
		}
	}
	ready := w.enumerated
	for _, run := range w.runs {
		if ctx.Err() != nil {
			return false
		}
		if !w.observe(ctx, run) {
			ready = false
		}
	}
	return ready
}

// A released run holds only its task or source until persistence succeeds.
func (w *worker) load() (all, nonCheck int) {
	for key := range w.preparing {
		all++
		if key.kind != tasks.RunKindCheck {
			nonCheck++
		}
	}
	for _, run := range w.runs {
		if run.done != nil {
			continue
		}
		all++
		if run.Kind != tasks.RunKindCheck {
			nonCheck++
		}
	}
	return all, nonCheck
}

func (w *worker) passScripts(ctx context.Context) []candidate {
	if _, err := w.s.Jobs.ScheduleDueWatches(ctx, w.clock()); err != nil && ctx.Err() == nil {
		w.log.Error("schedule workflow watch runs", "err", err)
	}
	if all, _ := w.load(); all >= w.parallel && !w.preparingScripts() {
		return nil
	}
	jobs, err := w.s.Jobs.PendingRunJobs(ctx)
	if err != nil {
		if ctx.Err() == nil {
			w.log.Error("list pending workflow script runs", "err", err)
		}
		return nil
	}
	pending := make([]candidate, 0, len(jobs))
	for _, job := range jobs {
		pending = append(pending, candidate{key: scriptKey(job), watchSpacing: job.WatchSpacing, prepare: func(ctx context.Context) claim {
			return w.scriptClaim(ctx, job)
		}})
	}
	w.reconcilePreparations(pending, false)
	return pending
}

func (w *worker) preparingScripts() bool {
	for key := range w.preparing {
		if key.kind != tasks.RunKindSource {
			return true
		}
	}
	return false
}

func (w *worker) busy(job candidate, now time.Time) bool {
	if job.key.kind == tasks.RunKindSource {
		return w.sourceBusy(job.key.source)
	}
	for key := range w.preparing {
		if key.task == job.key.task || (job.key.kind == tasks.RunKindWatch && key.kind == tasks.RunKindWatch && key.workflow == job.key.workflow) {
			return true
		}
	}
	for _, run := range w.runs {
		if run.TaskKey == job.key.task {
			return true
		}
		if job.key.kind == tasks.RunKindWatch && run.Kind == tasks.RunKindWatch && run.done == nil &&
			(run.workflow == job.key.workflow || run.workflow == "") {
			return true
		}
	}
	last, ok := w.watchStarted[job.key.workflow]
	return job.key.kind == tasks.RunKindWatch && ok && now.Sub(last) < job.watchSpacing
}

func (w *worker) scriptClaim(ctx context.Context, job tasks.RunJob) claim {
	spec, err := w.prepare(ctx, job)
	if errors.Is(err, errEnvironmentUnavailable) {
		return nil
	}
	return func(ctx context.Context) bool { return w.start(ctx, job, spec, err) }
}

// A confirmed setup failure is claimed without a log path. The launch
// worker records the failure without starting a process.
func (w *worker) start(ctx context.Context, job tasks.RunJob, spec Spec, failure error) bool {
	id := job.Run.ID
	var logPath, reason string
	if failure != nil {
		reason = failure.Error()
	} else {
		logPath = filepath.Join(spec.RunDir, "run.log")
	}
	started := w.clock()
	claimed, err := w.s.Jobs.ClaimScriptRun(ctx, id, started, logPath)
	if err != nil {
		if ctx.Err() == nil {
			w.log.Error("claim workflow script run", "run_id", id, "task", job.Run.TaskKey, "err", err)
		}
		return false
	}
	if !claimed {
		return false
	}

	identity := workflowIdentity{Kind: job.Run.Kind, ID: id, TaskKey: job.Run.TaskKey, StartedAt: modkit.FormatTime(started)}
	run := w.track(identity, job.WorkflowName, nil)
	w.launch(ctx, run, job.QueueSecrets, func() (Spec, string) { return spec, reason })
	return true
}

func (w *worker) finish(ctx context.Context, id int64, done workflowCompletion, logPath string) error {
	if done.Interrupted {
		return w.s.Jobs.RecoverScriptRun(ctx, id, done.FinishedAt)
	}
	return w.s.Jobs.CompleteScriptRun(ctx, id, tasks.RunCompletion{
		Verdict: done.Kind, Outcome: done.Outcome, Message: done.Message, Artifacts: done.Artifacts,
		ExitCode: done.ExitCode, LogPath: logPath, FinishedAt: done.FinishedAt,
	})
}

// keptQuietRunDirs is how many quiet watch runs of a task keep their files,
// matching the quiet run rows the engine keeps (tasks.workflowViewRuns).
const keptQuietRunDirs = 20

// A cancelled run keeps its files even if its script went quiet. For
// each task or source evict only the oldest committed quiet directory.
func (w *worker) rememberQuiet(run *observedRun) string {
	if run.cancelled || run.done.Kind != tasks.VerdictQuiet || run.dir == "" {
		return ""
	}
	key, runDir := run.TaskKey, run.dir
	if run.Kind == tasks.RunKindSource {
		key = "source:" + run.Queue + "/" + run.Source
	}
	ring := w.quietDirs[key]
	if slices.Contains(ring, runDir) {
		return ""
	}
	ring = append(ring, runDir)
	stale := ""
	if len(ring) > keptQuietRunDirs {
		stale, ring = ring[0], slices.Clone(ring[1:])
	}
	w.quietDirs[key] = ring
	return stale
}

func (w *worker) removeRunDir(dir string) {
	if dir == "" {
		return
	}
	if err := os.RemoveAll(dir); err != nil {
		w.log.Warn("remove the files of a quiet workflow watch run", "dir", dir, "err", err)
	}
}

func (w *worker) notify() {
	select {
	case w.finished <- struct{}{}:
	default:
	}
}

// prepare builds the Spec of a job without touching the file system. It
// reports temporary environment failures separately from failed launches.
func (w *worker) prepare(ctx context.Context, job tasks.RunJob) (Spec, error) {
	run := job.Run
	key := run.TaskKey
	if !tasks.IsTaskDirKey(key) {
		return Spec{}, fmt.Errorf("task key %q is not a valid directory name", key)
	}
	base, err := filepath.Abs(w.s.BaseDir)
	if err != nil {
		return Spec{}, fmt.Errorf("cannot resolve the base directory: %v", err)
	}
	if w.s.Images == nil {
		return Spec{}, errors.New("no workflow image store is configured")
	}
	scriptPath, err := w.s.Images.FilePath(job.WorkflowName, job.WorkflowDigest, run.Script)
	if err != nil {
		return Spec{}, fmt.Errorf("script %s of workflow %s %s is not usable: %v",
			run.Script, job.WorkflowName, job.WorkflowVersion, err)
	}
	taskRoot := filepath.Join(base, "tasks", key)
	stateDir := filepath.Join(taskRoot, "state")
	runDir := filepath.Join(taskRoot, "runs", strconv.FormatInt(run.ID, 10))

	var cwd string
	var baseline []string
	// A watch run is always a queue run, whatever its record says.
	agentMode := run.Kind == tasks.RunKindCheck && run.RunAs == workflowfile.RunAsAgent
	if agentMode {
		if job.Holder == "" {
			return Spec{}, fmt.Errorf("check %s runs as the agent, but the task has no agent holder", run.Script)
		}
		if w.s.AgentRuntime == nil {
			return Spec{}, fmt.Errorf("check %s runs as agent %s, but no agent runtime is configured", run.Script, job.Holder)
		}
		cwd, baseline, err = w.s.AgentRuntime(ctx, job.Holder)
		if err != nil {
			return Spec{}, fmt.Errorf("cannot prepare the runtime of agent %s for check %s: %w", job.Holder, run.Script, environmentError(err))
		}
	} else {
		cwd = stateDir
		if w.s.BaseEnv != nil {
			if baseline, err = w.s.BaseEnv(ctx); err != nil {
				return Spec{}, fmt.Errorf("cannot prepare the environment of check %s: %w", run.Script, environmentError(err))
			}
		}
	}

	outcome := ""
	if run.Kind == tasks.RunKindCheck {
		outcome = job.Outcome
	}
	protocol := ProtocolEnv(EnvValues{
		TaskKey: key, Queue: job.Queue, WorkflowName: job.WorkflowName, WorkflowVersion: job.WorkflowVersion,
		Status: job.Status, Outcome: outcome,
		WorkflowDir: w.s.Images.ContentDir(job.WorkflowName, job.WorkflowDigest),
		TaskFile:    filepath.Join(runDir, "task.json"), TaskDir: stateDir,
		ResultFile: filepath.Join(runDir, "result.json"),
	})
	env := mergeEnv(
		withoutNames(baseline, protocolNames),
		withoutNames(mapEnv(job.WorkflowEnv), protocolNames),
		withoutNames(mapEnv(job.QueueEnv), protocolNames),
		withoutNames(mapEnv(job.QueueSecrets), protocolNames),
		protocol,
	)
	// A queue run whose layers name no PATH still finds the system tools.
	if !agentMode && !slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "PATH=") }) {
		env = append(env, defaultPath)
	}
	return Spec{
		BaseDir: base, RunID: strconv.FormatInt(run.ID, 10), Kind: run.Kind, ScriptPath: scriptPath, Cwd: cwd, Env: env,
		Timeout: job.Timeout, RunDir: runDir, TaskDir: stateDir, Snapshot: job.Snapshot,
		Declared: Declared{Outcomes: job.Outcomes, Artifacts: job.Artifacts},
	}, nil
}

// mergeEnv joins environment lists so that a later value replaces an earlier
// one of the same name, keeping the order of first appearance, and drops the
// variables in scriptproto.DaemonAccessEnv: a run never receives them, whatever its
// baseline holds.
func mergeEnv(lists ...[]string) []string {
	values := map[string]string{}
	var order []string
	for _, list := range lists {
		for _, kv := range list {
			name, value, ok := strings.Cut(kv, "=")
			if !ok || name == "" {
				continue
			}
			if _, seen := values[name]; !seen {
				order = append(order, name)
			}
			values[name] = value
		}
	}
	out := make([]string, 0, len(order))
	for _, name := range order {
		if !contains(scriptproto.DaemonAccessEnv, name) {
			out = append(out, name+"="+values[name])
		}
	}
	return out
}

// mapEnv turns a variable map into entries sorted by name.
func mapEnv(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for name, value := range m {
		out = append(out, name+"="+value)
	}
	sort.Strings(out)
	return out
}

// withoutNames drops the entries whose name is in names.
func withoutNames(env, names []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if !contains(names, name) {
			out = append(out, kv)
		}
	}
	return out
}

// redactCompletion replaces queue secret values in the message and in every
// artifact value with tasks.RedactSecrets. The outcome is matched against
// declared names and is left alone; the run log is owner-only and is not
// rewritten.
func redactCompletion(done tasks.RunCompletion, secrets map[string]string) tasks.RunCompletion {
	values := secretValues(secrets)
	done.Message = tasks.RedactSecrets(done.Message, values)
	if done.Artifacts != nil {
		artifacts := make(map[string]string, len(done.Artifacts))
		for name, value := range done.Artifacts {
			artifacts[name] = tasks.RedactSecrets(value, values)
		}
		done.Artifacts = artifacts
	}
	return done
}

// secretValues lists the values of a secret map.
func secretValues(secrets map[string]string) []string {
	values := make([]string, 0, len(secrets))
	for _, value := range secrets {
		values = append(values, value)
	}
	return values
}
