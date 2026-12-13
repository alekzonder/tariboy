package tasksmodule

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/gob"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"time"

	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/scriptproto"
)

const (
	workflowRecorderFlag = "--workflow-recorder"
	maxRecorderBytes     = 16 << 20
)

var errRecorder = errors.New("cannot start workflow recorder")

// This pipe is private to two copies of the same executable. Gob preserves
// arbitrary environment bytes and omits Spec's function fields.
type workflowLaunch struct {
	Spec          Spec
	Secrets       map[string]string
	SnapshotBytes int64
}

func recorderFrame(spec Spec, secrets map[string]string) ([]byte, error) {
	launch := workflowLaunch{Spec: spec, Secrets: secrets, SnapshotBytes: int64(len(spec.Snapshot))}
	launch.Spec.Snapshot = nil
	buf := bytes.NewBuffer(make([]byte, 4))
	if err := gob.NewEncoder(buf).Encode(launch); err != nil || buf.Len() > maxRecorderBytes {
		return nil, errRecorder
	}
	frame := buf.Bytes()
	binary.BigEndian.PutUint32(frame, uint32(len(frame)))
	return frame, nil
}

// A task's artifacts have no aggregate size limit. Write the existing task.json
// under the claim lock, so the launch metadata can stay bounded.
func (spec Spec) prepareSnapshot(state *os.File) error {
	if spec.Kind == tasks.RunKindSource {
		return nil
	}
	if filepath.Dir(state.Name()) != spec.RunDir || workflowDir(spec.BaseDir, spec.RunDir, false) != nil {
		return errRecorder
	}
	f, err := os.OpenFile(filepath.Join(spec.RunDir, "task.json"), os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return errRecorder
	}
	_, err = f.Write(spec.Snapshot)
	if f.Close() != nil || err != nil {
		return errRecorder
	}
	return nil
}

// A successful transfer closes the parent's copy of state. On error no
// script can start and the caller still owns the lock to record the failure.
func startWorkflowRecorder(ctx context.Context, state *os.File, spec Spec, secrets map[string]string) (*exec.Cmd, error) {
	exe, err := os.Executable()
	if err != nil || !filepath.IsAbs(exe) {
		return nil, errRecorder
	}
	frame, err := recorderFrame(spec, secrets)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := spec.prepareSnapshot(state); err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, workflowRecorderFlag)
	cmd.Env = []string{}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.ExtraFiles = []*os.File{state}
	if err := transferRecorder(ctx, cmd, state, frame); err != nil {
		return nil, err
	}
	return cmd, nil
}

func transferRecorder(ctx context.Context, cmd *exec.Cmd, state *os.File, frame []byte) error {
	r, w, err := os.Pipe()
	if err != nil {
		return errRecorder
	}
	defer w.Close()
	cmd.Stdin = r
	if err := ctx.Err(); err != nil {
		r.Close()
		return err
	}
	if cmd.Start() != nil {
		r.Close()
		return errRecorder
	}
	r.Close()
	stop := context.AfterFunc(ctx, func() { w.Close() })
	defer stop()
	err = w.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if err == nil {
		var n int
		if n, err = w.Write(frame); n == len(frame) {
			state.Close()
			return nil
		}
	}
	// The incomplete frame cannot launch anything, even after EOF.
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if errors.Is(err, os.ErrClosed) && ctx.Err() != nil {
		return ctx.Err()
	}
	return errRecorder
}

// DispatchWorkflowRecorder must run before module discovery or service startup.
// Never log the input or an error that could quote it.
func DispatchWorkflowRecorder() {
	// Flag parsing stops at a positional argument or "--". Reject a misplaced
	// recorder token there too, before it can start a second service.
	if len(os.Args) < 2 || !slices.Contains(os.Args[1:], workflowRecorderFlag) {
		return
	}
	if len(os.Args) != 2 || !runWorkflowRecorder() {
		os.Exit(1)
	}
	os.Exit(0)
}

