package daemon

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/agentdir"
	"github.com/alekzonder/tariboy/internal/core/ailimits"
	"github.com/alekzonder/tariboy/internal/core/aiproxy"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/audit"
	"github.com/alekzonder/tariboy/internal/core/commands"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/events"
	"github.com/alekzonder/tariboy/internal/core/groups"
	"github.com/alekzonder/tariboy/internal/core/harness"
	"github.com/alekzonder/tariboy/internal/core/image"
	"github.com/alekzonder/tariboy/internal/core/imageartifact"
	"github.com/alekzonder/tariboy/internal/core/imageprovenance"
	"github.com/alekzonder/tariboy/internal/core/logrotate"
	"github.com/alekzonder/tariboy/internal/core/loop"
	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/mail/storedir"
	"github.com/alekzonder/tariboy/internal/core/maintenance"
	"github.com/alekzonder/tariboy/internal/core/modevents"
	"github.com/alekzonder/tariboy/internal/core/onboarding"
	"github.com/alekzonder/tariboy/internal/core/operations"
	"github.com/alekzonder/tariboy/internal/core/paths"
	"github.com/alekzonder/tariboy/internal/core/plugins"
	"github.com/alekzonder/tariboy/internal/core/pricingcatalog"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/core/retention"
	"github.com/alekzonder/tariboy/internal/core/schedule"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/storesource"
	"github.com/alekzonder/tariboy/internal/core/supportbundle"
	"github.com/alekzonder/tariboy/internal/core/telemetry"
	"github.com/alekzonder/tariboy/internal/core/userpath"
	"github.com/alekzonder/tariboy/internal/schedulerproto"
	"github.com/alekzonder/tariboy/internal/taskproto"
	"github.com/alekzonder/tariboy/internal/tidy"
	"github.com/alekzonder/tariboy/internal/version"
	"github.com/alekzonder/tariboy/libs/imagekit"

	"go.opentelemetry.io/otel"
)

// process is what setupProcess establishes: the logger, the resolved layout,
// the parsed listen spec and the directory of the daemon executable ("" when
// it cannot be resolved).
type process struct {
	log    *slog.Logger
	paths  paths.Paths
	listen api.Listen
	exeDir string
	// modulesOff is the modules-off mode (--modules=off or
	// TARIBOY_MODULES=off): no managed process starts.
	modulesOff   bool
	pluginRunner plugins.Runner
	addressAfter func(time.Duration) <-chan time.Time
}

func processPaths(o Options) (paths.Paths, error) {
	p := paths.New(o.BaseDir)
	var err error
	if o.BaseDir == "" {
		p, err = paths.Resolve(os.Getenv)
		if err != nil {
			return paths.Paths{}, err
		}
	}
	if o.runtimeDir != "" {
		p.Runtime = o.runtimeDir
	}

	// The child starts in its own workdir. Anchor both roots here before
	// deriving the installed executable, workdir and both socket paths.
	p.Base, err = absoluteTaskRoot(p.Base)
	if err != nil {
		return paths.Paths{}, fmt.Errorf("resolve task data directory: %w", err)
	}
	p.Runtime, err = absoluteTaskRoot(p.RuntimeDir())
	if err != nil {
		return paths.Paths{}, fmt.Errorf("resolve task runtime directory: %w", err)
	}
	return p, nil
}

// setupProcess prepares the process: logger, PATH, base layout, the
// single-instance guard and pidfile, and the listen spec. Every change to the
// process environment happens here, before any goroutine starts.
func setupProcess(ctx context.Context, o Options, stack *shutdownStack) (*process, error) {
	lvl := slog.LevelInfo
	switch o.LogLevel {
	case "debug":
		lvl = slog.LevelDebug
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: lvl}))
	slog.SetDefault(log)                    // packages without their own logger (tidy, safefs, groups) log to the daemon sink
	slog.SetLogLoggerLevel(slog.LevelError) // stdlib log lines (net/http ErrorLog) stay visible at warn and error levels
	resolveUserPath := o.UserPathResolver
	if resolveUserPath == nil {
		resolveUserPath = userpath.Resolve
	}
	applyUserPath(ctx, log, resolveUserPath)
	if home, err := os.UserHomeDir(); err == nil {
		ensureLocalBin(home)
	}

	p, err := processPaths(o)
	if err != nil {
		return nil, err
	}
	if err := p.EnsureBase(); err != nil {
		return nil, fmt.Errorf("ensure base dir: %w", err)
	}
	// Fail loudly at startup if the layout would produce an unbindable socket,
	// instead of surfacing an opaque EINVAL later. Sockets live in the short
	// home-rooted runtime dir, so this only trips on a pathological HOME.
	if err := paths.BindableSocketPath(p.Socket()); err != nil {
		return nil, fmt.Errorf("daemon socket: %w", err)
	}

	// Single-instance guard (approach A): if a live daemon already answers on the
	// socket, refuse to start rather than stomping its socket file. The probe->bind
	// window is microseconds and both racers would be our own daemon. Only for the
	// unix listener; the pidfile (written after the guard passes, removed on clean
	// exit) is read by `daemon stop`/`status`, not used as the guard.
	if strings.HasPrefix(o.Listen, "unix") {
		if c, derr := net.DialTimeout("unix", p.Socket(), 200*time.Millisecond); derr == nil {
			c.Close()
			return nil, fmt.Errorf("tariboyd already running (socket %s is live)", p.Socket())
		}
		if werr := os.WriteFile(p.PidFile(), []byte(fmt.Sprintf("%d\n", os.Getpid())), 0o600); werr != nil {
			return nil, fmt.Errorf("write pidfile: %w", werr)
		}
		stack.push("pidfile", func() { os.Remove(p.PidFile()) })
	}
	// A restart's handoff ends here: this daemon adopts the runs, and its own
	// plain stop must interrupt them.
	if err := os.Remove(p.HandoffMarker()); err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("remove handoff marker: %w", err)
	}

	listen, err := api.ParseListen(o.Listen, o.AuthTokenFile)
	if err != nil {
		return nil, err
	}
	modulesOff, err := resolveModulesOff(o.Modules, os.Getenv("TARIBOY_MODULES"))
	if err != nil {
		return nil, err
	}
	if o.HTTPAddr != "" {
		host, _, err := net.SplitHostPort(o.HTTPAddr)
		if err != nil {
			return nil, fmt.Errorf("bad --http-addr %q: %w", o.HTTPAddr, err)
		}
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return nil, fmt.Errorf("--http-addr %q must be a loopback address (localhost-only listener)", o.HTTPAddr)
		}
	}

	exeDir := daemonExeDir(o, log)
	binDir, err := prepareRuntimeBin(exeDir, p.RuntimeDir())
	if err != nil {
		return nil, fmt.Errorf("prepare runtime commands: %w", err)
	}
	if err := os.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH")); err != nil {
		return nil, err
	}
	return &process{
		log: log, paths: p, listen: listen, exeDir: exeDir, modulesOff: modulesOff,
		pluginRunner: o.pluginRunner, addressAfter: o.addressAfter,
	}, nil
}

