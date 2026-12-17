// Package daemon assembles the local runtime and operator endpoints.
package daemon

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/alekzonder/tariboy/core"
	"github.com/alekzonder/tariboy/libs/aiproxy"
	"github.com/alekzonder/tariboy/libs/imagekit/paths"
	"github.com/alekzonder/tariboy/next/internal/api"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/internal/daemon/transport"
	"github.com/alekzonder/tariboy/next/internal/version"
)

// Helper prefers siblings for the packaged distribution. Explicit names
// are resolved using PATH, as in the embedded API.
func Helper(value, name string) (string, error) {
	if value != "" {
		if !filepath.IsAbs(value) && value != filepath.Base(value) {
			return "", fmt.Errorf("%s must be an absolute path or command", name)
		}
		return exec.LookPath(value)
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	sibling := filepath.Join(filepath.Dir(exe), name)
	if _, err := os.Lstat(sibling); !errors.Is(err, os.ErrNotExist) {
		return exec.LookPath(sibling)
	}
	return exec.LookPath(name)
}

func privateDir(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !st.IsDir() || st.Mode().Perm()&0077 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		return fmt.Errorf("expected a private directory owned by the current user at %s", dir)
	}
	return nil
}

// OpenLog validates the shared base before the CLI redirects any diagnostics.
func OpenLog(c config.Config) (*os.File, error) {
	if err := paths.EnsureFormat(c.BaseDir); err != nil {
		return nil, err
	}
	if err := privateDir(filepath.Dir(c.Log())); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(c.Log(), os.O_WRONLY|os.O_CREATE|os.O_APPEND|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 {
		f.Close()
		return nil, errors.New("expected a private regular log file")
	}
	return f, nil
}

func Run(parent context.Context, c config.Config) (result error) {
	logFile, err := OpenLog(c)
	if err != nil {
		return err
	}
	defer logFile.Close()
	if err := privateDir(c.RuntimeDir); err != nil {
		return err
	}
	shim, err := Helper(c.ShimBin, "tariboy-shim")
	if err != nil {
		return err
	}
	mail, err := Helper(c.MailBin, "tariboy-mail")
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewTextHandler(logFile, nil))
	opts := core.Options{BaseDir: c.BaseDir, RuntimeDir: c.RuntimeDir, ShimBin: shim, MailBin: mail, Logger: logger}
	var proxy *aiproxy.Proxy
	if c.Proxy.Enabled {
		opts.Prepare = func(ctx context.Context, a core.Agent, id string) (map[string]string, error) {
			return proxy.Prepare(ctx, a.Name, id, a.Harness)
		}
		opts.Finished = func(agent, id string) { proxy.Finished(agent, id) }
	}
	r, err := core.Open(opts)
	if err != nil {
		return err
	}
	defer func() {
		result = errors.Join(result, r.Shutdown(context.Background()))
		if proxy != nil {
			result = errors.Join(result, proxy.Close())
		}
		result = errors.Join(result, r.Close())
	}()
	if c.Proxy.Enabled {
		proxy, err = openProxy(parent, c, r)
		if err != nil {
			return err
		}
	}
	d := instance{runtime: r, proxy: proxy, logger: logger, identity: api.Identity{PID: os.Getpid(), Instance: rand.Text(), Version: version.Version}}
	return d.serve(parent, c)
}

func openProxy(ctx context.Context, c config.Config, r *core.Runtime) (*aiproxy.Proxy, error) {
	p := c.Proxy
	opts := aiproxy.Config{Listen: p.Listen, OpenAIURL: p.OpenAIURL, AnthropicURL: p.AnthropicURL, InputPerMillion: p.InputPerMillion, OutputPerMillion: p.OutputPerMillion, AgentBudget: p.AgentBudget, IterationBudget: p.IterationBudget}
	for _, item := range []struct {
		path string
		key  *string
	}{{p.OpenAIKeyFile, &opts.OpenAIKey}, {p.AnthropicKeyFile, &opts.AnthropicKey}} {
		if item.path == "" {
			continue
		}
		key, err := transport.ReadToken(item.path)
		if err != nil {
			return nil, err
		}
		*item.key = key
	}
	opts.Active = func(agent, id string) (bool, error) {
		it, err := r.Iterations.Get(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return it.Agent == agent && it.Status == "running", err
	}
	return aiproxy.Open(filepath.Join(c.BaseDir, "aiproxy"), opts)
}
