package shim

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/alekzonder/tariboy/next/core/internal/logindex"
)

// Main is the entry point for a shim executable. Pass os.Args[1:].
func Main(args []string) error {
	if len(args) == 1 && args[0] == "session" {
		return sessionMain()
	}
	if len(args) > 0 && args[0] == "tool" {
		return tool(args[1:], os.Stdout)
	}
	if len(args) == 3 && args[0] == TmuxSupervisorMode && args[1] == "--log" {
		w, err := logindex.Create(args[2])
		if err != nil {
			return err
		}
		_, err = io.Copy(w, os.Stdin)
		w.Close()
		if err != nil {
			return err
		}
		return os.WriteFile(args[2]+".done", nil, 0600)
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
	return errors.New("invalid shim command")
}
