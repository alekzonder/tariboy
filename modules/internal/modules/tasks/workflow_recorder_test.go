package tasksmodule

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/testutil"
)

func TestMain(m *testing.M) {
	// Read one byte and stall the real pipe for TestSupervisorHandoffDuringTransfer.
	if len(os.Args) == 2 && os.Args[1] == workflowRecorderFlag {
		if _, err := os.Stat("block-transfer"); err == nil {
			if _, err := os.Stdin.Read(make([]byte, 1)); err == nil && os.WriteFile("transferring", nil, 0600) == nil {
				<-time.After(10 * time.Second)
			}
			os.Exit(1)
		}
	}
	DispatchWorkflowRecorder()
	os.Exit(m.Run())
}

const recorderSecret = "recorder-secret"

func recorderFixture(t *testing.T, kind tasks.RunKind, body string) (workflowIdentity, Spec, *os.File) {
	t.Helper()
	id := workflowIdentity{Kind: kind, TaskKey: "K-1", ID: 1, StartedAt: recordStart}
	f := newFixture(t, body)
	if kind == tasks.RunKindSource {
		id.TaskKey, id.Queue, id.Source = "", "K", "incoming"
		f.runDir = tasks.SourceRunDir(f.dir, id.Queue, id.Source, id.ID)
		f.taskDir = filepath.Join(f.runDir, "../../state")
		f.resultFile = filepath.Join(f.runDir, "result.json")
	}
	state, err := id.create(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { state.Close() })
	spec := f.spec(kind)
	spec.Env = append(spec.Env, "TOKEN="+recorderSecret)
	return id, spec, state
}

func launchRecorder(t *testing.T, spec Spec, state *os.File) *exec.Cmd {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel() // After delivery the recorder owns the run.
	cmd, err := startWorkflowRecorder(ctx, state, spec, map[string]string{"TOKEN": recorderSecret})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			// Even a failed assertion must allow Execute to reap the whole script group.
			_ = os.WriteFile(filepath.Join(spec.BaseDir, "release"), nil, 0o600)
			_ = cmd.Wait()
		}
	})
	if _, err := state.Stat(); !errors.Is(err, os.ErrClosed) {
		t.Fatal("launcher retained state file")
	}
	if len(cmd.Args) != 2 || !filepath.IsAbs(cmd.Path) || cmd.Args[1] != workflowRecorderFlag ||
		cmd.Env == nil || len(cmd.Env) != 0 || cmd.Stdout != nil || cmd.Stderr != nil {
		t.Fatal("recorder inherits launcher data")
	}
	return cmd
}

func awaitRecorder(t *testing.T, cmd *exec.Cmd, id workflowIdentity, spec Spec) *workflowCompletion {
	t.Helper()
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	done := releasedWorkflowRecord(t, spec.BaseDir, id).Done
	if done == nil {
		t.Fatal("missing completion")
	}
	raw, err := os.ReadFile(filepath.Join(spec.RunDir, "run.state"))
	if err != nil || bytes.Contains(raw, []byte(recorderSecret)) {
		t.Fatal("missing state or leaked secret")
	}
	return done
}

func waitRecorderFile(t *testing.T, path string) {
	t.Helper()
	if !testutil.WaitFor(4*time.Second, func() bool {
		_, err := os.Stat(path)
		return err == nil
	}) {
		t.Fatalf("waiting for %s", path)
	}
}

