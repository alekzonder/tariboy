package execution

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

func TestZombieGroupCanFinish(t *testing.T) {
	s := Spec{IterationDir: t.TempDir()}
	cmd := exec.Command("/bin/true")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	pid := cmd.Process.Pid
	if err := os.WriteFile(filepath.Join(s.IterationDir, "shim.lock"), []byte(strconv.Itoa(pid)), 0600); err != nil {
		t.Fatal(err)
	}
	var status unix.Siginfo
	if err := unix.Waitid(unix.P_PID, pid, &status, unix.WEXITED|unix.WNOWAIT, nil); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(-pid, 0); err != nil {
		t.Fatal(err)
	}
	if active, err := Active(s); err != nil || active {
		t.Fatalf("zombie blocks recovery: %v %v", active, err)
	}
}
