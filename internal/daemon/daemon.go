// Package daemon wires store + registry + api server into tariboyd.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/alekzonder/tariboy/internal/agent"
	"github.com/alekzonder/tariboy/internal/aiproxy"
	"github.com/alekzonder/tariboy/internal/loop"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/plugins"
	"github.com/alekzonder/tariboy/internal/pricingcatalog"
	"github.com/alekzonder/tariboy/internal/schedule"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/userpath"
)

type Options struct {
	BaseDir       string
	Listen        string // "unix" | "unix:/path" | "tcp:host:port"
	AuthTokenFile string
	LogLevel      string
	// HTTPAddr is a loopback host:port for the JSON API / WS listener (empty
	// disables it). A non-loopback address is refused at startup: this listener
	// is unauthenticated, and only localhost clients — the desktop app or an SSH
	// port-forward — are meant to reach it.
	HTTPAddr string
	// Spawner is an optional seam for launching iteration shims. nil uses the
	// real ExecSpawner; tests inject a capturing spawner to observe the env the
	// harness is started with (e.g. that it points at the AI proxy).
	Spawner loop.Spawner
	// PricingHTTPClient, PricingClock, PricingAfter, and PricingSourceURL are
	// catalog lifecycle seams. Production callers leave them unset to use the
	// fixed LiteLLM HTTPS source, real clock, and daily timer.
	PricingHTTPClient pricingcatalog.HTTPClient
	PricingClock      func() time.Time
	PricingAfter      func(time.Duration) <-chan time.Time
	PricingSourceURL  string

	// wireHook, if set, is invoked once the AI-proxy ingester and store are
	// wired, before their background goroutines start. It is a test-only seam
	// (unexported, so it cannot be set from outside package daemon) that lets
	// tests push AIRequest rows straight into the real *aiproxy.Ingester the
	// daemon manages, and read the store back, to exercise the shutdown-drain
	// path end to end.
	wireHook     func(ing *aiproxy.Ingester, aiStore *aiproxy.Store)
	schedulerRun func(context.Context, *schedule.Scheduler)

	// UserPathResolver optionally overrides login-shell PATH discovery. Embedders
	// and in-process tests may inject a deterministic resolver; nil preserves the
	// normal production behavior and uses userpath.Resolve.
	UserPathResolver UserPathResolver

	// Ready, if set, is called once every listener is bound and the workers
	// run: a client connecting after Ready reaches the API. In-process tests
	// wait on it instead of polling the socket.
	Ready func()

	// Onboarding turns the first-run routine on or off: "on", "off", or empty
	// to follow $TARIBOY_ONBOARDING (on unless it is "off").
	Onboarding string
	// onboardingSource replaces the default Store source; test-only seam.
	onboardingSource string

	// Modules is "off" to run the core alone: no managed process starts (no
	// StartAll, no bundled module discovery, no EnsureBundled), and stored
	// plugin records and markers stay as they are. Empty follows
	// $TARIBOY_MODULES; any other value is a start-up error.
	Modules string
	// exeDir replaces the directory of the daemon executable, where the
	// daemon finds tariboy-shim, the agent command payloads and the bundled
	// modules; test-only seam.
	exeDir string
	// runtimeDir replaces the runtime directory paths.New derives for
	// BaseDir; test-only seam, so a parallel test sets it without the
	// process environment.
	runtimeDir string

	// onShutdownStep and serveHook are test-only seams: onShutdownStep gets the
	// name of each shutdown step before it runs, and serveHook may wrap the
	// serve function of a server ("ai-proxy", "api", "web").
	onShutdownStep func(name string)
	serveHook      func(name string, serve func() error) func() error
	// onTasksModule, a test-only seam, gets the environment the embedded tasks
	// module is served with, once it serves.
	onTasksModule func(plugins.EmbeddedEnv)
	// onProxy, a test-only seam, gets the AI proxy once it is built.
	onProxy func(*aiproxy.Proxy)
	// limitEventWindow, a test-only seam, replaces the throttle window of
	// the ai.limit.exhausted events (aiproxy.LimitEventWindow) when set.
	limitEventWindow time.Duration
	// budgetEventHook, a test-only seam, runs before the tasks module
	// handles an ai.limit.exhausted event of its limit; its error is the
	// handler's.
	budgetEventHook func(key string) error
	// beforeLimitsSync, a test-only seam, runs before each sync of the
	// task budget limits by the notification worker, with its context.
	beforeLimitsSync func(context.Context)
	// beforeIterationEvents, a test-only seam, runs before the background
	// reader of the iteration events starts, with its context: a test holds
	// the reader there, so only a drain applies the events.
	beforeIterationEvents func(context.Context)
	// beforeDrain, a test-only seam, runs before each drain of the
	// iteration events by mail.tidy or iteration.prepare; an error is the
	// drain's, which then does not run.
	beforeDrain func(context.Context) error
	// beforeIterationCompleted, a test-only seam, runs before the workflow
	// dispatch wake of each iteration end the reader applies (its
	// Completed), with the agent and the iteration: a test holds the
	// completion there, under the reader's lock and before its cursor save.
	beforeIterationCompleted func(agent, iterationID string)
	// beforeGoalReconcile, a test-only seam, runs before each full-scan
	// Goal reconcile pass: a test holds the scans there so no pass can
	// straddle an unsignaled task change.
	beforeGoalReconcile func()
	// beforeCustomerEvents, a test-only seam, runs before the customer
	// follower starts, with its context: a test holds the follower there,
	// so the adoption barrier stays closed and neither the publisher nor
	// the Goal path starts.
	beforeCustomerEvents func(context.Context)
	// beforeTaskWorker, a test-only seam, runs with a task worker's name
	// ("publisher", "goal") just before it starts, after the adoption
	// barrier opened: a test records that neither started before adoption.
	beforeTaskWorker func(name string)
	// beforePrepare, a test-only seam, gets each iteration.prepare request
	// the loop sends, before the call.
	beforePrepare func(modproto.IterationPrepareRequest)
	// onPrepare, a test-only seam, gets each iteration.prepare request the
	// loop sends and its answer.
	onPrepare func(modproto.IterationPrepareRequest, modproto.IterationPrepareResponse, bool, error)
}