func TestWorkflowRecorderTransfer(t *testing.T) {
	t.Parallel()
	id, spec, state := recorderFixture(t, tasks.RunKindCheck, `
if [ -e /dev/fd/3 ]; then exit 90; fi
printf '{"message":"%s"}' "$TOKEN" > "$TARIBOY_RESULT_FILE"
echo hello
sleep 30 & echo $! > "$FIXTURE_DIR/child"
env > "$FIXTURE_DIR/env"
echo $$ >> "$FIXTURE_DIR/starts"
touch "$FIXTURE_DIR/ready"
while [ ! -e "$FIXTURE_DIR/release" ]; do sleep 0.02; done
exit 112
`)
	spec.Env = append(spec.Env, "BYTE=\xff")
	spec.Env = append(spec.Env, "LARGE="+strings.Repeat("x", 96<<10))
	spec.OnStart = func(int) { t.Error("called launcher's callback") }
	cmd := launchRecorder(t, spec, state)
	starts := filepath.Join(spec.BaseDir, "starts")
	waitRecorderFile(t, filepath.Join(spec.BaseDir, "ready"))
	var seen workflowObservation
	var err error
	testutil.WaitFor(4*time.Second, func() bool {
		seen, err = id.probe(spec.BaseDir)
		return err != nil || seen.PID != 0
	})
	if err != nil || !seen.Held || seen.PID != readPID(t, starts) || seen.Done != nil {
		t.Fatalf("early result: %+v %v", seen, err)
	}
	for _, pid := range []int{cmd.Process.Pid, seen.PID} {
		if pgid, err := syscall.Getpgid(pid); err != nil || pgid != pid {
			t.Fatalf("process %d group %d, %v", pid, pgid, err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(spec.BaseDir, "env"))
	if err != nil {
		t.Fatal(err)
	}
	env := strings.Split(strings.TrimSpace(string(raw)), "\n")
	env = slices.DeleteFunc(env, func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains([]string{"PWD", "OLDPWD", "_", "SHLVL"}, name)
	})
	slices.Sort(env)
	slices.Sort(spec.Env)
	if !slices.Equal(env, spec.Env) {
		t.Fatal("script environment differs")
	}
	release := time.Now()
	if err := os.WriteFile(filepath.Join(spec.BaseDir, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// The launcher neither observes the exit nor writes a completion.
	if seen := releasedWorkflowRecord(t, spec.BaseDir, id); seen.Done == nil {
		t.Fatal("no independent completion")
	}
	done := awaitRecorder(t, cmd, id, spec)
	if done.Kind != tasks.VerdictReject || done.ExitCode == nil || *done.ExitCode != 112 ||
		done.Message != "[redacted]" || done.FinishedAt.Before(release) || done.FinishedAt.After(time.Now()) {
		t.Fatal("wrong rejection")
	}
	if log := readLog(t, Result{LogPath: filepath.Join(spec.RunDir, "run.log")}); strings.Count(log, "hello\n") != 1 {
		t.Fatal("expected one script execution in original log")
	}
	requireGone(t, readPID(t, filepath.Join(spec.BaseDir, "child")))
}

func TestWorkflowRecorderCompletion(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		kind tasks.RunKind
		body string
		want tasks.Verdict
	}{
		{"pass without result", tasks.RunKindCheck, "exit 0", tasks.VerdictPass},
		{"watch", tasks.RunKindWatch, `printf '{"outcome":"merged","artifacts":{"notes":"%s"}}' "$TOKEN" > "$TARIBOY_RESULT_FILE"`, tasks.VerdictOutcome},
		{"items", tasks.RunKindSource, `printf '{"items":[{"key":"k","title":"%s"}]}' "$TOKEN" > "$TARIBOY_RESULT_FILE"`, tasks.VerdictItems},
		{"bad item key", tasks.RunKindSource, `printf '{"items":[{"key":"%s","title":"t"}]}' "$TOKEN" > "$TARIBOY_RESULT_FILE"`, tasks.VerdictFailure},
		{"launch failure", tasks.RunKindCheck, "", tasks.VerdictFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			id, spec, state := recorderFixture(t, tc.kind, tc.body)
			if tc.body == "" {
				spec.Env = append(spec.Env, "INVALID=\x00")
			}
			done := awaitRecorder(t, launchRecorder(t, spec, state), id, spec)
			if done.Kind != tc.want || (tc.want == tasks.VerdictOutcome && done.Artifacts["notes"] != "[redacted]") ||
				(tc.want == tasks.VerdictItems && (len(done.Items) != 1 || done.Items[0].Title != "[redacted]")) {
				t.Fatalf("unexpected verdict %s", done.Kind)
			}
		})
	}
}

func TestWorkflowRecorderResultLimits(t *testing.T) {
	t.Parallel()
	var batch sourceResult
	for i := range 16 {
		batch.Items = append(batch.Items, tasks.SourceItem{
			Key: "issue#" + strconv.Itoa(i), Title: `Review "export"`, Priority: "P1",
			Description: "first\nsecond", Artifacts: map[string]string{"notes": strings.Repeat("<", 63<<10)},
		})
	}
	var source bytes.Buffer
	enc := json.NewEncoder(&source)
	enc.SetEscapeHTML(false) // The recorder must preserve items even when escaping expands them.
	if err := enc.Encode(batch); err != nil {
		t.Fatal(err)
	}
	source.WriteString(strings.Repeat(" ", MaxSourceResultBytes-source.Len()))
	for _, tc := range []struct {
		name    string
		kind    tasks.RunKind
		raw     string
		wantErr string
	}{
		{"source at limit", tasks.RunKindSource, source.String(), ""},
		{"source over limit", tasks.RunKindSource, source.String() + " ", "larger than 1048576 bytes"},
		{"check over limit", tasks.RunKindCheck, "{}" + strings.Repeat(" ", MaxResultBytes-1), "larger than 65536 bytes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			id, spec, state := recorderFixture(t, tc.kind, `cat "$FIXTURE_DIR/input" > "$TARIBOY_RESULT_FILE"`)
			if err := os.WriteFile(filepath.Join(spec.BaseDir, "input"), []byte(tc.raw), 0o600); err != nil {
				t.Fatal(err)
			}
			done := awaitRecorder(t, launchRecorder(t, spec, state), id, spec)
			if tc.wantErr != "" {
				if done.Kind != tasks.VerdictFailure || !strings.Contains(done.Message, tc.wantErr) || len(done.Items) != 0 {
					t.Fatalf("got %s, %q, %d items", done.Kind, done.Message, len(done.Items))
				}
			} else if done.Kind != tasks.VerdictItems || !reflect.DeepEqual(done.Items, batch.Items) {
				t.Fatalf("source batch changed: %s, %q, %d items", done.Kind, done.Message, len(done.Items))
			}
		})
	}
}