// daemonExeDir is the directory of the daemon executable, where it finds
// tariboy-shim, the agent command payloads and the bundled modules, or "" when
// it cannot be resolved. A test sets Options.exeDir to point the daemon at
// real binaries.
func daemonExeDir(o Options, log *slog.Logger) string {
	if o.exeDir != "" {
		return o.exeDir
	}
	exe, err := os.Executable()
	if err != nil {
		log.Warn("resolve daemon executable", "err", err)
		return ""
	}
	return resolvedExeDir(exe, log)
}

// resolvedExeDir is the directory of the real file behind exe. The managed
// link ~/.local/bin/tariboyd points into a release directory, and the bundled
// modules sit beside the real executable there, not beside the link. Linux
// reports the real path already; macOS may report the link.
func resolvedExeDir(exe string, log *slog.Logger) string {
	real, err := filepath.EvalSymlinks(exe)
	if err != nil {
		log.Debug("resolve daemon executable symlinks", "exe", exe, "err", err)
		real = exe
	}
	return filepath.Dir(real)
}

// coreParts are the store and what every later phase shares through it.
type coreParts struct {
	st                *store.Store
	metrics           *telemetry.Metrics
	agents            *agent.Store
	removals          *store.AgentReferences
	groups            *groups.Store
	mail              *mail.Mail
	hub               *events.Hub
	audit             *audit.Registry
	rec               Recorder
	customerLogin     string
	customerPrincipal string
	// limits are the AI spending limits modules register; the module API
	// writes them and the AI proxy checks them on the same instance.
	limits *ailimits.Store
	// events is the module event log: the module API reads it, the AI proxy
	// and the agent store write to it and wake its readers.
	events *modevents.Log
}

// openStore opens the store, telemetry, the mailbox and the AI limits.
func openStore(ctx context.Context, proc *process, stack *shutdownStack) (*coreParts, error) {
	log, p := proc.log, proc.paths
	st, err := store.Open(p.DB())
	if err != nil {
		return nil, fmt.Errorf("open store: %w", err)
	}
	stack.push("store", func() { st.Close() })

	// Observability (spec §14): OTLP export is off unless an endpoint is set via
	// OTEL_EXPORTER_OTLP_ENDPOINT or the otlp_endpoint daemon-config key. Off ->
	// no-op providers, zero overhead. Read once at start (next-start pickup); the
	// env var wins, the store config key is the fallback. log is guaranteed
	// non-nil above, which telemetry.Setup relies on (it may log.Warn on flush).
	otlpEndpoint := os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")
	if otlpEndpoint == "" {
		if v, ok, cerr := st.ConfigGet("otlp_endpoint"); cerr == nil && ok {
			otlpEndpoint = v
		}
	}
	tel, err := telemetry.Setup(ctx, telemetry.Config{Endpoint: otlpEndpoint, ServiceName: "tariboy"}, log)
	if err != nil {
		return nil, fmt.Errorf("telemetry setup: %w", err)
	}
	// Force-flush buffered spans/metrics after the span/metric producers
	// (manager, plugin host, proxy) have stopped. OTLP off -> a cheap no-op.
	stack.push("telemetry", func() {
		// ctx is already canceled when the stack runs.
		fctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		tidy.Log(log, "telemetry shutdown failed", tel.Shutdown(fctx))
	})
	metrics, err := telemetry.NewMetrics(otel.Meter("tariboy"))
	if err != nil {
		return nil, fmt.Errorf("telemetry metrics: %w", err)
	}

	as := agent.NewStore(st)
	gs := groups.NewStore(st, time.Now)
	configured, err := resolveCustomerLogin(st)
	if err != nil {
		return nil, fmt.Errorf("resolve customer login: %w", err)
	}
	customerLogin, principal := operatorLogin(configured)
	hub := events.NewHub()
	// Per-agent audit log (audit.jsonl). One shared *audit.Log per agent backs
	// the Recorder, the loop engine's lifecycle sink, and the runner's log tailer.
	auditReg := audit.NewRegistry(
		func(a string) string { return agentdir.New(p.AgentsDir(), a).AuditLog() },
		time.Now,
	)
	rec := Recorder{log: log, store: st, audit: auditReg, hub: hub}
	mailbox := mail.New(st, time.Now, storedir.New(st, customerLogin))
	mailbox.SetAuditHook(rec.Record)

	return &coreParts{
		st: st, metrics: metrics, agents: as, groups: gs, mail: mailbox, hub: hub, audit: auditReg,
		rec: rec, customerLogin: customerLogin, customerPrincipal: principal,
		limits: ailimits.New(st), events: modevents.New(st), removals: store.NewAgentReferences(st),
	}, nil
}

type taskParts struct {
	launch *plugins.TasksLaunch
	images *image.Store
}

// Keep the operator's symlink spelling in persisted run and log paths.
func absoluteTaskRoot(dir string) (string, error) {
	if dir == "" {
		return "", errors.New("empty directory")
	}
	return filepath.Abs(dir)
}

