package commands

import (
	"fmt"
	"os"
	"testing"

	"github.com/alekzonder/tariboy/internal/scriptproto"
	"github.com/alekzonder/tariboy/internal/testutil"
)

func TestMain(m *testing.M) {
	// The test binary runs the scripts of the in-process scripts module
	// (scriptsGateway) as tariboy-module-scripts __script-run.
	if len(os.Args) >= 3 && os.Args[1] == scriptproto.ScriptRunMode && os.Args[2] == "--" {
		if scriptproto.RunScript(os.Args[3:]) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	cleanup, err := testutil.IsolateEnv()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	cleanup()
	os.Exit(code)
}
