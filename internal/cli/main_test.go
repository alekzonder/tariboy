package cli_test

import (
	"fmt"
	"os"
	"testing"

	"github.com/alekzonder/tariboy/internal/testutil"
)

func TestMain(m *testing.M) {
	cleanup, err := testutil.IsolateEnv()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	var code int
	if len(os.Args) == 4 && os.Args[1] == "--compose-daemon" {
		if err := runComposeDaemon(os.Args[2], os.Args[3]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			code = 1
		}
	} else {
		code = m.Run()
	}
	cleanup()
	os.Exit(code)
}