// buildTasks initializes the core image store and prepares the host's
// expected Tasks declaration. Discovery is deferred until provider selection.
func buildTasks(proc *process, c *coreParts) (*taskParts, error) {
	log, p := proc.log, proc.paths
	base, err := absoluteTaskRoot(p.Base)
	if err != nil {
		return nil, fmt.Errorf("resolve task data directory: %w", err)
	}
	workflows, err := absoluteTaskRoot(p.WorkflowsDir())
	if err != nil {
		return nil, fmt.Errorf("resolve workflow image directory: %w", err)
	}
	imgStore := &image.Store{Dir: p.ImagesDir()}
	if err := imgStore.WithStoreLock(imgStore.Migrate); err != nil {
		return nil, fmt.Errorf("migrate image store: %w", err)
	}
	if err := imagekit.MigrateImages(imgStore.Dir, os.Getenv); err != nil {
		log.Warn("migrate tbox images", "err", err)
	}
	if err := image.EnsureBare(imgStore, time.Now); err != nil {
		log.Error("seed bare image", "err", err)
	}
	m, err := plugins.TasksManifest(version.Version)
	if err != nil {
		return nil, err
	}
	return &taskParts{images: imgStore, launch: &plugins.TasksLaunch{
		Source:        proc.sibling(m),
		CustomerLogin: c.customerLogin, BaseDir: base, WorkflowsDir: workflows,
	}}, nil
}

func (proc *process) sibling(m plugins.Manifest) plugins.BundledModule {
	var executable string
	if proc.exeDir != "" {
		executable = filepath.Join(proc.exeDir, m.Exec)
	}
	return plugins.BundledModule{Executable: executable, Manifest: m}
}

func prepareAssessments(ctx context.Context, proc *process, host *plugins.Host, coreSocket string) error {
	m, err := plugins.AssessmentsManifest(version.Version)
	if err != nil {
		return err
	}
	return host.PrepareAssessments(ctx, proc.sibling(m), coreSocket)
}

func prepareStores(ctx context.Context, proc *process, host *plugins.Host, coreSocket string, setup *onboarding.Host) error {
	m, err := plugins.StoresManifest(version.Version)
	if err != nil {
		return err
	}
	expected, err := host.PrepareStores(ctx, proc.sibling(m), coreSocket)
	if err != nil {
		return err
	}
	if expected {
		// Only the background worker waits. Ready does not depend on Stores.
		setup.CatalogStartupWait = 10 * time.Second
	}
	return nil
}

func prepareCompose(ctx context.Context, proc *process, host *plugins.Host, coreSocket string) error {
	m, err := plugins.ComposeManifest(version.Version)
	if err != nil {
		return err
	}
	return host.PrepareCompose(ctx, proc.sibling(m), coreSocket)
}

//go:embed scheduler-manifest.json
var schedulerManifest []byte

//go:embed groups-manifest.json
var groupsManifest []byte

func prepareServices(ctx context.Context, proc *process, host *plugins.Host, coreSocket string) error {
	for _, data := range [][]byte{schedulerManifest, groupsManifest} {
		m, err := plugins.ParseManifest(data)
		if err != nil {
			return err
		}
		m.Version = version.Version
		m.Requires.Core = ">=" + version.Version
		if m.Name == "scheduler" {
			err = host.PrepareScheduler(ctx, proc.sibling(m), coreSocket)
		} else {
			err = host.PrepareGroups(ctx, proc.sibling(m), coreSocket)
		}
		if err != nil {
			return fmt.Errorf("prepare %s provider: %w", m.Name, err)
		}
	}
	return nil
}

// proxyParts are the AI proxy and its pricing, usage and budget machinery.
type proxyParts struct {
	proxy    *aiproxy.Proxy
	tokens   *aiproxy.TokenRegistry
	catalog  *pricingcatalog.Catalog
	aiStore  *aiproxy.Store
	ingester *aiproxy.Ingester
	budget   *aiproxy.BudgetCache
	// limitEvents writes the ai.limit.exhausted events of the refusals.
	limitEvents *aiproxy.LimitEvents
}

