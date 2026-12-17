package scriptproto

import (
	"os"
	"testing"

	"github.com/alekzonder/tariboy/internal/testutil"
)

// TestMain lets the tests re-run the test binary as the hidden script-run
// wrapper, the way the daemon starts tariboy-shim.
func TestMain(m *testing.M) {
	if len(os.Args) >= 3 && os.Args[1] == ScriptRunMode && os.Args[2] == "--" {
		if RunScript(os.Args[3:]) != nil {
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
