package commands

import (
	"fmt"

	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/operatorproto"
)

// update runs in the CLI process: it replaces the daemon and CLI binaries
// themselves, so it must work while the daemon is down.
func update() dispatch.Command {
	return dispatch.Command{
		Path:    "update",
		Summary: "Install a published release over this installer-managed installation",
		Help: `Usage: tariboy update [VERSION|latest] [--force] [--cleanup [--keep N]]

Download a published release from GitHub and install it over this
installer-managed installation, then restart a running daemon.

Only installer-managed linux-x86_64 and linux-aarch64 installations can be
updated. The download root can be overridden with TARIBOY_UPDATE_BASE_URL.`,
		Args: []registry.Arg{
			{Name: "release", Type: registry.String, Default: "latest", Help: "release version to install, given as the first argument; 'latest' resolves the newest published release"},
			{Name: "force", Flag: "force", Type: registry.Bool, Help: "reinstall even when that version is already active"},
			{Name: "cleanup", Flag: "cleanup", Type: registry.Bool, Help: "after a successful update, delete older releases from ~/.local/lib/tariboy; the active release is always kept"},
			{Name: "keep", Flag: "keep", Type: registry.Int, Help: fmt.Sprintf("with --cleanup, how many of the newest releases to keep (default %d)", operatorproto.DefaultKeep)},
		},
		Local: cliOnly,
	}
}