// buildProxy loads pricing and the router and builds the AI proxy (spec §9).
// It binds no listener; listenProxy does.
//
// Pricing and the router are read once here from the "proxy" daemon-config
// key and env. A runtime `daemon config set proxy '<json>'` is therefore
// picked up on the next daemon start, not hot-reloaded.
func buildProxy(ctx context.Context, o Options, proc *process, c *coreParts) (*proxyParts, error) {
	log, p, st := proc.log, proc.paths, c.st
	if err := aiproxy.SeedDefaults(st); err != nil {
		return nil, fmt.Errorf("seed pricing: %w", err)
	}
	pricing, err := aiproxy.LoadPricing(st, aiproxy.DefaultPricing())
	if err != nil {
		return nil, fmt.Errorf("load pricing: %w", err)
	}
	pricingCatalog := pricingcatalog.New(pricingcatalog.Config{
		HTTPClient: o.PricingHTTPClient,
		Clock:      o.PricingClock,
		After:      o.PricingAfter,
		SourceURL:  o.PricingSourceURL,
		CachePath:  p.PricingCatalogFile(),
		Store:      st,
		Pricing:    pricing,
		Diagnostic: func(d pricingcatalog.Diagnostic) {
			fields := safePricingFields(d)
			log.LogAttrs(ctx, levelForPricing(d.Kind), d.Kind, safePricingAttrs(fields)...)
			payload, _ := json.Marshal(fields)
			c.rec.Record("", d.Kind, string(payload))
		},
	})
	// Cache reads are local and strictly size-bounded. A rejected cache is
	// diagnostic-only: fallback/manual pricing and proxy startup remain live.
	_ = pricingCatalog.LoadCache(ctx) // LoadCache reports its own bounded diagnostic
	router, err := aiproxy.LoadRouter(st, os.Getenv)
	if err != nil {
		return nil, fmt.Errorf("load router: %w", err)
	}
	aiStore := aiproxy.NewStore(st, time.Now)
	ingester := aiproxy.NewIngester(aiStore, log)
	budgetCache := aiproxy.NewBudgetCache(aiStore, time.Now)
	tidy.Log(log, "budget cache initial refresh failed", budgetCache.Refresh())
	if o.wireHook != nil {
		o.wireHook(ingester, aiStore)
	}

	proxyTokens, err := aiproxy.OpenTokenRegistry(p.ProxyHandoffFile(), nil)
	if err != nil {
		return nil, err
	}
	cfg := aiproxy.Config{
		Tokens: proxyTokens, Pricing: pricing, Store: aiStore, Router: router,
		AgentsDir: p.AgentsDir(), Clock: time.Now, Log: log,
		Ingest:        ingester.Enqueue,
		Activity:      c.agents.RecordAIRequest,
		GroupSnapshot: aiStore.CurrentGroup,
		Budget:        budgetCache,
		Emit: func(agent string, data map[string]any) {
			c.hub.Emit(events.Event{Agent: agent, Type: "proxy",
				Time: store.FormatTime(time.Now()), Data: data})
			// Record per-request token/cost/latency metrics. The emit closure is
			// called in-process with native Go types (emitProxyEvent), so int/
			// float64/string assertions hold; a mismatch yields a zero reading,
			// never a panic.
			in, _ := data["input_tokens"].(int)
			out, _ := data["output_tokens"].(int)
			cost, _ := data["cost_usd"].(float64)
			lat, _ := data["latency_ms"].(int)
			status, _ := data["status"].(string)
			c.metrics.RecordProxyRequest(ctx, status, float64(lat), in, out, cost)
		},
		Warn: func(agent string, d aiproxy.Decision) {
			if _, err := c.mail.Send(mail.Letter{From: "system:proxy", To: "agent:" + agent, Kind: "budget.warn",
				Subject: "AI budget warning",
				Body:    "AI budget warning: spend exceeded limit",
				Data:    map[string]any{"scope": d.Scope, "limit_usd": d.LimitUSD, "spent_usd": d.SpentUSD}}); err != nil {
				log.Warn("send budget warning", "agent", agent, "err", err)
			}
			c.rec.Record(agent, "budget_warn", fmt.Sprintf(`{"scope":%q,"spent_usd":%g}`, d.Scope, d.SpentUSD))
		},
		Audit: c.rec.Record,
		// The limits modules register (the task budgets of Tasks) refuse a
		// request of a spent limit; each refusal becomes an event the module
		// follows (the tasks module pauses or blocks the task).
		Limits: c.limits,
	}
	limitEvents := aiproxy.NewLimitEvents(aiproxy.LimitEventsConfig{
		DB: st.DB, Notify: c.events.Notify, Window: o.limitEventWindow, Log: log,
	})
	cfg.LimitExhausted = limitEvents.Exhausted
	proxy := aiproxy.New(cfg)
	return &proxyParts{
		proxy: proxy, tokens: proxyTokens, catalog: pricingCatalog,
		aiStore: aiStore, ingester: ingester, budget: budgetCache, limitEvents: limitEvents,
	}, nil
}

// listenProxy binds the AI proxy before the manager starts, so an iteration
// the manager resumes already has a proxy address. serve starts serving it.
func listenProxy(proc *process, c *coreParts, px *proxyParts, stack *shutdownStack) error {
	addr, err := listenProxyWithHandoff(c.agents, px.proxy, px.tokens)
	if err != nil {
		return fmt.Errorf("proxy listen: %w", err)
	}
	// Releases the listener if startup fails before serve takes it over.
	stack.push("ai-proxy-listener", func() { _ = px.proxy.CloseListener() })
	proc.log.Info("ai proxy listening", "addr", addr)
	return nil
}

// recordCursorUsage records the usage a Cursor iteration reported, which
// bypasses the proxy, as if the proxy had seen the request.
func recordCursorUsage(ctx context.Context, proc *process, c *coreParts, px *proxyParts) func(string, string, string, string, string, loop.CursorResultUsage) {
	return func(agentName, iteration, imageName, imageTag, imageDigest string, usage loop.CursorResultUsage) {
		groupID, groupName, _ := px.aiStore.CurrentGroup(agentName)
		row := aiproxy.AIRequest{
			ID: aiproxy.NewRequestID(nil), TS: store.FormatTime(time.Now()),
			Agent: agentName, Iteration: iteration,
			ImageName: imageName, ImageTag: imageTag, ImageDigest: imageDigest,
			Provider: "cursor", Model: usage.Model,
			InputTokens: usage.InputTokens, OutputTokens: usage.OutputTokens,
			CacheReadTokens: usage.CacheReadTokens, CacheWriteTokens: usage.CacheWriteTokens,
			LatencyMs: usage.DurationMs, Status: "ok",
			GroupID: groupID, GroupName: groupName,
		}
		if err := aiproxy.RecordUsage(proc.paths.AgentsDir(), row, px.ingester.Enqueue); err != nil {
			proc.log.Warn("append proxy transcript", "agent", agentName, "iteration", iteration, "err", err)
		}
		c.hub.Emit(events.Event{Agent: agentName, Type: "proxy",
			Time: store.FormatTime(time.Now()), Data: map[string]any{
				"request_id": row.ID, "iteration_id": row.Iteration,
				"model": row.Model, "provider": row.Provider,
				"input_tokens": row.InputTokens, "output_tokens": row.OutputTokens,
				"cache_write_tokens": row.CacheWriteTokens, "cache_read_tokens": row.CacheReadTokens,
				"cost_usd": row.CostUSD, "latency_ms": row.LatencyMs, "status": row.Status,
			}})
		c.metrics.RecordProxyRequest(ctx, row.Status, float64(row.LatencyMs), row.InputTokens, row.OutputTokens, row.CostUSD)
	}
}

// pluginParts are the external plugin host (spec §7) and its API, the
// agent programs of serving modules, and the module gateway, module API and
// event log (modules, set by buildManager before any module starts).
type pluginParts struct {
	store   *plugins.Store
	host    *plugins.Host
	api     http.Handler
	tokens  *plugins.TokenRegistry
	bins    *agentBins
	modules *moduleParts
}

