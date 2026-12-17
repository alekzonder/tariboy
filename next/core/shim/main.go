package shim

import (
	"errors"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// Main is the entry point for a shim executable. Pass os.Args[1:].
func Main(args []string) error {
	if len(args) == 1 && args[0] == "session" {
		return sessionMain()
	}
	if len(args) > 0 && args[0] == "tool" {
		return tool(args[1:], os.Stdout)
	}
	if len(args) >= 6 && args[0] == TmuxSupervisorMode && args[3] == "--locked" && args[4] == "--" {
		// A pane can be scheduled after its outer shim has died. Hold a shared
		// lease before checking the socket, so no recovery can miss a late start.
		path := filepath.Join(filepath.Dir(filepath.Dir(args[2])), "shim.lock")
		lease, err := os.OpenFile(path, os.O_RDWR, 0)
		if err != nil {
			return err
		}
		defer lease.Close()
		if err := syscall.Flock(int(lease.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
			return err
		}
		if _, err := Dial(os.Getenv(tmuxSupervisorSockEnv)).Status(); err != nil {
			return err
		}
		return runTmuxSupervisor(args[2], args[5:], lease)
	}
	if len(args) >= 5 && args[0] == TmuxSupervisorMode && args[3] == "--" {
		return RunTmuxSupervisor(args[1], args[2], args[4:])
	}
	var o Options
	fs := flag.NewFlagSet("tariboy-shim", flag.ContinueOnError)
	fs.StringVar(&o.IterationDir, "iteration-dir", "", "iteration directory")
	fs.StringVar(&o.IterationID, "iteration-id", "", "iteration id")
	fs.StringVar(&o.Agent, "agent", "", "agent name")
	fs.StringVar(&o.ShimSock, "shim-sock", "", "RPC socket")
	fs.StringVar(&o.TmuxSession, "tmux-session", "", "tmux session")
	fs.StringVar(&o.HardDeadline, "hard-deadline", "", "absolute deadline (RFC3339)")
	locked := fs.Bool("locked", false, "inherit iteration lock on fd 3")
	if err := fs.Parse(args); err != nil {
		return err
	}
	o.HarnessArgv = fs.Args()
	if len(o.HarnessArgv) == 0 || o.IterationDir == "" || o.IterationID == "" {
		return errors.New("iteration directory, id and harness command required")
	}
	if *locked {
		syscall.CloseOnExec(3)
		o.lease = os.NewFile(3, "shim.lock")
		defer o.lease.Close()
		if o.TmuxSession != "" {
			// A shared server retains the first client's environment across agents.
			// Keep its Unix path short even with a deeply nested runtime directory.
			dir, err := os.MkdirTemp("/tmp", "tariboy-tmux-")
			if err != nil {
				return err
			}
			defer os.RemoveAll(dir)
			socket := filepath.Join(dir, "server")
			execCommand = func(name string, args ...string) *exec.Cmd {
				return exec.Command(name, append([]string{"-S", socket, "-f", "/dev/null"}, args...)...)
			}
			// A bootstrap error may leave the server alive without a supervisor.
			defer func() { _ = execCommand("tmux", "kill-server").Run() }()
			o.privateTmux = true
		}
	}
	if o.HardDeadline != "" {
		if _, err := parseInputTime(o.HardDeadline); err != nil {
			return err
		}
	}
	return Run(o)
}
