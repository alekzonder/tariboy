package daemon

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/agentapi"
	"github.com/alekzonder/tariboy/internal/core/ailimits"
	"github.com/alekzonder/tariboy/internal/core/aiproxy"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/commands"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/gateway"
	"github.com/alekzonder/tariboy/internal/core/groups"
	"github.com/alekzonder/tariboy/internal/core/imageartifact"
	"github.com/alekzonder/tariboy/internal/core/loop"
	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/modevents"
	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/operations"
	"github.com/alekzonder/tariboy/internal/core/storesource"
	"github.com/alekzonder/tariboy/internal/paths"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// moduleParts are what serves protocol 2 modules: the gateway that proxies
// their operator commands, raw routes and agent routes, the module API they
// call back through, and the durable event log the API reads. They are built
// with modules off too, then simply have no active module.
type moduleParts struct {
	gateway *gateway.Gateway
	// api is the module API handler (/api/module/v1/); buildManager sets it
	// once the manager, whose runtime it needs, exists.
	api    *moduleapi.API
	events *modevents.Log
}

// buildModules builds the gateway, hands on the core's event log (the AI
// proxy writes to it too), and wires the event log to the agent store. taken reports the routes the API server serves outside
// the registry.
func buildModules(proc *process, c *coreParts, pl *moduleHostParts, reg *dispatch.Registry, operator func() string, taken func(method, path string) bool) *moduleParts {
	backend := gateway.NewDrainingSocketBackend(pl.host.RunningSocket, pl.host.AgentSocket)
	gw := gateway.New(reg, backend, operator, proc.log, taken)
	gw.AgentRouteTaken = agentapi.CoreRouteTaken
	c.agents.SetEventHook(c.events.Notify)
	return &moduleParts{gateway: gw, events: c.events}
}

func moduleEnvironment(manager *loop.Manager, base string) moduleapi.EnvironmentFunc {
	return func(ctx context.Context, agent string) (string, []string, error) {
		if agent != "" {
			return manager.ScriptRuntime(ctx, agent)
		}
		env, err := loop.GlobalShellEnv(ctx, base)
		return "", env, err
	}
}

// newModuleAPI builds the module API over the daemon's parts; runtime and
// focus are the loop manager's.
func newModuleAPI(ctx context.Context, c *coreParts, pl *moduleHostParts, mods *moduleParts, runtime moduleapi.RuntimeFunc, environment moduleapi.EnvironmentFunc, focus moduleapi.Focus, runner *operations.Runner, artifacts *imageartifact.Service, callbacks *moduleCallbacks, log *slog.Logger) *moduleapi.API {
	cfg := moduleapi.Config{
		Tokens:            pl.tokens,
		Mail:              c.mail,
		Addresses:         c.mail,
		Agents:            moduleapi.NewStoreReader(c.agents),
		GroupServices:     groups.NewClient(mods.gateway.CallService),
		Fields:            c.agents,
		Runtime:           runtime,
		Environment:       environment,
		Events:            mods.events,
		Handover:          moduleapi.NewStoreHandover(c.st.DB, time.Now),
		KindOwner:         pl.host.MailKindOwner,
		Reader:            c.st.Reader(),
		CallModuleService: mods.gateway.CallModuleService,
		CallPublicService: mods.gateway.CallPublicService,
		// The limits store the AI proxy checks, and the proxy's request log.
		AI:             moduleapi.NewAI(c.limits, aiproxy.NewStore(c.st, nil)),
		Focus:          focus,
		Operations:     runner,
		Stores:         storesource.New(pl.host),
		DaemonDone:     ctx.Done(),
		HasActiveTools: pl.host.HasActiveTools,
		Log:            log,
	}
	if callbacks != nil {
		cfg.AutomaticIteration = callbacks.manager.AutomaticIteration
		cfg.StoreCallbacks = callbacks
		cfg.Private = bundled.PrivateHandlers{Team: commands.TeamCallbacks{Ctx: callbacks.cctx}, Setup: &moduleSetupCallbacks{host: callbacks.setup}}
		cfg.TelegramCommand = callbacks.telegramCommand(mods.gateway)
	}
	if artifacts != nil {
		cfg.LatestImages = artifacts.Images
		cfg.ImageArtifacts = artifacts
	}
	if c.removals != nil {
		cfg.Removing = c.removals.Removing
		cfg.References = c.removals
		cfg.RestoreRevision = c.removals.RestoreRevision
	}
	if c.audit != nil {
		// Only the host-issued Tasks identity can call this. Keep the existing event
		// and sequence, without emitting a new operator stream notification.
		cfg.AuditRedelivery = func(name string, req modproto.RedeliveryAuditRequest) {
			c.audit.For(name).Record("goal_redelivered", "system", req.IterationID, map[string]any{
				"task_key": req.Subject, "failures": req.Failures, "pause_s": req.PauseS, "last_status": req.LastStatus,
			})
		}
	}
	return moduleapi.New(cfg)
}