// buildPlugins builds the plugin host and API and connects them to mail. One
// TokenRegistry is shared between the host (which mints per-plugin tokens),
// the plugin API and the module API (which resolve them).
func buildPlugins(proc *process, c *coreParts) *pluginParts {
	log, p := proc.log, proc.paths
	pl := &pluginParts{
		tokens: plugins.NewTokenRegistry(nil),
		store:  plugins.NewStore(c.st, time.Now),
		bins:   newAgentBins(p, log),
	}
	pl.host = plugins.NewHost(plugins.HostConfig{
		Store: pl.store, Mail: c.mail, Tokens: pl.tokens, Runner: proc.pluginRunner,
		PluginsDir: p.PluginsDir(), DaemonSocket: p.Socket(),
		// Supervised and embedded module sockets live in the runtime directory, the
		// socket directory: the base directory may be too long for one.
		EmbeddedSocketDir: filepath.Join(p.RuntimeDir(), "modules"),
		Clock:             time.Now, After: time.After, Log: log, ModulesOff: proc.modulesOff,
		StopReason:     moduleStopReason(p),
		OnModuleState:  pl.moduleState,
		LinkAgentBin:   pl.bins.link,
		UnlinkAgentBin: pl.bins.unlink,
		// The letters to module addresses are delivered from mail; a removed
		// module's data in the core goes: its addresses (what it had not
		// received is dead) and its AI limits.
		AddressMail:     c.mail,
		AddressAfter:    proc.addressAfter,
		OnModuleRemoved: func(name string) error { return removeModuleData(moduleOwnedDataOf(c, log), name) },
	})
	pl.api = plugins.NewAPI(pl.tokens, c.mail, log, func(plugin, action, detail string) {
		c.rec.Record("", "plugin_"+action, fmt.Sprintf(`{"plugin":%q,"detail":%q}`, plugin, detail))
	}, pl.host.MailKindOwner)
	// A letter to plugin:<name> wakes that plugin's inbox drainer.
	c.mail.SetPluginWakeHook(pl.host.WakePlugins)
	c.mail.SetKindRules(pl.host)
	return pl
}

// managerParts are the loop manager, the stores it drives, and the registry
// context the API and the Store auto-builder dispatch commands through.
type managerParts struct {
	setup     *onboarding.Host
	manager   *loop.Manager
	schedules *schedule.Store
	maint     *maintenance.Service
	reg       *dispatch.Registry
	cctx      *dispatch.Ctx
	// srv is the API server; serve binds its listeners.
	srv *api.Server
}

