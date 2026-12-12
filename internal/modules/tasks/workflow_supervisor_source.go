package tasksmodule

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/scriptproto"
)

// SourceJobs is the part of the task service that runs workflow sources.
type SourceJobs interface {
	QueueSourceJobs(ctx context.Context, now time.Time) ([]tasks.SourceJob, error)
	StartSourceRun(ctx context.Context, job tasks.SourceJob, startedAt time.Time) (int64, error)
	SetSourceRunPID(ctx context.Context, id int64, pid int, logPath string) error
	CompleteSourceRun(ctx context.Context, id int64, done tasks.SourceCompletion) error
	RunningSourceRuns(ctx context.Context) ([]tasks.SourceRun, error)
	RecoverSourceRun(ctx context.Context, id int64, finishedAt time.Time, logPath string) error
}

// sourceNames are the TARIBOY_* names only a source run receives; with
// protocolNames they are stripped from every layer of its environment.
var sourceNames = []string{"TARIBOY_SOURCE_NAME", "TARIBOY_SOURCE_DIR"}

// SourceEnv returns the TARIBOY_* entries of one source run, sorted by name.
// A source run has no task, so it gets no task key, status, or snapshot.
func SourceEnv(job tasks.SourceJob, workflowDir, sourceDir, resultFile string) []string {
	return []string{
		"TARIBOY_QUIET_EXIT=" + strconv.Itoa(scriptproto.QuietExit),
		"TARIBOY_RESULT_FILE=" + resultFile,
		"TARIBOY_SOURCE_DIR=" + sourceDir,
		"TARIBOY_SOURCE_NAME=" + job.Source,
		"TARIBOY_TASK_QUEUE=" + job.Queue,
		"TARIBOY_WORKFLOW_DIR=" + workflowDir,
		"TARIBOY_WORKFLOW_NAME=" + job.WorkflowName,
		"TARIBOY_WORKFLOW_VERSION=" + job.WorkflowVersion,
	}
}

// Check the binding even when there is no capacity for another process.
func (w *worker) passSources(ctx context.Context, ready bool) {
	if w.s.Sources == nil || ctx.Err() != nil {
		return
	}
	jobs, err := w.s.Sources.QueueSourceJobs(ctx, w.clock())
	if err != nil {
		if ctx.Err() == nil {
			w.log.Error("list workflow sources", "err", err)
		}
		return
	}
	live := map[string]bool{}
	for _, job := range jobs {
		live[job.Key()] = true
	}
	for _, run := range w.runs {
		if run.Kind == tasks.RunKindSource && !run.cancelled && !live[run.Queue+"/"+run.Source] {
			run.cancelled = true
			w.notify()
		}
	}
	if !ready {
		return
	}
	for _, job := range jobs {
		if !job.Due || ctx.Err() != nil {
			continue
		}
		all, nonCheck := w.load()
		if all >= w.parallel || (w.parallel > 1 && nonCheck >= w.parallel-1) {
			return
		}
		busy := false
		for _, run := range w.runs {
			if run.Queue == job.Queue && run.Source == job.Source {
				busy = true
				break
			}
		}
		if !busy {
			w.startSource(ctx, job)
		}
	}
}

func (w *worker) startSource(ctx context.Context, job tasks.SourceJob) {
	started := w.clock()
	id, err := w.s.Sources.StartSourceRun(ctx, job, started)
	if err != nil {
		if ctx.Err() == nil {
			w.log.Error("start workflow source run", "source", job.Key(), "err", err)
		}
		return
	}
	identity := workflowIdentity{Kind: tasks.RunKindSource, ID: id, Queue: job.Queue, Source: job.Source, StartedAt: modkit.FormatTime(started)}
	run := w.track(identity, "", nil)
	w.launch(ctx, run, job.QueueSecrets, func(ctx context.Context) (Spec, string) { return w.prepareSource(ctx, job, id) })
}

