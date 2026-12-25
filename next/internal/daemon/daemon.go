// Package daemon assembles the local runtime and operator endpoints.
package daemon

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/api"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/internal/version"
	"github.com/alekzonder/tariboy/next/libs/aiproxy"
	"github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/imagekit/paths"
	"github.com/alekzonder/tariboy/next/libs/logkit"
	"github.com/google/uuid"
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
	id := api.Identity{PID: os.Getpid(), Instance: "daemon_" + uuid.NewString(), Version: version.Version}
	if c.AuthRecovery {
		if c.Mode != "secure" {
			return errors.New("recovery requires secure mode")
		}
		lock, err := config.LockBase(c.BaseDir)
		if err != nil {
			return err
		}
		defer lock.Close()
		if err := config.PrivateDir(filepath.Dir(c.Log())); err != nil {
			return err
		}
		log, err := logkit.Open(c.Log(), logOptions)
		if err != nil {
			return err
		}
		defer log.Close()
		return instance{logger: log.Logger, identity: id}.serve(parent, c)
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
	opts := core.Options{MailPolicy: c.Mail.Policy, OperationPolicy: policy, BaseDir: c.BaseDir, RuntimeDir: c.RuntimeDir, ShimBin: shim, MailBin: mail, Logger: logger}
	opts.ThreadIdleTimeout = c.ThreadIdleTimeout
	var proxy *aiproxy.Proxy
	opts.RemoveAgent = func(ctx context.Context, name string, removeFiles func() error) error {
		if proxy != nil {
			return proxy.RemoveAgent(ctx, name, removeFiles)
		}
		return aiproxy.RemoveOfflineAgent(ctx, filepath.Join(c.BaseDir, "aiproxy"), name, removeFiles)
	}
	if c.Proxy.Enabled {
		lease := func(ctx context.Context, owner aiproxy.Owner, run, name, mode string) (string, error) {
			if err := proxyRoute(c.Proxy, name, mode); err != nil {
				return "", err
			}
			env, err := proxy.PrepareOwner(ctx, owner, run)
			if err != nil || env["TARIBOY_PROXY_URL"] == "" {
				return "", diagnostickit.New("proxy.route", fmt.Sprintf("%s %s version unknown: proxy lease unavailable", name, mode))
			}
			return env["TARIBOY_PROXY_URL"], nil
		}
		opts.Prepare = func(ctx context.Context, a core.Agent, id string) (map[string]string, error) {
			url, err := lease(ctx, aiproxy.Owner{Agent: a.Name, Iteration: id}, id, a.Harness, a.ExecutionMode)
			return map[string]string{"TARIBOY_PROXY_URL": url}, err
		}
		opts.Finished = func(agent, id string) { proxy.Finished(agent, id) }
		opts.PrepareThreadMode = func(ctx context.Context, id, run, harness, mode string) (string, error) {
			return lease(ctx, aiproxy.Owner{Thread: id}, run, harness, mode)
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
	if err := c.CheckBase(); err != nil {
		return err
	}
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
	d := instance{runtime: r, proxy: proxy, logger: log.Logger, identity: id}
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

func proxyRoute(p config.Proxy, name, mode string) error {
	c, err := harnesskit.Catalog(name, mode)
	if err != nil {
		if mode != "session" {
			return harnesskit.ErrUnsupported
		}
		c, err = harnesskit.Catalog(name, "exec")
		if err != nil {
			return harnesskit.ErrUnsupported
		}
	}
	if c.Mode != mode || c.VerifiedVersion == "" || c.Provider != "anthropic" && c.Provider != "openai" {
		return diagnostickit.New("proxy.route", fmt.Sprintf("%s %s version unknown: no verified proxy route", name, mode))
	}
	if c.Provider == "anthropic" && p.AnthropicKeyFile == "" || c.Provider == "openai" && p.OpenAIKeyFile == "" {
		return diagnostickit.New("proxy.route", fmt.Sprintf("%s %s requires version %s: missing %s provider key", name, mode, c.VerifiedVersion, c.Provider))
	}
	return nil
}