// buildManager builds the loop manager and wires the mail hooks that need it.
func buildManager(ctx context.Context, o Options, proc *process, c *coreParts, tk *taskParts, px *proxyParts, pl *pluginParts) *managerParts {
	log, p, st := proc.log, proc.paths, c.st
	schedStore := schedule.NewStore(st, time.Now)
	groupProv := groups.NewProvisioner(groups.ProvisionerConfig{
		Groups:    c.groups,
		Agents:    c.agents,
		GroupsDir: filepath.Join(p.Base, "groups"),
		Clock:     time.Now,
	})
	c.mail.SetDeadlines(schedule.Deadlines{Store: schedStore})
	// The registry is built first: the module gateway registers module
	// commands in it, and the manager serves module agent routes through the
	// gateway. The gateway asks the API server, built last, for its routes.
	reg := commands.BuildRegistry()
	serverRoutes := &lateRouteTaken{}
	pl.modules = buildModules(proc, c, pl, reg, func() string { return c.customerPrincipal }, serverRoutes.taken)

	// Retention (spec §12): the nightly maintenance run archives and prunes
	// every agent's iterations per its policy after the database backup.
	retPolicies := retention.NewStore(st)
	retPruner := retention.NewPruner(st, c.agents, retPolicies, p.AgentsDir(), time.Now, log)
	// Nightly database backup, then iteration pruning, cleanup and
	// compaction. A worker; drained before the store closes.
	maint := maintenance.New(st, filepath.Join(p.Base, "backups", "db"), time.Now, log)
	// Module data hooks: agent backup and restore, the removal report (the
	// registry context below) and nightly snapshots and cleanup.
	modData := newModuleData(pl.host)
	maint.Modules = modData
	maint.Nightly = modData.Nightly
	// Image and workflow builds run as operations on the daemon's context. A
	// build of a previous daemon process no longer runs.
	operationStore := &operations.Store{DB: st.DB, Dir: filepath.Join(p.Base, "operations")}
	if n, err := operationStore.MarkInterrupted(); err != nil {
		log.Error("mark interrupted operations", "err", err)
	} else if n > 0 {
		log.Warn("operations interrupted by the previous daemon stop", "count", n)
	}
	maint.OperationsDir = operationStore.Dir
	operationRunner := operations.NewRunner(context.Background(), operationStore, c.hub.Emit, log)
	maint.PruneIterations = func() (int64, error) {
		reps, err := retPruner.PruneAll(false)
		var n int64
		for _, r := range reps {
			n += int64(len(r.Pruned))
		}
		return n, err
	}

	// Gzip the AI-proxy transcript at iteration close (spec §9/§12). loop stays
	// free of an aiproxy import (see loop.ProxyBinder), so this is wired here.
	// GzipTranscript is a clean no-op when the plain transcript is missing.
	onIterationClose := func(agent, iterationID string) {
		if err := aiproxy.GzipTranscript(p.AgentsDir(), agent, iterationID); err != nil {
			log.Warn("gzip proxy transcript", "agent", agent, "iteration", iterationID, "err", err)
		}
	}
	manager := loop.NewManager(loop.ManagerConfig{
		AgentsDir: p.AgentsDir(), RuntimeDir: p.RuntimeDir(),
		ShimBin:  firstNonEmpty(os.Getenv("TARIBOY_SHIM_BIN"), filepath.Join(firstNonEmpty(proc.exeDir, "."), "tariboy-shim")),
		ImgStore: tk.images, Store: c.agents, Log: log, Clock: time.Now, Mail: c.mail,
		Deadlines: schedStore, Schedules: schedulerproto.Services{Call: pl.modules.gateway.CallService}, Emit: c.hub.Emit, Proxy: px.proxy,
		ModuleRoutes:  pl.modules.gateway.ServeAgent,
		GroupServices: groups.NewClient(pl.modules.gateway.CallService),
		CodexApproval: func() string {
			v, _, err := st.ConfigGet(harness.CodexApprovalConfigKey)
			if err != nil {
				log.Warn("read codex approval mode", "err", err)
			}
			return v
		},
		RecordCursorUsage: recordCursorUsage(ctx, proc, c, px),
		ExternalPlugins:   plugins.ResolveEnabledInstalledMetadata(p.PluginsDir(), pl.store),
		Spawner:           o.Spawner,
		OnIterationClose:  onIterationClose,
		PrepareIteration:  observedPrepare(pl.host.PrepareIteration, o.beforePrepare, o.onPrepare),
		TidyMail:          pl.host.TidyMail,
		RemoveCheck:       pl.host.CheckGuardedAgentRemoval,
		References:        c.removals,
		PromptHint:        c.mail.PromptHint,
		AuditFor:          func(a string) loop.Recorder { return c.audit.For(a) },
		Metrics:           c.metrics,
		// UsageLookup adapts aiStore.IterationUsage (which returns an error) into
		// the error-less accessor the loop expects: swallow the error and return
		// zeros so a lookup failure never propagates into an iteration.
		UsageLookup: func(iter string) (int, int, float64) {
			in, out, cost, _ := px.aiStore.IterationUsage(iter)
			return in, out, cost
		},
		UsageFlush: func() {
			if err := px.ingester.Flush(); err != nil {
				log.Error("flush terminal iteration usage", "err", err)
			}
		},
	})
	artifacts := &imageartifact.Service{
		Images:          tk.images,
		Provenance:      imageprovenance.Store{DB: st.DB},
		ExternalPlugins: plugins.ResolveInstalled(p.PluginsDir()),
	}
	// Register the observable gauges exactly once (spec §14): open letters to
	// agents, healthy plugins, active agent loops. No-op instruments when OTel
	// is off.
	_ = c.metrics.RegisterGauges(telemetry.GaugeSource{ // gauges are optional telemetry; registration failure must not stop the daemon
		QueueDepth: func(context.Context) int64 {
			n, _ := c.mail.OpenAgentTotal()
			return int64(n)
		},
		PluginsHealthy: func(context.Context) int64 {
			list, _ := pl.host.List()
			var n int64
			for _, plugin := range list {
				if s, _ := plugin["state"].(string); s == "running" {
					n++
				}
			}
			return n
		},
		ActiveAgents:  func(context.Context) int64 { return int64(manager.ActiveAgents()) },
		EventsDropped: func(context.Context) int64 { return c.hub.Dropped() },
	})

	// A letter wakes exactly the agents it was sent to, feeds the mail hint
	// socket, and a letter to a module address (a task queue is one) wakes
	// the delivery to its module.
	c.mail.SetWakeHook(func(agents []string) { manager.WakeAgents(agents, loop.WakeMessage) })
	// An instant letter reads the loop state and flags the running iteration.
	c.mail.SetInstantRuntime(manager)
	c.mail.SetEventHook(func(h mail.Hint) {
		c.hub.Emit(events.Event{Agent: mailHintAgent(h), Type: "mail", Time: h.TS,
			Data: map[string]any{"id": h.ID, "from": h.From, "to": h.To, "kind": h.Kind}})
		if mail.IsModuleAddress(h.To) {
			pl.host.WakeAddressDelivery()
		}
	})

	cctx := &dispatch.Ctx{
		Store: st, Log: log, BaseDir: p.Base, Socket: p.Socket(), HTTPAddr: o.HTTPAddr,
		Version: version.Version, StartedAt: time.Now(), Control: manager, Mail: c.mail, Plugins: pl.host,
		AgentPrograms: pl.bins.active,
		Modules:       modData,
		Groups:        groupProv,
		GroupServices: groups.NewClient(pl.modules.gateway.CallService),
		Operator:      c.customerLogin,
		Retention:     &retention.RetentionAPI{Policies: retPolicies, Pruner: retPruner},
		Maintenance:   maint,
		Schedules:     schedulerproto.Services{Call: pl.modules.gateway.CallService},
		TaskServices:  taskproto.Services{Call: pl.modules.gateway.CallService},
		// Restore shares the manager's marker through the module import.
		AgentReferences: c.removals,
		BeginRestore:    manager.BeginRestore,
		// The prompt preview asks the module of the hook for a dry run.
		PrepareIteration: pl.host.PrepareIteration,
		Operations:       operationRunner,
		StoreSources:     storesource.New(pl.host),
	}
	setup := &onboarding.Host{
		DB: st, Catalog: moduleSetupCatalog{gateway: pl.modules.gateway}, Images: tk.images,
		Source: o.onboardingSource, Off: onboardingOff(o), Log: log,
		// The starter image is built by the operator build path, so it shows in
		// Settings → Operations like `tariboy image build tariboy/basic`.
		Build: func(ctx context.Context, selector string) error {
			return callImageBuild(ctx, reg, cctx, selector, "onboarding")
		},
	}
	callbacks := &moduleCallbacks{setup: setup, manager: manager, reg: reg, cctx: cctx}
	pl.modules.api = newModuleAPI(ctx, c, pl, pl.modules, manager.ModuleRuntime, moduleEnvironment(manager, p.Base),
		manager, operationRunner, artifacts, callbacks, log)
	srv := api.NewServer(reg, cctx)
	serverRoutes.set(srv)
	return &managerParts{
		manager: manager, schedules: schedStore,
		maint: maint, reg: reg, cctx: cctx, srv: srv, setup: setup,
	}
}

// onboardingOff reports whether the first-run routine is off: the option wins,
// then $TARIBOY_ONBOARDING.
func onboardingOff(o Options) bool {
	if o.Onboarding != "" {
		return o.Onboarding == "off"
	}
	return os.Getenv("TARIBOY_ONBOARDING") == "off"
}

