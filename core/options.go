package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
)

// Options configures one local runtime. Environment is an optional replacement
// for the host environment inherited by child processes.
type Options struct {
	BaseDir, RuntimeDir string
	ShimBin, MailBin    string
	Environment         []string
	EventRetention      int
	Logger              *slog.Logger
	// Prepare supplies host-managed variables, for example proxy credentials.
	Prepare func(context.Context, Agent, string) (map[string]string, error)
	// Finished releases resources for a completed iteration, including after recovery.
	Finished func(agent, iteration string)
}

func (o *Options) resolve() error {
	if !filepath.IsAbs(o.BaseDir) || !filepath.IsAbs(o.RuntimeDir) {
		return errors.New("absolute base and runtime directories required")
	}
	o.BaseDir = filepath.Clean(o.BaseDir)
	o.RuntimeDir = filepath.Clean(o.RuntimeDir)
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.EventRetention == 0 {
		o.EventRetention = 10000
	}
	if o.Environment == nil {
		o.Environment = os.Environ()
	} else {
		o.Environment = append([]string(nil), o.Environment...)
	}
	for _, item := range []struct {
		path *string
		name string
	}{{&o.ShimBin, "tariboy-shim"}, {&o.MailBin, "tariboy-mail"}} {
		if *item.path == "" {
			*item.path = item.name
		}
		if !filepath.IsAbs(*item.path) && filepath.Base(*item.path) != *item.path {
			return fmt.Errorf("%s must be an absolute path or command name", item.name)
		}
		p, err := exec.LookPath(*item.path)
		if err != nil {
			return err
		}
		*item.path = p
	}
	return nil
}
