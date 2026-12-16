package cli

import (
	"fmt"
	"os"
	"runtime"

	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/core/selfupdate"
)

// runSelfUpdate is the install step of `update`; tests replace it.
var runSelfUpdate = selfupdate.Run

func updateLocal(c *Ctx, p registry.Request) (any, error) {
	opts, err := updateOptions(p.Params)
	if err != nil {
		fmt.Fprintln(c.ErrOut, "update:", err)
		return nil, registry.ExitCode(2)
	}
	opts.BaseURL = os.Getenv("TARIBOY_UPDATE_BASE_URL")
	opts.Home = os.Getenv("HOME")
	opts.GOOS = runtime.GOOS
	opts.GOARCH = runtime.GOARCH
	opts.Getenv = os.Getenv
	opts.Out = c.Out
	if err := runSelfUpdate(p.Ctx, opts); err != nil {
		fmt.Fprintln(c.ErrOut, "update:", err)
		return nil, registry.ExitCode(1)
	}
	return nil, nil
}

// updateOptions checks the flag combination. An omitted version means the
// newest published release.
func updateOptions(p registry.Params) (selfupdate.Options, error) {
	opts := selfupdate.Options{
		Version: p.String("release"),
		Force:   p.Bool("force"),
		Cleanup: p.Bool("cleanup"),
	}
	keep, keepSet := p["keep"]
	if keepSet {
		opts.Keep = p.Int("keep")
		if opts.Keep < 1 {
			return opts, fmt.Errorf("--keep must be a positive number, got %v", keep)
		}
		if !opts.Cleanup {
			return opts, fmt.Errorf("--keep requires --cleanup")
		}
	}
	if opts.Cleanup && !keepSet {
		opts.Keep = selfupdate.DefaultKeep
	}
	if opts.Version == "" {
		opts.Version = "latest"
	}
	return opts, nil
}
