package testutil

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
)

// BuildTasksBinaries builds a matching Tasks module and client into dir.
// cwd is a directory inside the module, captured before tests change it.
// Propagate the race detector to the child when the test uses it.
func BuildTasksBinaries(cwd, dir string) error {
	args := []string{"build", "-o", dir + string(filepath.Separator)}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "-race" && setting.Value == "true" {
				args = append(args, "-race")
			}
		}
	}
	cmd := exec.Command("go", append(args,
		"github.com/alekzonder/tariboy/cmd/tariboy-module-tasks",
		"github.com/alekzonder/tariboy/cmd/tariboy-tasks")...)
	cmd.Dir = cwd
	cmd.Env = append(os.Environ(), "HOME="+RealHome())
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("build Tasks binaries: %w\n%s", err, out)
	}
	return nil
}