func TestWorkflowRecorderMalformed(t *testing.T) {
	t.Parallel()
	id, spec, state := recorderFixture(t, tasks.RunKindSource, `touch "$FIXTURE_DIR/ran"`)
	frame, err := recorderFrame(spec, map[string]string{"TOKEN": recorderSecret})
	if err != nil {
		t.Fatal(err)
	}
	for name, input := range map[string][]byte{
		"empty": nil, "partial": frame[:len(frame)-1], "trailing": append(slices.Clone(frame), 1),
		"oversized": make([]byte, maxRecorderBytes+1), "extra argument": frame,
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], workflowRecorderFlag)
			if name == "extra argument" {
				cmd.Args = append(cmd.Args, "extra")
			}
			cmd.ExtraFiles, cmd.Stdin, cmd.Env = []*os.File{state}, bytes.NewReader(input), []string{}
			if out, err := cmd.CombinedOutput(); err == nil || len(out) != 0 || ctx.Err() != nil {
				t.Fatal("malformed invocation was accepted, hung or logged data")
			}
		})
	}
	state.Close()
	if got := releasedWorkflowRecord(t, spec.BaseDir, id); got.PID != 0 || got.Done != nil {
		t.Fatal("started on malformed input")
	}
	if _, err := os.Stat(filepath.Join(spec.BaseDir, "ran")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("script ran")
	}
}

