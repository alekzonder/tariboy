// Package daemon assembles the local runtime and operator endpoints.
package daemon

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/api"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/internal/version"
	"github.com/alekzonder/tariboy/next/libs/aiproxy"
	"github.com/alekzonder/tariboy/next/libs/imagekit/paths"
	"github.com/alekzonder/tariboy/next/libs/logkit"
)

func Run(parent context.Context, c config.Config) (result error) {
	policy, err := c.Operations.Policy()
	if err != nil {
		return err
	}
	logOptions, err := c.Logging.Options()
	if err != nil {
		return err
	}
	if err := paths.EnsureFormat(c.BaseDir); err != nil {
		return err
	}
	if err := config.PrivateDir(c.RuntimeDir); err != nil {
		return err
	}
	shim, err := config.Helper(c.ShimBin, "tariboy-shim")
	if err != nil {
		return err
	}
	mail, err := config.Helper(c.MailBin, "tariboy-mail")
	if err != nil {
		return err
	}
	// Install the handler after core.Open acquires exclusive ownership and before Start.
	logger := slog.New(slog.DiscardHandler)
	opts := core.Options{OperationPolicy: policy, BaseDir: c.BaseDir, RuntimeDir: c.RuntimeDir, ShimBin: shim, MailBin: mail, Logger: logger}
	opts.ThreadIdleTimeout = c.ThreadIdleTimeout
	var proxy *aiproxy.Proxy
	if c.Proxy.Enabled {
		missingKey := func(harness string) bool {
			return harness == "claude" && c.Proxy.AnthropicKeyFile == "" || harness != "claude" && c.Proxy.OpenAIKeyFile == ""
		}
		opts.Prepare = func(ctx context.Context, a core.Agent, id string) (map[string]string, error) {
			if a.ExecutionMode == "session" && missingKey(a.Harness) {
				return nil, errors.New("missing provider key")
			}
			return proxy.Prepare(ctx, a.Name, id, a.Harness)
		}
		opts.Finished = func(agent, id string) { proxy.Finished(agent, id) }
		opts.PrepareThread = func(ctx context.Context, id, run, harness string) (string, error) {
			if missingKey(harness) {
				return "", errors.New("missing provider key")
			}
			env, err := proxy.PrepareOwner(ctx, aiproxy.Owner{Thread: id}, run)
			return env["TARIBOY_PROXY_URL"], err
		}
		opts.FinishedThread = func(id, run string) { proxy.FinishOwner(aiproxy.Owner{Thread: id}, run) }
	}
	r, err := core.Open(opts)
	if err != nil {
		return err
	}
	var log *logkit.Log
	defer func() {
		result = errors.Join(result, r.Shutdown(context.Background()))
		if proxy != nil {
			result = errors.Join(result, proxy.Close())
		}
		if log != nil {
			result = errors.Join(result, log.Close())
		}
		result = errors.Join(result, r.Close())
	}()
	if err := config.PrivateDir(filepath.Dir(c.Log())); err != nil {
		return err
	}
	log, err = logkit.Open(c.Log(), logOptions)
	if err != nil {
		return err
	}
	*logger = *log.Logger.With("component", "core")
	if c.Proxy.Enabled {
		proxy, err = openProxy(parent, c, r)
		if err != nil {
			return err
		}
	}
	d := instance{runtime: r, proxy: proxy, logger: log.Logger, identity: api.Identity{PID: os.Getpid(), Instance: rand.Text(), Version: version.Version}}
	return d.serve(parent, c)
}

func openProxy(ctx context.Context, c config.Config, r *core.Runtime) (*aiproxy.Proxy, error) {
	p := c.Proxy
	if p.OpenAIKeyFile == "" && p.AnthropicKeyFile == "" {
		return nil, errors.New("proxy requires a provider key file")
	}
	opts := aiproxy.Config{Listen: p.Listen, OpenAIURL: p.OpenAIURL, AnthropicURL: p.AnthropicURL, InputPerMillion: p.InputPerMillion, OutputPerMillion: p.OutputPerMillion, AgentBudget: p.AgentBudget, IterationBudget: p.IterationBudget}
	opts.TranscriptBodies, opts.TranscriptDir = p.TranscriptBodies, c.BaseDir
	for _, item := range []struct {
		path string
		key  *string
	}{{p.OpenAIKeyFile, &opts.OpenAIKey}, {p.AnthropicKeyFile, &opts.AnthropicKey}} {
		if item.path == "" {
			continue
		}
		key, err := config.ReadToken(item.path)
		if err != nil {
			return nil, err
		}
		*item.key = key
	}
	opts.ActiveThread = func(id, run string) (bool, error) { return r.Threads.Active(ctx, id, run) }
	opts.Active = func(agent, id string) (bool, error) {
		it, err := r.Iterations.Get(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return it.Agent == agent && it.Status == "running", err
	}
	return aiproxy.Open(filepath.Join(c.BaseDir, "aiproxy"), opts)
}
