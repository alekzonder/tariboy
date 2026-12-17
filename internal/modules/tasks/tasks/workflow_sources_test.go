package tasks

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
	"github.com/alekzonder/tariboy/internal/workflowproto/workflowfile"
)

const sourceScript = "./scripts/prs.sh"

// sourceDefinition is engineDefinition with the artifact pull_request and the
// source pull-requests.
func sourceDefinition() workflowfile.File {
	def := engineDefinition()
	def.Artifacts = []workflowfile.Artifact{{Name: "pull_request"}}
	def.Sources = []workflowfile.Source{{Name: "pull-requests", Script: sourceScript, Every: "2m", Timeout: "30s"}}
	return def
}

// sourceFixture binds DEV to sourceDefinition with eligible pools.
func sourceFixture(t *testing.T) (*Service, Actor) {
	t.Helper()
	svc, actor := workflowFixture(t)
	ctx := context.Background()
	if err := svc.EnsureDefaultQueue(ctx); err != nil {
		t.Fatal(err)
	}
	enableAgents(t, svc)
	mustRebindPool(t, svc, actor, "developers", []string{"dev-1", "dev-2"}, 0)
	mustRebindPool(t, svc, actor, "reviewers", []string{"reviewer-1"}, 0)
	seedEngineImage(t, svc, sourceDefinition())
	if _, err := svc.SetQueueWorkflow(ctx, actor, "DEV", "development:0.1.0", 0); err != nil {
		t.Fatal(err)
	}
	return svc, actor
}