// removeModuleMail drops the mail addresses of a removed module; the letters
// it had not received are marked dead.
func removeModuleMail(m *mail.Mail, name string, log *slog.Logger) error {
	dead, err := m.RemoveModule(name)
	if err != nil {
		log.Error("module removed: mail addresses not dropped", "module", name, "err", err)
		return err
	}
	if dead > 0 {
		log.Warn("module removed: undelivered letters marked dead", "module", name, "letters", dead)
	}
	return nil
}

// moduleOwnedData is one kind of data the core keeps per module, tagged with
// the module's name: owners lists the modules that hold some, remove drops
// one module's.
type moduleOwnedData struct {
	what   string
	owners func() ([]string, error)
	remove func(module string) error
}

// removeModuleLimits drops the AI limits of a removed module.
func removeModuleLimits(l *ailimits.Store, name string, log *slog.Logger) error {
	if err := l.RemoveModule(name); err != nil {
		log.Error("module removed: AI limits not dropped", "module", name, "err", err)
		return err
	}
	return nil
}

// moduleOwnedDataOf is every kind of per-module data the core keeps: the
// mail addresses and delivery cursors, and the AI limits.
func moduleOwnedDataOf(c *coreParts, log *slog.Logger) []moduleOwnedData {
	return []moduleOwnedData{
		{what: "mail addresses", owners: c.mail.AddressOwners, remove: func(name string) error { return removeModuleMail(c.mail, name, log) }},
		{what: "AI limits", owners: c.limits.Owners, remove: func(name string) error { return removeModuleLimits(c.limits, name, log) }},
	}
}

// removeModuleData drops every kind of data the core keeps for the removed
// module name. A disabled module keeps its data: only removal calls this.
func removeModuleData(data []moduleOwnedData, name string) error {
	var err error
	for _, d := range data {
		err = errors.Join(err, d.remove(name))
	}
	return err
}

// sweepOwnerlessModuleData drops, at daemon start, the data of each module
// that has neither an installed record nor an embedded registration: what a
// removal left behind when one of its steps failed. It runs after the
// embedded modules are added and before any installed module starts, with
// modules off too: a disabled or not-started module keeps its data.
func sweepOwnerlessModuleData(host *modulehost.Host, data []moduleOwnedData, log *slog.Logger) {
	for _, d := range data {
		owners, err := d.owners()
		if err != nil {
			log.Error("ownerless module data not swept", "data", d.what, "err", err)
			continue
		}
		if gone := host.SweepOwnerless(owners, d.remove); len(gone) > 0 {
			log.Warn("data of modules that are gone dropped", "data", d.what, "modules", gone)
		}
	}
}