// workflowIngressSignal is a level-triggered, coalescing wakeup of the
// workflow dispatcher: a signal never waits for Tasks/SQLite work.
type workflowIngressSignal struct{ ch chan struct{} }

func newWorkflowIngressSignal() *workflowIngressSignal {
	return &workflowIngressSignal{ch: make(chan struct{}, 1)}
}

func (s *workflowIngressSignal) Signal() {
	select {
	case s.ch <- struct{}{}:
	default:
	}
}

func (s *workflowIngressSignal) C() <-chan struct{} { return s.ch }

type workflowDispatcher interface {
	DispatchPending(context.Context) (int, error)
	CheckHolders(context.Context, time.Time) (int, error)
}

const workflowDispatchInterval = time.Minute

type goalHooks interface {
	Signal()
	IterationCompleted(agentName, iterationID string)
}

// withWorkflowDispatch wraps the goal reconciler's hooks so each also wakes the
// workflow dispatcher, after the goal call: IterationCompleted reconciles
// synchronously, so the dispatch pass then sees the agent's Goal cleared.
func withWorkflowDispatch(goal goalHooks, dispatch func()) (signal func(), iterationCompleted func(string, string)) {
	return func() {
			goal.Signal()
			dispatch()
		}, func(agentName, iterationID string) {
			goal.IterationCompleted(agentName, iterationID)
			dispatch()
		}
}

// runWorkflowDispatcher assigns pool work to workflow tasks at startup, on each
// task change signal, and on the interval, until ctx ends. After each dispatch
// pass it checks that the holders of active pool statuses can work.
func runWorkflowDispatcher(ctx context.Context, dispatcher workflowDispatcher, signals <-chan struct{}, interval time.Duration, log *slog.Logger) {
	dispatch := func() {
		if _, err := dispatcher.DispatchPending(ctx); err != nil && ctx.Err() == nil {
			log.Warn("workflow dispatch", "err", err)
		}
		if _, err := dispatcher.CheckHolders(ctx, time.Now()); err != nil && ctx.Err() == nil {
			log.Warn("workflow holders", "err", err)
		}
	}
	dispatch()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-signals:
			dispatch()
		case <-ticker.C:
			dispatch()
		}
	}
}

// The access log gets one line per API request, so it rotates by size.
const (
	accessLogMaxBytes = 50 << 20
	accessLogKeep     = 3
)