// callImageBuild runs image.build for a Store selector and waits for it.
func callImageBuild(ctx context.Context, reg *dispatch.Registry, cctx *dispatch.Ctx, selector, initiator string) error {
	command, ok := reg.Get("image.build")
	if !ok {
		return errors.New("image.build command is unavailable")
	}
	_, err := registry.Call(cctx, ctx, command, map[string]any{"source": selector, "wait": true, "initiator": initiator})
	return err
}

// startRuntime reattaches the agent loops and starts the enabled plugins.
func startRuntime(ctx context.Context, proc *process, mg *managerParts, pl *pluginParts, stack *shutdownStack) {
	log := proc.log
	if err := mg.manager.StartAll(ctx); err != nil {
		log.Error("reattach failed", "err", err)
	}
	// Supervised providers serve accepted tool calls until the manager
	// drains its sockets. Other supervisors still follow parent cancellation.
	stack.push("plugins", pl.host.StopAll)
	stack.push("manager", mg.manager.Shutdown)

	if proc.modulesOff {
		log.Info("modules are off: no plugin or module starts")
	} else {
		// The bundled plugins are installed before the rest start: an unchanged
		// one is left as it is, and a changed one (an update) starts as its new
		// version, so StartAll never starts the version it replaces.
		if err := pl.host.Prepare(ctx); err != nil {
			log.Error("plugin host prepare", "err", err)
		}
		ensureBundled(ctx, proc, pl.host)
		if err := pl.host.StartAll(ctx); err != nil {
			log.Error("plugin host start", "err", err)
		}
	}
}

// resolveModulesOff reads the modules mode: the option wins over the
// environment value. "off" turns modules off, empty leaves them on, and any
// other value is an error.
func resolveModulesOff(option, env string) (bool, error) {
	value, source := option, "--modules"
	if value == "" {
		value, source = env, "TARIBOY_MODULES"
	}
	switch value {
	case "":
		return false, nil
	case "off":
		return true, nil
	}
	return false, fmt.Errorf(`%s must be "off" or unset, got %q`, source, value)
}

// ensureBundled installs the plugins shipped beside the daemon executable:
// the Telegram plugin from its in-code manifest and every tariboy-module-*
// executable discovery finds. A module that fails is logged and skipped.
func ensureBundled(ctx context.Context, proc *process, host *plugins.Host) {
	if proc.exeDir == "" {
		return
	}
	var sources []plugins.BundledModule
	// Only the pinned declarations may supply the supervised providers.
	const prefix = plugins.BundledModulePrefix
	for _, src := range plugins.DiscoverBundled(ctx, proc.exeDir, proc.log,
		prefix+"tasks", prefix+"assessments", prefix+"stores",
		prefix+"compose", prefix+"scheduler", prefix+"groups", prefix+"telegram") {
		switch src.Manifest.Name {
		case "tasks", "assessments", "stores", "compose", "scheduler", "groups", "telegram":
			continue
		default:
			sources = append(sources, src)
		}
	}
	for _, src := range sources {
		host.RegisterBundled(src.Executable, src.Manifest)
	}
	installBundled(host, sources, proc.log)
}

// installBundled installs every bundled source. A source that fails only
// because a module it requires is not installed yet is retried after the
// others, pass after pass, until a pass installs nothing more; so one bundled
// module may require another whatever the directory order.
func installBundled(host *plugins.Host, sources []plugins.BundledModule, log *slog.Logger) {
	pending := sources
	for len(pending) > 0 {
		var waiting []plugins.BundledModule
		failed := map[string]error{}
		for _, src := range pending {
			_, err := host.EnsureBundled(src.Executable, src.Manifest)
			var ue api.UserError
			if errors.As(err, &ue) && ue.Code == "requires_unmet" {
				waiting = append(waiting, src)
				failed[src.Manifest.Name] = err
				continue
			}
			if err != nil {
				log.Error("install bundled plugin", "plugin", src.Manifest.Name, "err", err)
			}
		}
		if len(waiting) == len(pending) {
			for _, src := range waiting {
				log.Error("install bundled plugin", "plugin", src.Manifest.Name, "err", failed[src.Manifest.Name])
			}
			return
		}
		pending = waiting
	}
}

// startWorkers starts the background workers on a context derived from ctx.
// Every worker touches the store, so the "workers" step cancels them and waits
// for their final flush (the ingester's last batch, an in-flight maintenance
// run or build) before the store closes (spec §13).
func startWorkers(ctx context.Context, o Options, proc *process, c *coreParts, px *proxyParts, mg *managerParts, stack *shutdownStack) {
	log := proc.log
	gctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	// Running builds record their interrupted status before the store closes.
	stack.push("operations", mg.cctx.Operations.Shutdown)
	stack.push("workers", func() {
		cancel()
		wg.Wait()
	})
	scheduler := schedule.NewScheduler(mg.schedules, c.mail, log, time.Now, time.After)
	wg.Go(func() {
		if o.schedulerRun != nil {
			o.schedulerRun(gctx, scheduler)
			return
		}
		scheduler.Run(gctx)
	})
	wg.Go(func() { px.catalog.Run(gctx) })
	wg.Go(func() { px.ingester.Run(gctx) })
	wg.Go(func() {
		tick := time.NewTicker(15 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-gctx.Done():
				return
			case <-tick.C:
				if err := px.budget.Refresh(); err != nil {
					log.Warn("budget cache refresh", "err", err)
				}
			}
		}
	})
	wg.Go(func() { mg.maint.Loop(gctx, time.After) })
}

// taskRegistrationsWait bounds how long serve holds the AI proxy and the
// ready report for the start-up sync of the tasks module: the notification
// worker registers the task queues as mail addresses and then the task
// budgets as AI limits through the module API.
const taskRegistrationsWait = 10 * time.Second

// waitTaskRegistrations waits until synced is closed, ctx ends, wait passes
// or a listener fails. A timeout is logged and a listener error returned.
func waitTaskRegistrations(ctx context.Context, synced <-chan struct{}, errc <-chan error, wait time.Duration, log *slog.Logger) error {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-synced:
	case <-ctx.Done():
	case err := <-errc:
		return err
	case <-timer.C:
		log.Warn("task queue addresses and budget limits not registered yet; serving the AI proxy and reporting ready",
			"waited", wait)
	}
	return nil
}