// moduleState is the host's OnModuleState: a serving module is activated in
// the gateway and a stopped one deactivated. When the gateway refuses the
// manifest (a route or command the core or another module owns), any version
// of the module still active is deactivated too, so an older version does not
// keep serving, and the error goes back to the host, which stops the module
// and shows the error as its state.
func (pl *moduleHostParts) moduleState(m modulehost.Manifest, running bool) error {
	if pl.modules == nil { // buildManager sets it before any module starts
		return errors.New("module gateway is not ready")
	}
	gw := pl.modules.gateway
	if !running {
		gw.Deactivate(m.Name)
		return nil
	}
	if err := gw.Activate(m); err != nil {
		gw.Deactivate(m.Name)
		return err
	}
	return nil
}

// handoffMarked reports whether the handoff marker exists: a restart or an
// update is handing this daemon over to the next one.
func handoffMarked(p paths.Paths) func() bool {
	return func() bool {
		_, err := os.Stat(p.HandoffMarker())
		return err == nil
	}
}

// moduleStopReason is the module.stop reason of a daemon stop: handoff while
// the handoff marker exists, else stop.
func moduleStopReason(p paths.Paths) func() string {
	marked := handoffMarked(p)
	return func() string {
		if marked() {
			return modproto.StopReasonHandoff
		}
		return modproto.StopReasonStop
	}
}

// coreProgramNames are the commands the core itself ships: a module agent
// program may not take one of these names.
func coreProgramNames() map[string]bool {
	names := map[string]bool{
		"tasks": true, "i-am-done": true, "tbox": true, "tariboy": true, "tariboyd": true, "tariboy-shim": true,
		"tariboy-store": true, "tariboy-module-telegram": true,
	}
	for _, alias := range runtimeAliases {
		names[alias.payload] = true
		names[alias.link] = true
	}
	return names
}

// agentBins keeps a stable directory on each agent's PATH across handoff.
// The image bin and the daemon's own PATH never receive module programs.
type agentBins struct {
	runtimeDir string
	modulesDir string
	reserved   map[string]bool
	log        *slog.Logger
	mu         sync.Mutex
	programs   map[string]string
}

func newAgentBins(p paths.Paths, log *slog.Logger) *agentBins {
	return &agentBins{
		runtimeDir: p.RuntimeDir(), modulesDir: p.ModulesDir(),
		reserved: coreProgramNames(), log: log, programs: map[string]string{}}
}

func (b *agentBins) root() string {
	return filepath.Join(b.runtimeDir, "agent-programs")
}

// moduleOf returns the module directory name of a target under the modules
// directory, or "" when target is not a module file.
func (b *agentBins) moduleOf(target string) string {
	if !filepath.IsAbs(target) {
		return ""
	}
	rel, err := filepath.Rel(b.modulesDir, target)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	module, rest, ok := strings.Cut(rel, string(filepath.Separator))
	if !ok || rest == "" {
		return ""
	}
	return module
}

func (b *agentBins) register(name, target string) error {
	if !modulehost.ValidName(name) {
		return fmt.Errorf("invalid agent program %q", name)
	}
	if b.reserved[name] {
		return fmt.Errorf("reserved agent program %q", name)
	}
	module := b.moduleOf(target)
	if module == "" {
		return fmt.Errorf("agent program %s target %s is not a module file", name, target)
	}
	info, err := os.Lstat(target)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return fmt.Errorf("agent program %s is not executable", name)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if old := b.programs[name]; old != "" && b.moduleOf(old) != module {
		return fmt.Errorf("agent program %s already provided by %s", name, b.moduleOf(old))
	}
	b.programs[name] = target
	b.refreshLocked()
	return nil
}

func (b *agentBins) withdraw(name string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.programs, name)
	b.refreshLocked()
}

func (b *agentBins) target(name string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.programs[name]
}