// Run starts tariboyd and serves until ctx ends or a listener fails. Startup is
// a sequence of phases; each phase pushes the stop of what it creates onto one
// shutdown stack, which runs last-pushed first on every return path.
func Run(ctx context.Context, o Options) error {
	var stack shutdownStack
	var log *slog.Logger
	defer func() { stack.run(log, o.onShutdownStep) }()
	proc, err := setupProcess(ctx, o, &stack)
	if err != nil {
		return err
	}
	log = proc.log
	c, err := openStore(ctx, proc, &stack)
	if err != nil {
		return err
	}
	tk, err := buildTasks(ctx, proc, c)
	if err != nil {
		return err
	}
	px, err := buildProxy(ctx, o, proc, c)
	if err != nil {
		return err
	}
	// The events of the proxy's refusals are written off the request path;
	// this step, which runs after the proxy has stopped, waits for them
	// before the store closes.
	stack.push("ai-limit-events", px.limitEvents.Close)
	if o.onProxy != nil {
		o.onProxy(px.proxy)
	}
	if err := listenProxy(proc, c, px, &stack); err != nil {
		return err
	}
	pl := buildPlugins(proc, c)
	mg := buildManager(ctx, o, proc, c, tk, px, pl)
	// The tasks module is registered before the plugins start and serves
	// before the listeners bind. It serves the operator listeners and the
	// agents' tools sockets, which the manager closes, so its stop goes on
	// the stack before the manager's: it runs after every listener has
	// closed and before the store closes.
	stopTasks, err := startTasksModule(ctx, proc, c, tk, pl)
	if err != nil {
		return err
	}
	stack.push("tasks-module", stopTasks)
	// The embedded modules are added and no installed module serves yet.
	// The bundled modules are not installed yet either (startRuntime does
	// that): a module that moves from embedded to bundled must not hold data
	// here on its first start; see plugins.Host.SweepOwnerless.
	sweepOwnerlessModuleData(pl.host, moduleOwnedDataOf(c, proc.log), proc.log)
	startRuntime(ctx, proc, mg, pl, &stack)
	startWorkers(ctx, o, proc, c, tk, px, mg, &stack)
	return serve(ctx, o, proc, c, px, pl, mg, tk.publisher.QueueAddressesSynced(), &stack)
}

const maxPricingDiagnosticSourceBytes = 256

func levelForPricing(kind string) slog.Level {
	if kind == pricingcatalog.DiagnosticError {
		return slog.LevelWarn
	}
	return slog.LevelInfo
}

func safePricingFields(d pricingcatalog.Diagnostic) map[string]any {
	fields := map[string]any{
		"source":          boundedPricingSource(d.Source),
		"generation_time": store.FormatTime(d.At),
	}
	if d.AcceptedModels > 0 {
		fields["model_count"] = d.AcceptedModels
	}
	if d.Err != nil {
		fields["error_class"] = pricingErrorClass(d)
	}
	return fields
}

func safePricingAttrs(fields map[string]any) []slog.Attr {
	attrs := make([]slog.Attr, 0, 4)
	for _, key := range []string{"source", "model_count", "generation_time", "error_class"} {
		if value, ok := fields[key]; ok {
			attrs = append(attrs, slog.Any(key, value))
		}
	}
	return attrs
}

func boundedPricingSource(source string) string {
	if len(source) <= maxPricingDiagnosticSourceBytes {
		return source
	}
	return source[:maxPricingDiagnosticSourceBytes]
}

func pricingErrorClass(d pricingcatalog.Diagnostic) string {
	if errors.Is(d.Err, context.Canceled) {
		return "canceled"
	}
	if errors.Is(d.Err, context.DeadlineExceeded) {
		return "timeout"
	}
	var timeout interface{ Timeout() bool }
	if errors.As(d.Err, &timeout) && timeout.Timeout() {
		return "timeout"
	}
	switch d.Source {
	case "cache":
		return "cache"
	case "database":
		return "database"
	case "download":
		return "download"
	default:
		return "other"
	}
}

// UserPathResolver resolves the effective PATH for a login shell at startup.
// A nil Options.UserPathResolver selects the platform resolver.
type UserPathResolver func(context.Context, string) (string, error)

const userPathFallbackWarning = "resolve user PATH: keeping inherited PATH"

// shellEnvMarker is set by a launcher that already started tariboyd inside
// the account's login shell (Desktop does; a terminal or SSH launch does not).
const shellEnvMarker = "TARIBOY_SHELL_ENV"

// runtimeAliases are the agent commands linked into <runtime>/bin, each to
// its sibling payload.
var runtimeAliases = []struct{ payload, link string }{
	{"tariboy-tasks", "ttasks"},
	{"tariboy-mail", "tmail"},
}

// retiredRuntimeAliases are links an earlier daemon made to its own payload
// and a module now owns: tscripts belongs to the scripts module, which links
// it to its own copy of tariboy-scripts (see agentBins.sweep).
var retiredRuntimeAliases = []struct{ payload, link string }{
	{"tariboy-scripts", "tscripts"},
}

// installTasksAlias exposes the sibling payloads ttasks and tmail to all
// daemon children, including fresh Desktop agents before optional CLI
// installation. The stable runtime path survives daemon handoff; explicit
// agent PATH overrides still win. It returns the runtime bin directory, or ""
// when no payload is present.
func installTasksAlias(exeDir, runtimeDir string) (string, error) {
	installed := ""
	for _, alias := range runtimeAliases {
		binDir, err := installRuntimeAlias(exeDir, runtimeDir, alias.payload, alias.link)
		if err != nil {
			return "", err
		}
		if binDir != "" {
			installed = binDir
		}
	}
	return installed, nil
}

