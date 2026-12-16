package cli

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/alekzonder/tariboy/internal/core/daemonctl"
	"github.com/alekzonder/tariboy/internal/core/registry"
)

// The daemon lifecycle verbs run in the CLI process: they spawn or signal the
// daemon and tail its log file, so they must work while the daemon is down.

func daemonLifecycle(verb string) HandlerFunc {
	return func(c *Ctx, p registry.Request) (any, error) {
		cfg, err := daemonctl.ResolveConfig(os.Getenv)
		if err != nil {
			fmt.Fprintln(c.ErrOut, "daemon:", err)
			return nil, registry.ExitCode(1)
		}
		switch verb {
		case "start":
			_, err = daemonctl.EnsureUp(p.Ctx, cfg, c.Out)
		case "stop":
			err = daemonctl.Down(p.Ctx, cfg, c.Out)
		case "restart":
			err = daemonctl.Restart(p.Ctx, cfg, c.Out)
		case "logs":
			err = daemonctl.TailLog(p.Ctx, cfg, p.IntOr("tail", 200), p.Bool("follow"), c.Out)
		}
		if err != nil {
			fmt.Fprintf(c.ErrOut, "daemon %s: %v\n", verb, err)
			return nil, registry.ExitCode(1)
		}
		return nil, nil
	}
}

// DaemonStopped is the local daemon status result when no daemon runs.
type DaemonStopped struct {
	Running bool `json:"running"`
}

// daemonStatusLocal probes the daemon socket from the CLI. A running daemon
// prints its pid and version, or with --json its full status; a stopped one
// prints "stopped", or {"running":false}, and exits 1.
func daemonStatusLocal(c *Ctx, p registry.Request) (any, error) {
	cfg, err := daemonctl.ResolveConfig(os.Getenv)
	if err != nil {
		fmt.Fprintln(c.ErrOut, "daemon:", err)
		return nil, registry.ExitCode(1)
	}
	s := daemonctl.GetStatus(cfg)
	if !s.Running {
		if c.JSON {
			fmt.Fprintln(c.Out, `{"running":false}`)
		} else {
			fmt.Fprintln(c.Out, "stopped")
		}
		return DaemonStopped{Running: false}, nil
	}
	if c.JSON {
		if len(s.Raw) == 0 {
			s.Raw = json.RawMessage(`{}`)
		}
		fmt.Fprintln(c.Out, string(s.Raw))
	} else {
		fmt.Fprintf(c.Out, "running (pid %d, version %s)\n", s.Pid, s.Version)
	}
	return s.Raw, nil
}

// stoppedExitCode is 1 for a {"running":false} status.
func stoppedExitCode(raw json.RawMessage) int {
	var status struct {
		Running *bool `json:"running"`
	}
	if json.Unmarshal(raw, &status) == nil && status.Running != nil && !*status.Running {
		return 1
	}
	return 0
}
