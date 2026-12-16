package testutil

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
)

// BuildTasksBinaries builds a matching Tasks module and client into dir.
func BuildTasksBinaries(cwd, dir string) error {
	return buildModuleBinaries(cwd, dir, "tariboy-module-tasks", "tariboy-tasks")
}

// BuildTeamModules builds Stores, Compose, Scheduler and Groups for a full installation.
func BuildTeamModules(cwd, dir string) error {
	return buildModuleBinaries(cwd, dir, "tariboy-module-stores", "tariboy-module-compose", "tariboy-module-scheduler", "tariboy-module-groups")
}

// BuildTelegram builds the bundled Telegram program for an isolated daemon.
func BuildTelegram(cwd, dir string) error {
	return buildModuleBinaries(cwd, dir, "tariboy-plugin-telegram")
}

// cwd is a directory inside the module, captured before tests change it.
// Propagate the race detector to the child when the test uses it.
func buildModuleBinaries(cwd, dir string, names ...string) error {
	args := []string{"build", "-o", dir + string(filepath.Separator)}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "-race" && setting.Value == "true" {
				args = append(args, "-race")
			}
		}
	}
	for _, name := range names {
		args = append(args, "github.com/alekzonder/tariboy/cmd/"+name)
	}
	cmd := exec.Command("go", args...)
	cmd.Dir = cwd
	cmd.Env = append(os.Environ(), "HOME="+RealHome())
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("build %v: %w\n%s", names, err, out)
	}
	return nil
}
