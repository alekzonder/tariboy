package execution

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func orphanSpec(t *testing.T, interactive bool, script string) Spec {
	t.Helper()
	mode := "exec"
	if interactive {
		mode = "tmux"
		if _, err := exec.LookPath("tmux"); err != nil {
			t.Skip("tmux unavailable")
		}
	}
	dir, err := os.MkdirTemp("/tmp", "orphan-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	stub := filepath.Join(dir, "stub")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\n"+script+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return Spec{ShimBin: bin, Socket: filepath.Join(dir, "shim.sock"), IterationDir: dir, IterationID: "orphan", Agent: "a", CWD: dir, Harness: "stub", Mode: mode,
		Env:      []string{"GOCOVERDIR=" + cmp.Or(os.Getenv("GOCOVERDIR"), dir), "HOME=" + dir, "TARIBOY_BASE_DIR=" + dir, "TARIBOY_RUNTIME_DIR=" + dir, "SHELL=/bin/sh", "PATH=" + os.Getenv("PATH"), "TARIBOY_STUB_HARNESS=" + stub, "TMUX_TMPDIR=" + dir},
		Deadline: time.Now().Add(10 * time.Second)}
}

func await(t *testing.T, f func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if f() {
			return
		}
	}
	t.Fatal("timed out")
}

func TestOuterShimDeath(t *testing.T) {
	for _, interactive := range []bool{false, true} {
		t.Run(fmt.Sprintf("interactive=%t", interactive), func(t *testing.T) {
			s := orphanSpec(t, interactive, `exec 3>&-
echo "$TMUX" > location
exec sleep 12`)
			// Capture the exact outer process, including for the tmux supervisor path.
			real := s.ShimBin
			s.ShimBin = filepath.Join(s.CWD, "shim")
			if err := os.WriteFile(s.ShimBin, []byte("#!/bin/sh\necho $$ > outer\nexec \"$REAL_SHIM\" \"$@\"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			s.Env = append(s.Env, "REAL_SHIM="+real)
			if err := Launch(t.Context(), s); err != nil {
				t.Fatal(err)
			}
			var pid int
			await(t, func() bool {
				st, err := Status(t.Context(), s)
				_, e := os.Stat(filepath.Join(s.CWD, "location"))
				pid = st.PID
				return e == nil && err == nil && pid > 1
			})
			cleanupChild(t, pid)
			data, err := os.ReadFile(filepath.Join(s.CWD, "outer"))
			if err != nil {
				t.Fatal(err)
			}
			outer, err := strconv.Atoi(strings.TrimSpace(string(data)))
			if err != nil || outer < 2 {
				t.Fatal("invalid pid")
			}
			if err := syscall.Kill(outer, syscall.SIGKILL); err != nil {
				t.Fatal(err)
			}
			await(t, func() bool { return errors.Is(syscall.Kill(outer, 0), syscall.ESRCH) })
			var serverPID int
			if interactive {
				b, _ := os.ReadFile(filepath.Join(s.CWD, "location"))
				socket, rest, _ := strings.Cut(string(b), ",")
				raw, _, _ := strings.Cut(rest, ",")
				serverPID, err = strconv.Atoi(raw)
				if err != nil || serverPID < 2 {
					t.Fatal("missing server PID")
				}
				if filepath.Base(socket) == "server" && strings.HasPrefix(socket, "/tmp/harnesskit-") {
					defer os.RemoveAll(filepath.Dir(socket))
					defer exec.Command("tmux", "-S", socket, "kill-server").Run()
				}
			}
			if err := syscall.Kill(pid, 0); err != nil {
				t.Fatal("expected live harness", err)
			}
			if active, err := Active(s); err != nil || !active {
				t.Errorf("orphaned harness was not fenced: active=%v err=%v", active, err)
			}
			if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			await(t, func() bool { active, err := Active(s); return !active && err == nil })
			if interactive {
				await(t, func() bool { return errors.Is(syscall.Kill(serverPID, 0), syscall.ESRCH) || zombieChild(serverPID) })
			}
		})
	}
}

func TestStopCleansResistantChild(t *testing.T) {
	for _, interactive := range []bool{false, true} {
		for _, timeout := range []bool{false, true} {
			t.Run(fmt.Sprintf("interactive=%t/timeout=%t", interactive, timeout), func(t *testing.T) {
				s := orphanSpec(t, interactive, `trap 'exit 0' TERM
/bin/sh -c 'trap "" TERM HUP; echo $$ > child; exec sleep 15' &
wait`)
				if timeout {
					s.Deadline = time.Now().Add(time.Second)
				}
				if err := Launch(t.Context(), s); err != nil {
					t.Fatal(err)
				}
				var child int
				await(t, func() bool {
					data, _ := os.ReadFile(filepath.Join(s.CWD, "child"))
					child, _ = strconv.Atoi(strings.TrimSpace(string(data)))
					return child > 1
				})
				cleanupChild(t, child)
				if !timeout {
					if err := Cancel(t.Context(), s); err != nil {
						t.Fatal(err)
					}
				}
				await(t, func() bool { active, err := Active(s); return !active && err == nil })
				if err := syscall.Kill(child, 0); err == nil && !zombieChild(child) {
					t.Fatal("resistant child survived completion")
				}
			})
		}
	}
}

// Linux PID 1 in a container may leave dead children waiting for reap.
func zombieChild(pid int) bool {
	if runtime.GOOS != "linux" {
		return false
	}
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	return errors.Is(err, os.ErrNotExist) || strings.Contains(string(b), ") Z ")
}

func TestShimSignalStopsResistantHarness(t *testing.T) {
	s := orphanSpec(t, false, `trap '' TERM; echo "$PPID" >outer; exec sleep 15`)
	if err := Launch(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	var pid int
	await(t, func() bool {
		b, _ := os.ReadFile(filepath.Join(s.CWD, "outer"))
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		return pid > 1
	})
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	await(t, func() bool { active, err := Active(s); return !active && err == nil })
	if res, err := Result(s); err != nil || res.ExitCode != 137 {
		t.Fatal(res, err)
	}
}

func cleanupChild(t *testing.T, pid int) {
	t.Helper()
	p, err := os.FindProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		defer p.Release()
		if t.Failed() {
			_ = p.Kill()
		}
	})
}