func runWorkflowRecorder() bool {
	syscall.CloseOnExec(3)
	state := os.NewFile(3, "run.state")
	defer state.Close()
	info, err := state.Stat()
	if err != nil || info.Mode() != 0o600 || info.Size() <= 0 || info.Size() > MaxResultBytes {
		return false
	}
	frame, err := io.ReadAll(io.LimitReader(os.Stdin, maxRecorderBytes+1))
	os.Stdin.Close()
	if err != nil || len(frame) < 4 || len(frame) > maxRecorderBytes || int(binary.BigEndian.Uint32(frame)) != len(frame) {
		return false
	}
	var launch workflowLaunch
	body := bytes.NewReader(frame[4:])
	if gob.NewDecoder(body).Decode(&launch) != nil || body.Len() != 0 || !launch.Spec.matchesState(state, info) {
		return false
	}
	if launch.Spec.Kind != tasks.RunKindSource {
		task, err := os.Lstat(filepath.Join(launch.Spec.RunDir, "task.json"))
		if err != nil || task.Mode() != 0o600 || task.Size() != launch.SnapshotBytes {
			return false
		}
		launch.Spec.snapshotReady = true
	}
	return launch.run(state)
}

// Bind the inherited descriptor to this exact, still locked claim.
func (spec Spec) matchesState(state *os.File, info os.FileInfo) bool {
	raw := make([]byte, info.Size())
	var id workflowIdentity
	if _, err := state.ReadAt(raw, 0); err != nil || json.Unmarshal(raw, &id) != nil ||
		id.StartedAt == "" || !bytes.Equal(raw, id.header()) || id.Kind != spec.Kind || spec.RunID != strconv.FormatInt(id.ID, 10) {
		return false
	}
	dir, err := id.runDir(spec.BaseDir)
	if err != nil || dir != spec.RunDir || filepath.Join(dir, "../../state") != spec.TaskDir || workflowDir(spec.BaseDir, dir, false) != nil {
		return false
	}
	path := scriptproto.StatePath(filepath.Join(dir, "run.log"))
	file, held, _ := scriptproto.OpenState(path)
	if file == nil {
		return false
	}
	defer file.Close()
	other, err := file.Stat()
	return err == nil && held && os.SameFile(info, other) &&
		syscall.Flock(int(state.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil
}

func (launch workflowLaunch) run(state *os.File) bool {
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	spec := launch.Spec
	spec.pollStop = func() {
		if reason, err := readWorkflowStop(spec.BaseDir, spec.RunDir); err == nil && reason != "" {
			cancel(reason)
		}
	}
	spec.OnStart = func(pid int) {
		if recordWorkflowPID(state, pid) != nil {
			panic("record workflow pid") // Execute kills and reaps on failed bookkeeping.
		}
		go func() {
			tick := time.NewTicker(50 * time.Millisecond)
			defer tick.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
					spec.pollStop()
				}
			}
		}()
	}
	res := Execute(ctx, spec)
	cancel(nil)
	done := res.completion(spec.Kind, launch.Secrets)
	return recordWorkflowCompletion(state, spec.Kind, done) == nil
}

func (r Result) completion(kind tasks.RunKind, secrets map[string]string) workflowCompletion {
	done := workflowCompletion{FinishedAt: r.Finished, ExitCode: r.ExitCode, Interrupted: r.Interrupted}
	if r.Interrupted {
		return done
	}
	if kind == tasks.RunKindSource {
		source := redactSourceCompletion(tasks.SourceCompletion{
			Verdict: r.Verdict.Kind, Message: r.Verdict.Message, Items: r.Verdict.Items,
		}, secrets)
		done.Verdict = Verdict{Kind: source.Verdict, Message: source.Message, Items: source.Items}
	} else {
		run := redactCompletion(tasks.RunCompletion{
			Verdict: r.Verdict.Kind, Outcome: r.Verdict.Outcome, Message: r.Verdict.Message, Artifacts: r.Verdict.Artifacts,
		}, secrets)
		done.Verdict = Verdict{Kind: run.Verdict, Outcome: run.Outcome, Message: run.Message, Artifacts: run.Artifacts}
	}
	return done
}
