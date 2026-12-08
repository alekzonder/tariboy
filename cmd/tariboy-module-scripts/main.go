// Command tariboy-module-scripts is the agent scripts module: a protocol 2
// module the daemon supervises. "manifest" prints its plugin.json,
// "--version" its version, and "__script-run -- argv…" runs one script as the
// wrapper that owns its run; anything else serves the module.
package main

import (
	"fmt"
	"os"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modules/scripts"
	"github.com/alekzonder/tariboy/internal/scriptproto"
	"github.com/alekzonder/tariboy/internal/version"
)

func main() {
	if len(os.Args) >= 3 && os.Args[1] == scriptproto.ScriptRunMode && os.Args[2] == "--" {
		if err := scriptproto.RunScript(os.Args[3:]); err != nil {
			fmt.Fprintln(os.Stderr, "tariboy-module-scripts script run:", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && (os.Args[1] == "--version" || os.Args[1] == "version") {
		fmt.Println(version.Version)
		return
	}
	m := scripts.New(scripts.Config{Version: version.Version})
	modkit.Main(m.Module, m.Start)
}