func (b *agentBins) directory(agent string) (string, error) {
	if !filepath.IsLocal(agent) || filepath.Base(agent) != agent || agent == "." || strings.ContainsAny(agent, "/:") || strings.Contains(b.root(), ":") {
		return "", fmt.Errorf("invalid agent name %q", agent)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	dir := filepath.Join(b.root(), agent)
	for _, path := range []string{b.root(), dir} {
		if err := os.Mkdir(path, 0700); err != nil && !os.IsExist(err) {
			return "", err
		}
		if info, err := os.Lstat(path); err != nil || !info.IsDir() {
			return "", fmt.Errorf("invalid program directory %s", path)
		}
	}
	return dir, b.syncDir(dir)
}

// Refresh previously launched agents too, including live reattached shims.
func (b *agentBins) refreshLocked() {
	info, err := os.Lstat(b.root())
	if os.IsNotExist(err) {
		return
	}
	if err != nil || !info.IsDir() {
		b.log.Warn("invalid agent program directory", "path", b.root())
		return
	}
	agents, err := os.ReadDir(b.root())
	if err != nil {
		b.log.Warn("list agent program directories", "err", err)
		return
	}
	for _, agent := range agents {
		if agent.IsDir() {
			if err := b.syncDir(filepath.Join(b.root(), agent.Name())); err != nil {
				b.log.Warn("refresh agent programs", "agent", agent.Name(), "err", err)
			}
		}
	}
}

// A second name for the same symlink proves ownership across daemon
// restarts. Replacing a command breaks the inode match, even for the same target.
func (b *agentBins) syncDir(dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.Mkdir(".owners", 0700); err != nil && !os.IsExist(err) {
		return err
	}
	if info, err := root.Lstat(".owners"); err != nil || !info.IsDir() {
		return fmt.Errorf("invalid agent program ownership directory %s", dir)
	}
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	var errs []error
	for _, entry := range entries {
		name := entry.Name()
		if name == ".owners" {
			continue
		}
		owner := filepath.Join(".owners", name)
		target, err := root.Readlink(name)
		if err != nil || !sameProgramLink(root, name, owner) {
			errs = append(errs, fmt.Errorf("foreign entry in agent program directory: %s", filepath.Join(dir, name)))
			continue
		}
		if b.programs[name] != target {
			if err := root.Remove(name); err != nil {
				errs = append(errs, err)
				continue
			}
			errs = append(errs, root.Remove(owner))
		}
	}
	for name, target := range b.programs {
		if _, err := root.Lstat(name); !os.IsNotExist(err) {
			errs = append(errs, err)
			continue
		}
		errs = append(errs, b.publishProgram(root, name, target))
	}
	return errors.Join(errs...)
}

// A crash between updating the two names can leave just the ownership link.
// Only reconcile metadata for a currently declared program.
func (b *agentBins) publishProgram(root *os.Root, name, target string) error {
	owner := filepath.Join(".owners", name)
	previous, err := root.Readlink(owner)
	if err == nil {
		if b.moduleOf(previous) == "" {
			return fmt.Errorf("foreign agent program metadata: %s", owner)
		}
		if previous == target {
			return root.Link(owner, name)
		}
		if err := root.Remove(owner); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := root.Symlink(target, owner); err != nil {
		return err
	}
	return root.Link(owner, name)
}

func sameProgramLink(root *os.Root, link, owner string) bool {
	a, err := root.Lstat(link)
	if err != nil {
		return false
	}
	b, err := root.Lstat(owner)
	return err == nil && os.SameFile(a, b)
}

// lateRouteTaken is the gateway's check of the API server's raw routes. The
// server is built after the gateway (it needs the manager, which needs the
// gateway), and before any module can activate; until then every route
// counts as taken.
type lateRouteTaken struct {
	mu  sync.Mutex
	srv *api.Server
}

func (l *lateRouteTaken) set(srv *api.Server) {
	l.mu.Lock()
	l.srv = srv
	l.mu.Unlock()
}

func (l *lateRouteTaken) taken(method, path string) bool {
	l.mu.Lock()
	srv := l.srv
	l.mu.Unlock()
	return srv == nil || srv.RouteTaken(method, path)
}