func installRuntimeAlias(exeDir, runtimeDir, payload, name string) (string, error) {
	source := filepath.Join(exeDir, payload)
	info, err := os.Stat(source)
	if os.IsNotExist(err) {
		return "", nil // Direct development builds may contain only tariboyd.
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return "", fmt.Errorf("payload of %s is not executable", payload)
	}
	owned := func(target string) bool { return filepath.IsAbs(target) && filepath.Base(target) == payload }
	return linkRuntimeCommand(runtimeDir, name, source, owned)
}

// linkRuntimeCommand points <runtime>/bin/<name> at source by an atomic
// rename and returns the bin directory. It refuses to replace a file that is
// not a symlink, and a symlink whose current target owned rejects.
func linkRuntimeCommand(runtimeDir, name, source string, owned func(target string) bool) (string, error) {
	binDir := filepath.Join(runtimeDir, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		return "", err
	}
	if info, err := os.Lstat(binDir); err != nil || !info.IsDir() {
		return "", errors.New("runtime bin must be a directory")
	}
	link := filepath.Join(binDir, name)
	if info, err := os.Lstat(link); err == nil && info.Mode()&os.ModeSymlink == 0 {
		return "", fmt.Errorf("refusing to replace non-symlink %s command", name)
	} else if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	if target, err := os.Readlink(link); err == nil && !owned(target) {
		return "", fmt.Errorf("refusing to replace foreign %s command symlink", name)
	}
	stage, err := os.MkdirTemp(binDir, "."+name+"-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	temporary := filepath.Join(stage, name)
	if err := os.Symlink(source, temporary); err != nil {
		return "", err
	}
	if err := os.Rename(temporary, link); err != nil {
		return "", err
	}
	return binDir, nil
}

// ensureLocalBin appends ~/.local/bin, where the managed tariboy, ttasks, tmail
// and tscripts links live, so agents find them even when the account PATH lacks it.
func ensureLocalBin(home string) {
	dir := filepath.Join(home, ".local", "bin")
	path := os.Getenv("PATH")
	if slices.Contains(filepath.SplitList(path), dir) {
		return
	}
	if path != "" {
		dir = path + string(os.PathListSeparator) + dir
	}
	_ = os.Setenv("PATH", dir) // fails only on invalid names or ENOMEM; PATH is valid
}

func applyUserPath(ctx context.Context, log *slog.Logger, resolve UserPathResolver) {
	// Desktop launches tariboyd through the account's login shell, so the
	// whole environment — PATH included — is already the one a terminal gets.
	// Running the probe on top would re-execute the account's startup files for
	// nothing, and a probe that failed could only make the result worse.
	if os.Getenv(shellEnvMarker) != "" {
		log.Info("user PATH inherited from the login-shell launcher")
		return
	}

	shell := os.Getenv("SHELL")
	if shell == "" {
		log.Warn(userPathFallbackWarning, "reason", "no_shell")
		return
	}

	resolved, err := resolve(ctx, shell)
	if err != nil {
		log.Warn(userPathFallbackWarning, "reason", userpath.Reason(err))
		return
	}
	if err := os.Setenv("PATH", resolved); err != nil {
		log.Warn(userPathFallbackWarning, "reason", "not_applied")
	}
}

func listenProxyWithHandoff(
	agents *agent.Store,
	proxy *aiproxy.Proxy,
	tokens *aiproxy.TokenRegistry,
) (string, error) {
	if err := tokens.Prune(func(attr aiproxy.Attribution) bool {
		it, err := agents.GetIteration(attr.Agent, attr.Iteration)
		return err == nil && it.Status == agent.IterationRunning
	}); err != nil {
		return "", fmt.Errorf("prune AI proxy handoff leases: %w", err)
	}

	saved := tokens.ListenAddr()
	addr, err := proxy.ListenAt(saved)
	if err != nil && saved != "" && tokens.Count() == 0 {
		addr, err = proxy.ListenAt("")
	}
	if err != nil {
		if saved != "" && tokens.Count() > 0 {
			return "", fmt.Errorf("bind carried AI proxy address %s with active leases: %w", saved, err)
		}
		return "", err
	}
	if err := tokens.SetListenAddr(addr); err != nil {
		err = fmt.Errorf("persist AI proxy listen address: %w", err)
		if closeErr := proxy.CloseListener(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
			err = errors.Join(err, fmt.Errorf("close AI proxy listener: %w", closeErr))
		}
		return "", err
	}
	return addr, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
