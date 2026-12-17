package tasksmodule

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/testutil"
)

// Suspend the recorder before it reads the transferred frame. Its real
// parent dies and the successor must see the inherited lock even with no PID.
func TestSupervisorLauncherDeath(t *testing.T) {
	const testArg = "-test.run=^TestSupervisorLauncherDeath$"
	switch os.Getenv("WORKFLOW_CHILD") {
	case "launcher":
		frame, err := io.ReadAll(os.Stdin)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(os.Args[0], testArg)
		cmd.Env = []string{"WORKFLOW_CHILD=recorder"}
		if err := transferRecorder(t.Context(), cmd, os.NewFile(3, "run.state"), frame); err != nil {
			t.Fatal(err)
		}
		defer cmd.Wait()
		if err := os.WriteFile("pid", []byte(strconv.Itoa(cmd.Process.Pid)), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename("pid", "ready"); err != nil {
			t.Fatal(err)
		}
		return
	case "recorder":
		waitFile(t, "release")
		runWorkflowRecorder()
		return
	}
	// Sequential because the subreaper flag belongs to the whole test process.
	if err := unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 0, 0, 0, 0) })
	for _, mode := range []string{"complete", "partial"} {
		t.Run(mode, func(t *testing.T) {
			h := newHarness(t)
			id, spec, state := recorderFixture(t, tasks.RunKindCheck, "echo started >> starts\nexit 0")
			h.sup.BaseDir = spec.BaseDir
			h.jobs.running = []tasks.ScriptRun{{Kind: id.Kind, ID: id.ID, TaskKey: id.TaskKey, StartedAt: id.StartedAt}}
			if err := spec.prepareSnapshot(state); err != nil {
				t.Fatal(err)
			}
			frame, err := recorderFrame(spec, nil)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "partial" {
				frame = frame[:len(frame)/2]
			}
			parent := exec.Command(os.Args[0], testArg)
			parent.Env = []string{"WORKFLOW_CHILD=launcher"}
			parent.Dir = spec.BaseDir
			parent.ExtraFiles = []*os.File{state}
			parent.Stdin = bytes.NewReader(frame)
			if err := parent.Start(); err != nil {
				t.Fatal(err)
			}
			state.Close()
			release := filepath.Join(spec.BaseDir, "release")
			var child *os.Process
			t.Cleanup(func() {
				_ = os.WriteFile(release, nil, 0o600)
				if parent.ProcessState == nil {
					_ = parent.Wait()
				}
				if child != nil {
					if _, err := child.Wait(); err != nil {
						t.Error(err)
					}
				}
			})
			ready := filepath.Join(spec.BaseDir, "ready")
			waitFile(t, ready)
			pid := readPID(t, ready)
			if err := parent.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			_ = parent.Wait()
			child, err = os.FindProcess(pid)
			if err != nil {
				t.Fatal(err)
			}
			h.start()
			if !testutil.WaitFor(2*time.Second, func() bool {
				h.jobs.mu.Lock()
				defer h.jobs.mu.Unlock()
				return h.jobs.pendingCalls >= 2
			}) {
				t.Fatal("successor never observed held run")
			}
			h.jobs.mu.Lock()
			if len(h.jobs.interrupted) != 0 {
				t.Error("premature loss before recorder start")
			}
			h.jobs.mu.Unlock()
			if err := os.WriteFile(release, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if mode == "complete" {
				if done := h.awaitCompletion(id.ID, 5*time.Second); done.Verdict != tasks.VerdictPass {
					t.Fatalf("completion %+v", done)
				}
			} else {
				h.awaitRecovered()
			}
			starts, err := os.ReadFile(filepath.Join(spec.TaskDir, "starts"))
			if mode == "complete" && string(starts) != "started\n" || mode == "partial" && !os.IsNotExist(err) {
				t.Fatalf("starts %q, %v", starts, err)
			}
		})
	}
}
