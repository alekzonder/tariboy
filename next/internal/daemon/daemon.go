// Package daemon assembles the local runtime and operator endpoints.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/core/shim"
	"github.com/alekzonder/tariboy/next/internal/api"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/internal/daemon/transport"
	"github.com/alekzonder/tariboy/next/internal/version"
	"github.com/alekzonder/tariboy/next/libs/aiproxy"
	"github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/imagekit/paths"
	"github.com/alekzonder/tariboy/next/libs/logkit"
	"github.com/alekzonder/tariboy/next/libs/rpckit/observe"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

func Run(parent context.Context, c config.Config, args ...string) error {
	for {
		control := &transport.Settings{Config: c, Args: args, Restart: make(chan struct{})}
		if err := run(parent, c, control); err != nil {
			return err
		}
		if parent.Err() != nil {
			return nil
		}
		select {
		case <-control.Restart:
			c = control.Next
		default:
			return nil
		}
	}
}

func run(parent context.Context, c config.Config, control *transport.Settings) (result error) {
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
	id := api.Identity{PID: os.Getpid(), Instance: "daemon_" + uuid.NewString(), Version: version.Version, Build: version.Current()}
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
	provider := struct{ trace.TracerProvider }{noop.NewTracerProvider()}
	if c.Tracing.Enabled {
		opts.TracerProvider = &provider
	}
	signals, err := c.TelemetryOptions()
	if err != nil {
		return err
	}
	opts.ProcessPolicy = observe.Policy(signals.Policy())
	if opts.ProcessPolicy.Logs {
		opts.Collect = func(data []byte, channel string) error {
			return control.Telemetry.Ingest(data, channel)
		}
	}
	opts.ThreadIdleTimeout = c.ThreadIdleTimeout
	var proxy *aiproxy.Proxy
	opts.RemoveAgent = func(ctx context.Context, name string, removeFiles func() error) error {
		if proxy != nil {
			return proxy.RemoveAgent(ctx, name, removeFiles)
		}
		return aiproxy.RemoveOfflineAgent(ctx, filepath.Join(c.BaseDir, "aiproxy"), name, removeFiles)
	}
	opts.PrepareProxy = func(ctx context.Context, owner, run string, standalone bool, cfg harnesskit.Config) (*harnesskit.Proxy, *os.File, error) {
		return prepareProxy(ctx, proxy, c.Proxy, owner, run, standalone, cfg)
	}
	opts.Finished = func(agent, id string) { proxy.Finished(agent, id) }
	opts.FinishedThread = func(id, run string) { proxy.FinishOwner(aiproxy.Owner{Thread: id}, run) }
	if err := c.CheckProxy(); err != nil {
		return err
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
		if control.Telemetry != nil {
			result = errors.Join(result, control.Telemetry.Close())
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
	host, err := openTelemetry(control, log, signals)
	if err != nil {
		return err
	}
	if control.Telemetry != nil {
		provider.TracerProvider = control.Telemetry.Provider
	}
	*logger = *host.With("component", "core")
	proxy, err = openProxy(parent, c, r)
	if err != nil {
		return err
	}
	control.Log, control.Identity = log, id
	d := instance{settings: control, runtime: r, proxy: proxy, logger: host, identity: id}
	return d.serve(parent, c)
}

func openProxy(ctx context.Context, c config.Config, r *core.Runtime) (*aiproxy.Proxy, error) {
	p := c.Proxy
	opts := aiproxy.Config{
		Listen: p.Listen, InputPerMillion: p.InputPerMillion, OutputPerMillion: p.OutputPerMillion,
		AgentBudget: p.AgentBudget, IterationBudget: p.IterationBudget,
		TranscriptBodies: p.TranscriptBodies, TranscriptDir: c.BaseDir,
		AutoPricing: !p.ExplicitRates, RefreshPrices: true,
		RecoverListener: func(token string) (net.Listener, error) { return shim.RecoverProxy(c.RuntimeDir, token) },
		VerifyPeer: func(token, peer, addr string) bool {
			return ownsConnection(shim.ProxyGroup(c.RuntimeDir, token), peer, addr)
		},
		ActiveThread: func(id, run string) (bool, error) { return r.Threads.Active(ctx, id, run) },
		Active:       func(agent, id string) (bool, error) { return r.Iterations.Active(ctx, agent, id) },
	}
	return aiproxy.Open(filepath.Join(c.BaseDir, "aiproxy"), opts)
}

func prepareProxy(ctx context.Context, proxy *aiproxy.Proxy, p config.Proxy, name, run string, standalone bool, cfg harnesskit.Config) (*harnesskit.Proxy, *os.File, error) {
	o := aiproxy.Owner{Agent: name, Iteration: run}
	if standalone {
		o = aiproxy.Owner{Thread: name}
	}
	cfg.Proxy = &harnesskit.Proxy{Routes: map[string]harnesskit.Route{"openai": {BaseURL: p.OpenAIURL}, "anthropic": {BaseURL: p.AnthropicURL}}}
	routes, err := cfg.ProxyRoutes(ctx)
	if err != nil {
		return nil, nil, diagnostickit.New("proxy.route", fmt.Sprintf("%s %s: cannot verify proxy route", cfg.Harness, cfg.Mode)).WithHint("Check the installed CLI, provider and model. Confirm custom endpoints outside the project.").WithCause(err)
	}
	if routes == nil {
		return nil, nil, nil
	}
	bindings := make(map[string]aiproxy.Route, len(routes))
	for id, r := range routes {
		bindings[id] = aiproxy.Route{Provider: r.Provider, BaseURL: r.BaseURL, Public: cfg.PublicProxyEndpoint()}
	}
	url, err := proxy.PrepareRoutes(ctx, o, run, bindings)
	if err != nil {
		return nil, nil, diagnostickit.New("proxy.lease", fmt.Sprintf("%s %s: proxy lease unavailable", cfg.Harness, cfg.Mode)).WithCause(err)
	}
	f, err := proxy.ListenerFile()
	if err != nil {
		proxy.FinishOwner(o, run)
		return nil, nil, err
	}
	return &harnesskit.Proxy{BaseURL: url, Routes: routes}, f, nil
}
