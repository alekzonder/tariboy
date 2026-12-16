package commands

import (
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/registry"
)

// The daemon lifecycle verbs run in the CLI process: they spawn or signal the
// daemon and tail its log file, so they must work while the daemon is down.

func daemonStart() dispatch.Command {
	return dispatch.Command{Path: "daemon.start", Summary: "Start tariboyd detached (no-op if already running)", Local: cliOnly}
}

func daemonStop() dispatch.Command {
	return dispatch.Command{Path: "daemon.stop", Summary: "Stop the daemon (SIGTERM, then SIGKILL on timeout)", Local: cliOnly}
}

func daemonRestart() dispatch.Command {
	return dispatch.Command{Path: "daemon.restart", Summary: "Restart the daemon (stop then start)", Local: cliOnly}
}

func daemonLogs() dispatch.Command {
	c := dispatch.Command{Path: "daemon.logs", Summary: "Tail ~/.tariboyd/tariboyd.log", Local: cliOnly}
	c.Args = []registry.Arg{
		{Name: "follow", Flag: "follow", Short: "f", Type: registry.Bool, Help: "keep printing new lines"},
		{Name: "tail", Flag: "tail", Type: registry.Int, Default: 200, Help: "how many last lines to print"},
	}
	return c
}
