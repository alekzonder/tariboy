package daemon

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/scriptproto"
	"github.com/alekzonder/tariboy/internal/testutil"
)

func TestMain(m *testing.M) {
	// The test binary stands in for a protocol 2 module process.
	if os.Getenv(fakeModuleEnv) == "module" {
		fakeModuleMain()
		return
	}
	// The test binary stands in for tariboy-shim when a script run starts.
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
	removeModuleBinaries()
	if tasksBinaries.dir != "" {
		_ = os.RemoveAll(tasksBinaries.dir)
	}
	cleanup()
	os.Exit(code)
}

func TestWorkflowRecorderEntry(t *testing.T) {
	t.Parallel()
	const mode = "--workflow-recorder"
	bin := filepath.Join(tasksModuleBinaries(t), "tariboy-module-tasks")
	for _, args := range [][]string{{mode}, {mode, "extra"}, {"--version", mode}, {"manifest", mode}, {"--", mode}, {"junk", mode}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			t.Parallel()
			root := testutil.ShortDir(t)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bin, args...)
			cmd.Env = []string{"HOME=" + root, "TMPDIR=" + filepath.Join(root, "missing"),
				"TARIBOY_BASE_DIR=" + filepath.Join(root, "base"), "TARIBOY_RUNTIME_DIR=" + filepath.Join(root, "runtime"),
				"TARIBOY_HTTP_ADDR=127.0.0.1:0", "TARIBOY_ONBOARDING=off"}
			out, err := cmd.CombinedOutput()
			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 || len(out) != 0 {
				t.Fatalf("recorder without state: exit %v (%v), output %q", cmd.ProcessState, err, out)
			}
			if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
				t.Fatalf("unexpected service startup: %v, %v", entries, err)
			}
		})
	}
}
