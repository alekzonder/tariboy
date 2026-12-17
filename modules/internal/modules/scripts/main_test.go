package scripts

import (
	"os"
	"testing"

	"github.com/alekzonder/tariboy/internal/scriptproto"
	"github.com/alekzonder/tariboy/internal/testutil"
)

// TestMain lets the supervisor tests re-run the test binary as the hidden
// script-run wrapper, the way the module binary serves __script-run.
func TestMain(m *testing.M) {
	if len(os.Args) >= 3 && os.Args[1] == scriptproto.ScriptRunMode && os.Args[2] == "--" {
		if scriptproto.RunScript(os.Args[3:]) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	cleanup, err := testutil.IsolateEnv()
	if err != nil {
		panic(err)
	}
	code := m.Run()
	cleanup()
	os.Exit(code)
}