func TestWorkflowRecorderStop(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		reason workflowStop
		early  bool
	}{
		{"early cancel", workflowCancel, true},
		{"early stop", workflowShutdown, true},
		{"normal stop", workflowShutdown, false},
		{"retry cancel", workflowCancel, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			id, spec, state := recorderFixture(t, tasks.RunKindCheck, `echo $$ > "$FIXTURE_DIR/started"; exec sleep 30`)
			started := filepath.Join(spec.BaseDir, "started")
			var cmd *exec.Cmd
			if !tc.early {
				cmd = launchRecorder(t, spec, state)
				waitRecorderFile(t, started)
			}
			path := filepath.Join(spec.RunDir, "run.stop")
			if tc.name == "retry cancel" {
				if err := os.Symlink(state.Name(), path); err != nil {
					t.Fatal(err)
				}
				if err := id.requestStop(spec.BaseDir, tc.reason); err == nil {
					t.Fatal("reported success through a symlink")
				}
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			}
			if err := id.requestStop(spec.BaseDir, tc.reason); err != nil {
				t.Fatal(err)
			}
			for _, late := range []workflowStop{workflowShutdown, workflowCancel} {
				if err := id.requestStop(spec.BaseDir, late); err != nil {
					t.Fatal(err)
				}
			}
			if info, err := os.Stat(path); err != nil || info.Mode() != 0o600 {
				t.Fatalf("stop marker: %v %v", info, err)
			}
			if tc.early {
				cmd = launchRecorder(t, spec, state)
			}
			done := awaitRecorder(t, cmd, id, spec)
			if done.Interrupted != (tc.reason == workflowShutdown) || (!done.Interrupted && done.Kind != tasks.VerdictFailure) {
				t.Fatalf("wrong stop reason: %+v", done)
			}
			if tc.early {
				if _, err := os.Stat(started); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("script started after cancellation")
				}
			} else {
				requireGone(t, readPID(t, started))
			}
		})
	}
}