func sourceJobs(t *testing.T, svc *Service, now time.Time) []SourceJob {
	t.Helper()
	jobs, err := svc.QueueSourceJobs(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	return jobs
}

func startSource(t *testing.T, svc *Service, job SourceJob, at time.Time) int64 {
	t.Helper()
	id, err := svc.StartSourceRun(context.Background(), job, at)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func completeSource(t *testing.T, svc *Service, id int64, done SourceCompletion) {
	t.Helper()
	if err := svc.CompleteSourceRun(context.Background(), id, done); err != nil {
		t.Fatal(err)
	}
}

func itemsDone(at time.Time, items ...SourceItem) SourceCompletion {
	return SourceCompletion{Verdict: VerdictItems, Items: items, FinishedAt: at}
}

func devTasks(t *testing.T, svc *Service) []Task {
	t.Helper()
	out := queueTasks(t, svc, "DEV")
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func sourceRunRow(t *testing.T, svc *Service, id int64) (state, verdict, message string, created int) {
	t.Helper()
	sources, err := svc.ListQueueSources(context.Background(), operatorOf(svc), "DEV")
	if err != nil {
		t.Fatal(err)
	}
	for _, source := range sources {
		for _, run := range source.Runs {
			if run.ID == id {
				return string(run.State), string(run.Verdict), run.Message, run.TasksCreated
			}
		}
	}
	t.Fatalf("source run %d not found", id)
	return
}

func TestCompleteSourceRunRefusesAMissingFinishTime(t *testing.T) {
	t.Parallel()
	svc, _ := sourceFixture(t)
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	id := startSource(t, svc, sourceJobs(t, svc, now)[0], now)
	err := svc.CompleteSourceRun(context.Background(), id, SourceCompletion{Verdict: VerdictItems,
		Items: []SourceItem{{Key: "pr-1", Title: "PR 1"}}})
	if ErrorCode(err) != "invalid_completion" || ErrorStatus(err) != http.StatusBadRequest {
		t.Fatalf("complete without a finish time: %v", err)
	}
	if state, verdict, _, created := sourceRunRow(t, svc, id); state != "running" || verdict != "" || created != 0 {
		t.Fatalf("run = %s %s %d; want it unchanged", state, verdict, created)
	}
	if got := devTasks(t, svc); len(got) != 0 {
		t.Fatalf("tasks = %d; want none", len(got))
	}
}

func TestSourceJobsScheduleOneRunAtATime(t *testing.T) {
	t.Parallel()
	svc, _ := sourceFixture(t)
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	jobs := sourceJobs(t, svc, now)
	if len(jobs) != 1 {
		t.Fatalf("jobs = %+v", jobs)
	}
	job := jobs[0]
	if !job.Due || job.Queue != "DEV" || job.Source != "pull-requests" || job.Script != sourceScript ||
		job.Timeout != 30*time.Second || job.WorkflowName != "development" || len(job.Artifacts) != 1 {
		t.Fatalf("job = %+v", job)
	}
	id := startSource(t, svc, job, now)
	if jobs := sourceJobs(t, svc, now.Add(time.Hour)); len(jobs) != 1 || jobs[0].Due {
		t.Fatalf("a running source is due again: %+v", jobs)
	}
	if _, err := svc.StartSourceRun(context.Background(), job, now); err == nil {
		t.Fatal("a second run of a running source started")
	}
	completeSource(t, svc, id, SourceCompletion{Verdict: VerdictQuiet, FinishedAt: now.Add(time.Second)})
	if jobs := sourceJobs(t, svc, now.Add(2*time.Minute)); jobs[0].Due {
		t.Fatal("due before every has passed since the run finished")
	}
	if jobs := sourceJobs(t, svc, now.Add(2*time.Minute+time.Second)); !jobs[0].Due {
		t.Fatal("not due after every")
	}
}

func TestCompleteSourceRunCancelsGlobalEnvLookup(t *testing.T) {
	t.Parallel()
	svc, actor := sourceFixture(t)
	if _, err := svc.SetQueueWorkflow(t.Context(), actor, "DEV", "development:latest", 1); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	id := startSource(t, svc, sourceJobs(t, svc, now)[0], now)
	// Creating a task for a new key follows the moved tag and checks its secrets.
	next := sourceDefinition()
	next.WorkflowVersion = "0.2.0"
	next.RequiresSecrets = []string{"REMOTE"}
	digest := seedEngineImage(t, svc, next)
	done := itemsDone(now, SourceItem{Key: "pr-1", Title: "Review PR 1"})

	worker, cancel := context.WithCancel(t.Context())
	defer cancel()
	svc.SetGlobalEnv(func(ctx context.Context) ([]string, error) {
		cancel()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
			return nil, errors.New("shell lookup ignored worker cancellation")
		}
	})
	if err := svc.CompleteSourceRun(worker, id, done); !errors.Is(err, context.Canceled) {
		t.Fatalf("complete source = %v, want cancellation", err)
	}
	checkItems := func(want int) {
		t.Helper()
		var count int
		if err := svc.db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM task_queue_source_items").Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != want {
			t.Fatalf("source item keys = %d, want %d", count, want)
		}
	}
	checkItems(0)
	if state, _, _, created := sourceRunRow(t, svc, id); state != "running" || created != 0 || len(devTasks(t, svc)) != 0 {
		t.Fatalf("canceled run = %s, created %d, want no changes", state, created)
	}

	core := moduleapitest.NewClient(t, moduleapi.Config{Environment: func(ctx context.Context, agent string) (string, []string, error) {
		probe, release := context.WithTimeout(ctx, time.Second)
		defer release()
		if err := svc.db.PingContext(probe); err != nil {
			t.Errorf("source retry held writer: %v", err)
		}
		return "", []string{"REMOTE=present"}, nil
	}}, moduleapitest.TasksIdentity())
	svc.SetGlobalEnv(core.GlobalShellEnv)
	completeSource(t, svc, id, done)
	completeSource(t, svc, id, done)
	checkItems(1)
	if got := devTasks(t, svc); len(got) != 1 || got[0].WorkflowDigest != digest {
		t.Fatalf("tasks after retry = %+v, want one on the new workflow", got)
	}
	if state, _, _, created := sourceRunRow(t, svc, id); state != "finished" || created != 1 {
		t.Fatalf("retried run = %s, created %d", state, created)
	}
}

func TestSourceItemsFollowOnSecondKey(t *testing.T) {
	t.Parallel()
	for _, outcome := range []string{"success", "failure", "unbind"} {
		t.Run(outcome, func(t *testing.T) {
			t.Parallel()
			svc, actor := sourceFixture(t)
			now := time.Now()
			job := sourceJobs(t, svc, now)[0]
			id := startSource(t, svc, job, now)
			next := sourceDefinition()
			next.WorkflowVersion = "0.2.0"
			digest := seedEngineImage(t, svc, next)
			resolve := svc.workflowResolver
			calls := 0
			svc.SetWorkflowResolver(func(ref string) (string, error) {
				calls++
				if calls == 1 {
					return job.WorkflowDigest, nil
				}
				return resolve(ref)
			})
			signals := 0
			svc.SetGoalSignal(func() { signals++ })
			checkBatch := func(n int) {
				t.Helper()
				for _, query := range []string{
					`SELECT COUNT(*) FROM tasks`,
					`SELECT COUNT(*) FROM task_queue_source_items`,
					`SELECT COUNT(*) FROM task_events WHERE kind = 'task.created'`,
					`SELECT COUNT(*) FROM task_events WHERE kind = 'workflow.source_item'`,
				} {
					if got := countRows(t, svc, query); got != n {
						t.Fatalf("%s = %d, want %d", query, got, n)
					}
				}
			}
			failure := errors.New("shell failed")
			probeGlobalEnv(t, svc, 1, func() ([]string, error) {
				checkBatch(0)
				if calls != 2 || signals != 0 || countRows(t, svc, `SELECT COUNT(*) FROM task_notification_outbox`) != 0 {
					t.Fatalf("before lookup: resolves %d, signals %d, want second item and no side effects", calls, signals)
				}
				switch outcome {
				case "failure":
					return nil, failure
				case "unbind":
					return nil, svc.ClearQueueWorkflow(t.Context(), actor, "DEV", 1)
				}
				setAgent(t, svc, "dev-1", "enabled = 0")
				return nil, nil
			})
			done := itemsDone(now, SourceItem{Key: "one", Title: "First"}, SourceItem{Key: "two", Title: "Second"})
			err := svc.CompleteSourceRun(t.Context(), id, done)
			runs, readErr := querySourceRuns(t.Context(), svc.db, ` WHERE id = ?`, id)
			if readErr != nil || len(runs) != 1 {
				t.Fatalf("runs = %+v, %v", runs, readErr)
			}
			run := runs[0]
			switch outcome {
			case "failure":
				checkBatch(0)
				if !errors.Is(err, failure) || run.State != RunStateRunning || signals != 0 {
					t.Fatalf("run = %+v, %v, signals %d", run, err, signals)
				}
			case "unbind":
				checkBatch(0)
				if err != nil || run.State != RunStateCancelled || run.TasksCreated != 0 {
					t.Fatalf("run = %+v, %v", run, err)
				}
			default:
				if err != nil || run.State != RunStateFinished || run.TasksCreated != 2 {
					t.Fatalf("run = %+v, %v", run, err)
				}
				completeSource(t, svc, id, done)
				checkBatch(2)
				tasks := devTasks(t, svc)
				if len(tasks) != 2 || signals != 1 || countRows(t, svc, `SELECT COUNT(*) FROM task_notification_outbox`) != 1 ||
					tasks[0].WorkflowDigest != digest || tasks[1].WorkflowDigest != digest ||
					tasks[0].Assignee != "agent:dev-2" || tasks[1].Assignee != "" {
					t.Fatalf("tasks = %+v, signals %d", tasks, signals)
				}
			}
		})
	}
}

func TestSourceItemsCreateOneTaskPerKey(t *testing.T) {
	t.Parallel()
	svc, _ := sourceFixture(t)
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	job := sourceJobs(t, svc, now)[0]
	id := startSource(t, svc, job, now)
	completeSource(t, svc, id, itemsDone(now,
		SourceItem{Key: "org/repo#42@abc", Title: "Review org/repo#42", Description: "Look at it.", Priority: PriorityP1,
			Artifacts: map[string]string{"pull_request": "https://github.com/org/repo/pull/42"}},
		SourceItem{Key: "org/repo#43@def", Title: "Review org/repo#43"},
	))
	created := devTasks(t, svc)
	if len(created) != 2 {
		t.Fatalf("tasks = %+v", created)
	}
	first := created[0]
	if first.Title != "Review org/repo#42" || first.Priority != PriorityP1 || first.WorkflowStatus != "develop" ||
		!strings.HasPrefix(first.Assignee, "agent:dev-") || first.Author != "user:customer" {
		t.Fatalf("first task = %+v", first)
	}
	if !strings.Contains(first.Description, "Look at it.") || !strings.Contains(first.Description, "pull-requests") ||
		!strings.Contains(first.Description, "org/repo#42@abc") {
		t.Fatalf("description = %q", first.Description)
	}
	artifacts, err := currentArtifactsTx(context.Background(), svc.db, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(artifacts) != 1 || artifacts[0].Value != "https://github.com/org/repo/pull/42" || artifacts[0].Author != "script:"+sourceScript {
		t.Fatalf("artifacts = %+v", artifacts)
	}
	if state, verdict, _, n := sourceRunRow(t, svc, id); state != "finished" || verdict != string(VerdictItems) || n != 2 {
		t.Fatalf("run = %s %s %d", state, verdict, n)
	}

	// A repeated key creates nothing, even after its task is gone; no API
	// deletes a task, so the row is removed directly.
	for _, stmt := range []string{`PRAGMA foreign_keys = OFF`, `DELETE FROM tasks WHERE id = ?`, `PRAGMA foreign_keys = ON`} {
		var args []any
		if strings.HasPrefix(stmt, "DELETE") {
			args = append(args, first.ID)
		}
		if _, err := svc.db.Exec(stmt, args...); err != nil {
			t.Fatal(err)
		}
	}
	later := now.Add(5 * time.Minute)
	id = startSource(t, svc, sourceJobs(t, svc, later)[0], later)
	completeSource(t, svc, id, itemsDone(later,
		SourceItem{Key: "org/repo#42@abc", Title: "Review org/repo#42"},
		SourceItem{Key: "org/repo#43@def", Title: "Review org/repo#43"},
		SourceItem{Key: "org/repo#44@123", Title: "Review org/repo#44"},
	))
	if got := devTasks(t, svc); len(got) != 2 || got[1].Title != "Review org/repo#44" {
		t.Fatalf("tasks after the repeat = %+v", got)
	}
	if _, _, _, n := sourceRunRow(t, svc, id); n != 1 {
		t.Fatalf("tasks_created = %d", n)
	}
}

func TestSourceRunWithAnInvalidItemCreatesNothing(t *testing.T) {
	t.Parallel()
	svc, _ := sourceFixture(t)
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	id := startSource(t, svc, sourceJobs(t, svc, now)[0], now)
	completeSource(t, svc, id, itemsDone(now,
		SourceItem{Key: "a", Title: "fine"},
		SourceItem{Key: "b", Title: "bad", Artifacts: map[string]string{"plan": "x"}},
	))
	if got := devTasks(t, svc); len(got) != 0 {
		t.Fatalf("tasks = %+v", got)
	}
	if state, verdict, message, _ := sourceRunRow(t, svc, id); state != "finished" || verdict != string(VerdictFailure) || !strings.Contains(message, "plan") {
		t.Fatalf("run = %s %s %q", state, verdict, message)
	}
	events := len(queueEvents(t, svc, "DEV", "queue.source_failed"))
	if events != 1 {
		t.Fatalf("queue.source_failed events = %d", events)
	}
	// The key of the rejected run is still new.
	later := now.Add(time.Hour)
	id = startSource(t, svc, sourceJobs(t, svc, later)[0], later)
	completeSource(t, svc, id, itemsDone(later, SourceItem{Key: "a", Title: "fine"}))
	if got := devTasks(t, svc); len(got) != 1 {
		t.Fatalf("tasks = %+v", got)
	}
}

func TestSourceStopsWhenTheQueueIsUnbound(t *testing.T) {
	t.Parallel()
	svc, actor := sourceFixture(t)
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	id := startSource(t, svc, sourceJobs(t, svc, now)[0], now)
	binding, err := svc.GetQueueWorkflow(context.Background(), actor, "DEV")
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.ClearQueueWorkflow(context.Background(), actor, "DEV", binding.Revision); err != nil {
		t.Fatal(err)
	}
	if jobs := sourceJobs(t, svc, now.Add(time.Hour)); len(jobs) != 0 {
		t.Fatalf("jobs of an unbound queue = %+v", jobs)
	}
	completeSource(t, svc, id, itemsDone(now, SourceItem{Key: "a", Title: "late"}))
	if got := devTasks(t, svc); len(got) != 0 {
		t.Fatalf("tasks = %+v", got)
	}
	if state := storedSourceRunState(t, svc, id); state != "cancelled" {
		t.Fatalf("state = %s", state)
	}
}

func TestRecoverSourceRunInterruptsRunningRun(t *testing.T) {
	t.Parallel()
	svc, _ := sourceFixture(t)
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	id := startSource(t, svc, sourceJobs(t, svc, now)[0], now)
	if err := svc.SetSourceRunPID(context.Background(), id, 4242, ""); err != nil {
		t.Fatal(err)
	}
	running, err := svc.RunningSourceRuns(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(running) != 1 || running[0].PID == nil || *running[0].PID != 4242 || running[0].Queue != "DEV" || running[0].Source != "pull-requests" {
		t.Fatalf("running = %+v", running)
	}
	if err := svc.RecoverSourceRun(context.Background(), id, time.Time{}, ""); err != nil {
		t.Fatal(err)
	}
	if state, _, _, _ := sourceRunRow(t, svc, id); state != "interrupted" {
		t.Fatalf("state = %s", state)
	}
	// Completing an interrupted run changes nothing.
	completeSource(t, svc, id, itemsDone(now, SourceItem{Key: "a", Title: "late"}))
	if got := devTasks(t, svc); len(got) != 0 {
		t.Fatalf("tasks = %+v", got)
	}
}

func TestSourceKeepsOnlyTheNewestQuietRuns(t *testing.T) {
	t.Parallel()
	svc, _ := sourceFixture(t)
	at := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	for i := 0; i < workflowViewRuns+5; i++ {
		id := startSource(t, svc, sourceJobs(t, svc, at)[0], at)
		completeSource(t, svc, id, SourceCompletion{Verdict: VerdictQuiet, FinishedAt: at})
		at = at.Add(time.Hour)
	}
	// A storage check: the API lists only the newest runs, so only the table
	// shows that older quiet runs were deleted.
	var n int
	if err := svc.db.QueryRow(`SELECT COUNT(*) FROM task_queue_source_runs`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != workflowViewRuns {
		t.Fatalf("kept %d quiet runs", n)
	}
}

func TestListQueueSourcesAndLog(t *testing.T) {
	t.Parallel()
	svc, actor := sourceFixture(t)
	base := t.TempDir()
	svc.SetRunBaseDir(base)
	if err := svc.SetQueueSecret(context.Background(), actor, "DEV", "GH_TOKEN", "secret-value-1"); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	job := sourceJobs(t, svc, now)[0]
	for i := 0; i < 2; i++ {
		at := now.Add(time.Duration(i) * time.Hour)
		id := startSource(t, svc, job, at)
		logPath := SourceRunDir(base, "DEV", "pull-requests", id) + "/run.log"
		if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(logPath, []byte("token secret-value-1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		completeSource(t, svc, id, SourceCompletion{Verdict: VerdictFailure, Message: "boom " + strconv.Itoa(i),
			LogPath: logPath, FinishedAt: at})
	}
	if _, err := svc.ListQueueSources(context.Background(), AgentActor("dev-1"), "DEV"); ErrorCode(err) != "forbidden" {
		t.Fatalf("agent list error = %v", err)
	}
	sources, err := svc.ListQueueSources(context.Background(), actor, "dev")
	if err != nil {
		t.Fatal(err)
	}
	if len(sources) != 1 {
		t.Fatalf("sources = %+v", sources)
	}
	src := sources[0]
	if src.Name != "pull-requests" || src.Script != sourceScript || src.Every != "2m" || src.Failures != 2 ||
		src.LastRun == nil || src.LastRun.Message != "boom 1" || src.NextRunAt != store.FormatTime(now.Add(time.Hour+2*time.Minute)) {
		t.Fatalf("source = %+v (last %+v)", src, src.LastRun)
	}
	if len(src.Runs) != 2 || src.Runs[0].ID != src.LastRun.ID || src.Runs[1].Message != "boom 0" || src.Runs[0].ID <= src.Runs[1].ID {
		t.Fatalf("runs = %+v", src.Runs)
	}
	if _, _, err := svc.QueueSourceRunLog(context.Background(), AgentActor("dev-1"), "DEV", src.LastRun.ID, 0); ErrorCode(err) != "forbidden" {
		t.Fatalf("agent log error = %v", err)
	}
	text, _, err := svc.QueueSourceRunLog(context.Background(), actor, "DEV", src.LastRun.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(text, "secret-value-1") || !strings.Contains(text, "[redacted]") {
		t.Fatalf("log = %q", text)
	}
	if _, _, err := svc.QueueSourceRunLog(context.Background(), actor, "DEV", 999, 0); ErrorCode(err) != "run_not_found" {
		t.Fatalf("missing run error = %v", err)
	}
}

func TestQueueSourceRunLogReadsARunningRun(t *testing.T) {
	t.Parallel()
	svc, actor := sourceFixture(t)
	base := t.TempDir()
	svc.SetRunBaseDir(base)
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	id := startSource(t, svc, sourceJobs(t, svc, now)[0], now)
	logPath := SourceRunDir(base, "DEV", "pull-requests", id) + "/run.log"
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logPath, []byte("still polling\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetSourceRunPID(context.Background(), id, 4242, logPath); err != nil {
		t.Fatal(err)
	}
	text, _, err := svc.QueueSourceRunLog(context.Background(), actor, "DEV", id, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "still polling") {
		t.Fatalf("log = %q", text)
	}
	if state, _, _, _ := sourceRunRow(t, svc, id); state != "running" {
		t.Fatalf("state = %s", state)
	}
}

func TestRecoverSourceRunPreservesLog(t *testing.T) {
	t.Parallel()
	svc, actor := sourceFixture(t)
	base := t.TempDir()
	svc.SetRunBaseDir(base)
	ctx := t.Context()
	now := svc.clock()
	for _, published := range []bool{false, true} {
		job := sourceJobs(t, svc, now)[0]
		id := startSource(t, svc, job, now)
		path := filepath.Join(SourceRunDir(base, job.Queue, job.Source, id), "run.log")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("polling"), 0o600); err != nil {
			t.Fatal(err)
		}
		recovered := path
		if published {
			if err := svc.SetSourceRunPID(ctx, id, 4242, path); err != nil {
				t.Fatal(err)
			}
			recovered = "" // Legacy row without recorder state.
		}
		if err := svc.RecoverSourceRun(ctx, id, now, recovered); err != nil {
			t.Fatal(err)
		}
		if err := svc.RecoverSourceRun(ctx, id, now.Add(time.Hour), "late"); err != nil {
			t.Fatal(err)
		}
		text, _, err := svc.QueueSourceRunLog(ctx, actor, job.Queue, id, 0)
		if err != nil || text != "polling" {
			t.Fatalf("published=%t, log %q, err %v", published, text, err)
		}
		now = now.Add(2 * time.Minute)
	}
}

func TestStartSourceRunRechecksPreparedJob(t *testing.T) {
	t.Parallel()
	svc, actor := sourceFixture(t)
	now := svc.clock()
	job := sourceJobs(t, svc, now)[0]
	refuse := func(job SourceJob, at time.Time) {
		t.Helper()
		if id, err := svc.StartSourceRun(t.Context(), job, at); err == nil || id != 0 {
			t.Fatalf("claimed stale source, id %d, err %v", id, err)
		}
		if n := countRows(t, svc, "SELECT COUNT(*) FROM task_queue_source_runs WHERE state='running'"); n != 0 {
			t.Fatal("stale claim inserted a row")
		}
	}
	changed := job
	changed.Script = "./scripts/changed.sh"
	refuse(changed, now)
	changed = job
	changed.Source = "other"
	refuse(changed, now)
	next := sourceDefinition()
	next.WorkflowVersion = "0.2.0"
	seedEngineImage(t, svc, next)
	if _, err := svc.SetQueueWorkflow(t.Context(), actor, "DEV", "development:0.2.0", 1); err != nil {
		t.Fatal(err)
	}
	refuse(job, now)
	job = sourceJobs(t, svc, now)[0]
	id := startSource(t, svc, job, now)
	if err := svc.RecoverSourceRun(t.Context(), id, now, ""); err != nil {
		t.Fatal(err)
	}
	due := now.Add(2 * time.Minute)
	refuse(job, due.Add(-time.Nanosecond))
	id = startSource(t, svc, job, due)
	completeSource(t, svc, id, SourceCompletion{Verdict: VerdictQuiet, FinishedAt: due})
	if err := svc.ClearQueueWorkflow(t.Context(), actor, "DEV", 2); err != nil {
		t.Fatal(err)
	}
	refuse(job, due.Add(time.Hour))
}