// stopAPIServers shuts the API servers down within timeout. It ends the
// module event long polls first: http.Server.Shutdown does not cancel handler
// contexts, so a 25 s poll would otherwise hold the stop for the whole
// timeout and push the module stop past the deadline of daemon stop.
func stopAPIServers(srv *api.Server, events *modevents.Log, timeout time.Duration) error {
	events.Shutdown()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return srv.Shutdown(ctx)
}

// serve binds the API listeners, then serves them and the AI proxy until ctx
// ends or a server fails. On both paths every server is shut down and its
// goroutine awaited before the workers, the manager and the store stop. Once
// the listeners serve, it waits until the task queues are registered as mail
// addresses and the task budgets as AI limits (queuesSynced); only then does
// the AI proxy serve and serve report ready, so a letter to a queue is
// accepted and a budget is a limit of the core from the first agent request
// on. A registration that has not ended within taskRegistrationsWait does
// not hold either longer.
func serve(ctx context.Context, o Options, proc *process, c *coreParts, px *proxyParts, pl *pluginParts, mg *managerParts,
	queuesSynced <-chan struct{}, errc chan error, stack *shutdownStack) error {
	log, p := proc.log, proc.paths
	var proxyServe, apiServe sync.WaitGroup
	stack.push("ai-proxy", func() {
		// ctx is already canceled when the stack runs.
		shctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		tidy.Log(log, "ai proxy shutdown failed", px.proxy.Shutdown(shctx))
		proxyServe.Wait()
	})

	accessLog, err := logrotate.Open(p.AccessLogFile(), accessLogMaxBytes, accessLogKeep)
	if err != nil {
		return fmt.Errorf("open access log: %w", err)
	}
	stack.push("access-log", func() { accessLog.Close() })
	srv := mg.srv
	var stopOnce sync.Once
	var stopErr error
	stopAPI := func() error {
		stopOnce.Do(func() {
			pl.modules.api.StopOperations()
			stopErr = stopAPIServers(srv, pl.modules.events, 10*time.Second)
			apiServe.Wait()
		})
		return stopErr
	}
	stack.push("api-servers", func() {
		if err := stopAPI(); err != nil {
			log.Warn("api server shutdown", "err", err)
		}
	})
	srv.SetEventSource(c.hub)
	srv.SetPluginAPI(pl.api)
	// The gateway serves the operator routes of active modules. The module
	// API is meant for the unix socket and checks each module's own token on
	// every call; it is mounted on every listener like every other route, so
	// the TCP listener also requires the operator token, while the web
	// listener checks only that the Host is loopback.
	srv.SetGateway(pl.modules.gateway)
	srv.SetModuleAPI(pl.modules.api)
	srv.SetAccessLog(slog.New(slog.NewJSONHandler(accessLog, nil)))
	srv.SetSupportBundleSource(supportbundle.Collector{
		Store: c.st, Control: mg.manager, BaseDir: p.Base, LogFile: p.LogFile(),
		Version: version.Version, Now: time.Now, Environ: os.Environ,
	})

	var serveAPI func() error
	if proc.listen.Network == "tcp" {
		serveAPI, err = srv.BindTCP(proc.listen.Addr, proc.listen.AuthToken)
	} else {
		sock := proc.listen.Addr
		if sock == "" {
			sock = p.Socket()
		}
		serveAPI, err = srv.BindUnix(sock)
	}
	if err != nil {
		return err
	}
	var serveWeb func() error
	if o.HTTPAddr != "" {
		if serveWeb, err = srv.BindWeb(o.HTTPAddr); err != nil {
			return fmt.Errorf("http listener bind: %w", err)
		}
	}

	c.rec.Record("", "daemon_start", fmt.Sprintf(`{"pid":%d,"version":%q}`, os.Getpid(), version.Version))
	log.Info("tariboyd starting", "version", version.Version, "base", p.Base, "listen", o.Listen)
	start := func(wg *sync.WaitGroup, name string, fn func() error, onErr func(error)) {
		if o.serveHook != nil {
			fn = o.serveHook(name, fn)
		}
		wg.Go(func() {
			if err := fn(); err != nil {
				onErr(err)
			}
		})
	}
	// Tasks may already have registered. Signal from inside the hook so a
	// failure before the bound API starts serving still aborts startup.
	apiStarted := make(chan struct{})
	start(&apiServe, "api", func() error {
		if ctx.Err() != nil {
			return nil
		}
		close(apiStarted)
		return serveAPI()
	}, func(err error) { errc <- err })
	if serveWeb != nil {
		start(&apiServe, "web", serveWeb, func(err error) { errc <- fmt.Errorf("http listener serve: %w", err) })
		log.Info("http api listening", "addr", o.HTTPAddr)
	}
	stop := func() error {
		c.rec.Record("", "daemon_stop", "{}")
		log.Info("tariboyd stopping")
		return stopAPI()
	}
	select {
	case <-apiStarted:
	case err := <-errc:
		return err
	case <-ctx.Done():
		// If both signals arrived before this select, the API started
		// and cancellation during registration still calls Ready.
		select {
		case <-apiStarted:
		default:
			return stop()
		}
	}
	if err := waitTaskRegistrations(ctx, queuesSynced, errc, taskRegistrationsWait, log); err != nil {
		return err
	}
	// A listener may have failed while registration was also ready.
	select {
	case err := <-errc:
		return err
	default:
	}
	// The proxy serves only now: its listener has been bound since
	// listenProxy, so the requests of iterations adopted after a restart wait
	// in its backlog until the task budgets are limits of the core, instead
	// of being served unchecked. A stop during the wait leaves it unserved;
	// the step ai-proxy-listener closes the listener. Per-iteration proxy
	// tokens are minted and revoked by the runner; the daemon only owns the
	// listener's lifecycle. A proxy failure is logged, as agents keep the
	// rest of the daemon.
	if ctx.Err() == nil {
		start(&proxyServe, "ai-proxy", px.proxy.Serve, func(err error) { log.Error("ai proxy serve", "err", err) })
	}
	if o.Ready != nil {
		o.Ready()
	}

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		return stop()
	}
}