func (w *worker) finishSource(ctx context.Context, id int64, done workflowCompletion, logPath string) error {
	if done.Interrupted {
		if done.FinishedAt.IsZero() {
			logPath = "" // No matching record for a lost run.
		}
		return w.s.Sources.RecoverSourceRun(ctx, id, done.FinishedAt, logPath)
	}
	return w.s.Sources.CompleteSourceRun(ctx, id, tasks.SourceCompletion{
		Verdict: done.Kind, Message: done.Message, Items: done.Items, ExitCode: done.ExitCode, LogPath: logPath, FinishedAt: done.FinishedAt,
	})
}

// prepareSource builds the Spec of a source run without touching the file
// system. A non-empty reason says why it cannot run; it names no environment
// value.
func (w *worker) prepareSource(ctx context.Context, job tasks.SourceJob, id int64) (Spec, string) {
	if !tasks.IsTaskDirKey(job.Queue) || !tasks.IsTaskDirKey(job.Source) {
		return Spec{}, fmt.Sprintf("queue %q or source %q is not a valid directory name", job.Queue, job.Source)
	}
	base, err := filepath.Abs(w.s.BaseDir)
	if err != nil {
		return Spec{}, fmt.Sprintf("cannot resolve the base directory: %v", err)
	}
	if w.s.Images == nil {
		return Spec{}, "no workflow image store is configured"
	}
	scriptPath, err := w.s.Images.FilePath(job.WorkflowName, job.WorkflowDigest, job.Script)
	if err != nil {
		return Spec{}, fmt.Sprintf("script %s of workflow %s %s is not usable: %v",
			job.Script, job.WorkflowName, job.WorkflowVersion, err)
	}
	stateDir := filepath.Join(tasks.SourceDir(base, job.Queue, job.Source), "state")
	runDir := tasks.SourceRunDir(base, job.Queue, job.Source, id)
	var baseline []string
	if w.s.BaseEnv != nil {
		if baseline, err = w.s.BaseEnv(ctx); err != nil {
			return Spec{}, fmt.Sprintf("cannot prepare the environment of source %s: %v", job.Source, err)
		}
	}
	reserved := append(slices.Clone(protocolNames), sourceNames...)
	env := mergeEnv(
		withoutNames(baseline, reserved),
		withoutNames(mapEnv(job.WorkflowEnv), reserved),
		withoutNames(mapEnv(job.QueueEnv), reserved),
		withoutNames(mapEnv(job.QueueSecrets), reserved),
		SourceEnv(job, w.s.Images.ContentDir(job.WorkflowName, job.WorkflowDigest), stateDir, filepath.Join(runDir, "result.json")),
	)
	if !slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "PATH=") }) {
		env = append(env, defaultPath)
	}
	return Spec{
		BaseDir: base, RunID: strconv.FormatInt(id, 10), Kind: tasks.RunKindSource, ScriptPath: scriptPath, Cwd: stateDir, Env: env,
		Timeout: job.Timeout, RunDir: runDir, TaskDir: stateDir,
		Declared: Declared{Artifacts: job.Artifacts},
	}, ""
}

// redactSourceCompletion replaces queue secret values in the message and in
// every item's title, description, and artifact values. An item key holding a
// secret fails the run: a key is stored and shown as it is.
func redactSourceCompletion(done tasks.SourceCompletion, secrets map[string]string) tasks.SourceCompletion {
	values := secretValues(secrets)
	done.Message = tasks.RedactSecrets(done.Message, values)
	items := make([]tasks.SourceItem, 0, len(done.Items))
	for i, item := range done.Items {
		if tasks.RedactSecrets(item.Key, values) != item.Key {
			done.Verdict, done.Items = tasks.VerdictFailure, nil
			done.Message = fmt.Sprintf("item %d: the key holds a queue secret", i)
			return done
		}
		item.Title = tasks.RedactSecrets(item.Title, values)
		item.Description = tasks.RedactSecrets(item.Description, values)
		if item.Artifacts != nil {
			artifacts := make(map[string]string, len(item.Artifacts))
			for name, value := range item.Artifacts {
				artifacts[name] = tasks.RedactSecrets(value, values)
			}
			item.Artifacts = artifacts
		}
		items = append(items, item)
	}
	if done.Items != nil {
		done.Items = items
	}
	return done
}