func TestWorkflowRecorderStopRace(t *testing.T) {
	t.Parallel()
	id, spec, _ := recorderFixture(t, tasks.RunKindCheck, "exit 0")
	results := make(chan error, 2)
	for _, reason := range []workflowStop{workflowCancel, workflowShutdown} {
		go func() { results <- id.requestStop(spec.BaseDir, reason) }()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	if reason, err := readWorkflowStop(spec.BaseDir, spec.RunDir); reason == "" || err != nil {
		t.Fatalf("stop: %q, %v", reason, err)
	}
}

func TestWorkflowRecorderTimeoutBeforeStop(t *testing.T) {
	t.Parallel()
	id, spec, state := recorderFixture(t, tasks.RunKindCheck, `trap 'touch "$FIXTURE_DIR/term"' TERM; while :; do sleep 0.1; done`)
	spec.Timeout = 500 * time.Millisecond
	cmd := launchRecorder(t, spec, state)
	waitRecorderFile(t, filepath.Join(spec.BaseDir, "term"))
	if err := id.requestStop(spec.BaseDir, workflowShutdown); err != nil {
		t.Fatal(err)
	}
	if done := awaitRecorder(t, cmd, id, spec); done.Interrupted || done.Message != "the script timed out" {
		t.Fatalf("late stop changed timeout: %+v", done)
	}
}

func TestWorkflowRecorderWrongDescriptor(t *testing.T) {
	t.Parallel()
	id, spec, state := recorderFixture(t, tasks.RunKindSource, `touch "$FIXTURE_DIR/ran"`)
	frame, err := recorderFrame(spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The inode is locked, but this descriptor does not own the lock.
	other, err := os.OpenFile(state.Name(), os.O_RDWR|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], workflowRecorderFlag)
	cmd.ExtraFiles, cmd.Stdin, cmd.Env = []*os.File{other}, bytes.NewReader(frame), []string{}
	if err := cmd.Run(); err == nil || ctx.Err() != nil {
		t.Fatal("recorder accepted another descriptor")
	}
	state.Close()
	if got := releasedWorkflowRecord(t, spec.BaseDir, id); got.PID != 0 || got.Done != nil {
		t.Fatal("script started without owning the lock")
	}
}

func TestWorkflowRecorderAbortsPartialTransfer(t *testing.T) {
	t.Parallel()
	id, spec, state := recorderFixture(t, tasks.RunKindCheck, "exit 0")
	spec.Env = append(spec.Env, "LARGE="+strings.Repeat("x", 2<<20))
	frame, err := recorderFrame(spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", ": > ready; exec sleep 30")
	cmd.Dir = spec.BaseDir
	cmd.Env = []string{}
	cmd.ExtraFiles = []*os.File{state}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- transferRecorder(ctx, cmd, state, frame) }()
	if !testutil.WaitFor(2*time.Second, func() bool {
		_, err := os.Stat(filepath.Join(spec.BaseDir, "ready"))
		return err == nil
	}) {
		t.Error("transfer did not start")
	}
	started := time.Now()
	cancel()
	err = <-done
	if err == nil || strings.Contains(err.Error(), recorderSecret) || cmd.ProcessState == nil || time.Since(started) > 2*time.Second {
		t.Fatal("failed transfer leaked input, hung, or left the helper unreaped")
	}
	if got, err := id.probe(spec.BaseDir); err != nil || !got.Held {
		t.Fatal("lost claim lock on transfer failure")
	}
	state.Close()
	if got := releasedWorkflowRecord(t, spec.BaseDir, id); got.Done != nil || got.PID != 0 {
		t.Fatal("partial transfer started a script")
	}
}

func TestWorkflowRecorderLargeSnapshot(t *testing.T) {
	t.Parallel()
	id, spec, state := recorderFixture(t, tasks.RunKindCheck, "exit 0")
	spec.Snapshot = bytes.Repeat([]byte(`\u003c`), 43*MaxArtifactBytes)
	if done := awaitRecorder(t, launchRecorder(t, spec, state), id, spec); done.Kind != tasks.VerdictPass {
		t.Fatal("snapshot limited by the launch frame")
	}
	raw, err := os.ReadFile(filepath.Join(spec.RunDir, "task.json"))
	if err != nil || !bytes.Equal(raw, spec.Snapshot) {
		t.Fatal("snapshot changed")
	}
}

func TestWorkflowRecorderRefusesPublicStopMarker(t *testing.T) {
	t.Parallel()
	id, spec, _ := recorderFixture(t, tasks.RunKindCheck, "exit 0")
	path := filepath.Join(spec.RunDir, "run.stop")
	if err := os.WriteFile(path, []byte(workflowShutdown), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := id.requestStop(spec.BaseDir, workflowCancel); err == nil {
		t.Fatal("accepted a public marker as a delivered request")
	}
}

func TestWorkflowRecorderFailedLaunch(t *testing.T) {
	t.Parallel()
	id, spec, state := recorderFixture(t, tasks.RunKindCheck, "exit 0")
	path := filepath.Join(spec.RunDir, "task.json")
	if err := os.Symlink(state.Name(), path); err != nil {
		t.Fatal(err)
	}
	cmd, err := startWorkflowRecorder(t.Context(), state, spec, map[string]string{"TOKEN": recorderSecret})
	if cmd != nil {
		_ = cmd.Wait()
		t.Fatal("started recorder through a linked snapshot")
	}
	if err == nil || strings.Contains(err.Error(), recorderSecret) {
		t.Fatal("expected a safe launcher error")
	}
	if got, err := id.probe(spec.BaseDir); err != nil || !got.Held {
		t.Fatal("lost claim lock on preparation failure")
	}
	state.Close()
	if got := releasedWorkflowRecord(t, spec.BaseDir, id); got.PID != 0 || got.Done != nil {
		t.Fatal("unexpected launch")
	}
}
