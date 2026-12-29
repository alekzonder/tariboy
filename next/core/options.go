package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/execution"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/mailkit"
	"github.com/alekzonder/tariboy/next/libs/operationkit"
	"github.com/alekzonder/tariboy/next/libs/rpckit/observe"
	"go.opentelemetry.io/otel/trace"
)

// Options configures one local runtime. Environment is an optional replacement
// for the host environment. By default child PATH comes from the login shell
// unless the launcher has already set TARIBOY_SHELL_ENV.
type Options struct {
	BaseDir, RuntimeDir string
	ShimBin, MailBin    string
	Environment         []string
	EventRetention      int
	OperationPolicy     operationkit.Policy
	MailPolicy          mailkit.Policy
	Logger              *slog.Logger
	TracerProvider      trace.TracerProvider
	// ProcessPolicy applies to private child channels. Collect must validate and enqueue without blocking.
	ProcessPolicy     observe.Policy
	Collect           func([]byte, string) error
	ThreadIdleTimeout time.Duration
	PrepareThread     func(ctx context.Context, id, run, harness string) (string, error)
	// PrepareThreadMode takes precedence over PrepareThread and selects a route by execution mode.
	PrepareThreadMode func(ctx context.Context, id, run, harness, mode string) (string, error)
	FinishedThread    func(id, run string)
	// PrepareProxy binds a lease to the owner, run and resolved client environment.
	// The bool selects a standalone thread. The caller closes the returned listener file.
	PrepareProxy func(context.Context, string, string, bool, harnesskit.Config) (*harnesskit.Proxy, *os.File, error)
	// Prepare supplies host-managed variables, for example proxy credentials.
	Prepare func(context.Context, Agent, string) (map[string]string, error)
	// Finished releases resources for a completed iteration, including after recovery.
	Finished func(agent, iteration string)
	// RemoveAgent must run removeFiles while host writers are excluded. May be retried.
	RemoveAgent func(ctx context.Context, name string, removeFiles func() error) error
}

func (o *Options) resolve() error {
	if o.PrepareThreadMode == nil && o.PrepareThread != nil {
		prepare := o.PrepareThread
		o.PrepareThreadMode = func(ctx context.Context, id, run, harness, mode string) (string, error) {
			return prepare(ctx, id, run, harness)
		}
	}
	if o.ThreadIdleTimeout < 0 {
		return errors.New("negative thread idle timeout")
	}
	if o.ThreadIdleTimeout == 0 {
		o.ThreadIdleTimeout = 15 * time.Minute
	}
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

// Probe once, after storage validation, without changing the embedding process.
func (o *Options) resolveEnvironment() {
	if o.Environment != nil {
		o.Environment = slices.Clone(o.Environment)
	} else {
		o.Environment = os.Environ()
		if os.Getenv("TARIBOY_SHELL_ENV") == "" {
			o.Environment = append(o.Environment, "PATH="+execution.UserPath(context.Background()))
		}
	}
	// Proxy leases belong to a single run and come from the prepare hooks.
	o.Environment = slices.DeleteFunc(o.Environment, func(item string) bool {
		return strings.HasPrefix(item, "TARIBOY_PROXY_URL=")
	})
}

// HarnessPath returns the effective executable search path for new launches.
func (r *Runtime) HarnessPath() string {
	for _, item := range slices.Backward(r.opts.Environment) {
		if path, ok := strings.CutPrefix(item, "PATH="); ok {
			return path
		}
	}
	return ""
}
