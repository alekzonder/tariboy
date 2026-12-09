package daemon

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/internal/agentapi"
	"github.com/alekzonder/tariboy/internal/ailimits"
	"github.com/alekzonder/tariboy/internal/aiproxy"
	"github.com/alekzonder/tariboy/internal/api"
	"github.com/alekzonder/tariboy/internal/gateway"
	"github.com/alekzonder/tariboy/internal/mail"
	"github.com/alekzonder/tariboy/internal/modevents"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/moduleapi"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/plugins"
	"github.com/alekzonder/tariboy/internal/registry"
)

// moduleParts are what serves protocol 2 modules: the gateway that proxies
// their operator commands, raw routes and agent routes, the module API they
// call back through, and the durable event log the API reads. They are built
// with modules off too, then simply have no active module.
type moduleParts struct {
	gateway *gateway.Gateway
	// api is the module API handler (/api/module/v1/); buildManager sets it
	// once the manager, whose runtime it needs, exists.
	api    http.Handler
	events *modevents.Log
}

// buildModules builds the gateway and the event log, and wires the event log
// to the agent store. taken reports the routes the API server serves outside
// the registry.
func buildModules(proc *process, c *coreParts, pl *pluginParts, reg *registry.Registry, operator func() string, taken func(method, path string) bool) *moduleParts {
	gw := gateway.New(reg, gateway.NewSocketBackend(pl.host.RunningSocket), operator, proc.log, taken)
	gw.AgentRouteTaken = agentapi.CoreRouteTaken
	events := modevents.New(c.st)
	c.agents.SetEventHook(events.Notify)
	return &moduleParts{gateway: gw, events: events}
}

// newModuleAPI builds the module API over the daemon's parts.
func newModuleAPI(c *coreParts, pl *pluginParts, mods *moduleParts, runtime moduleapi.RuntimeFunc, log *slog.Logger) http.Handler {
	return moduleapi.New(moduleapi.Config{
		Tokens:    pl.tokens,
		Mail:      c.mail,
		Addresses: c.mail,
		Agents:    moduleapi.NewStoreReader(c.agents),
		Runtime:   runtime,
		Events:    mods.events,
		Handover:  moduleapi.NewStoreHandover(c.st.DB, time.Now),
		KindOwner: pl.host.MailKindOwner,
		AI:        moduleAI{Store: c.limits, usage: aiproxy.NewStore(c.st, nil)},
		Log:       log,
	})
}

// moduleAI is the moduleapi.AI of the daemon: the limits store the AI proxy
// checks, and the AI proxy's request log for the usage.
type moduleAI struct {
	*ailimits.Store
	usage *aiproxy.Store
}

// UsageByLabel implements moduleapi.AI. The route accepts only task_id.
func (a moduleAI) UsageByLabel(q modproto.AIUsageQuery) ([]modproto.AIUsageRow, error) {
	if q.Label != "task_id" {
		return nil, fmt.Errorf("%w: label %q is not task_id", ailimits.ErrInvalid, q.Label)
	}
	rows, err := a.usage.TaskUsage(aiproxy.UsageFilter{Agent: q.Agent, Since: q.Since, Until: q.Until})
	if err != nil {
		return nil, err
	}
	out := make([]modproto.AIUsageRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, modproto.AIUsageRow{Value: r.TaskKey, Agent: r.Agent, Iterations: r.Iterations,
			Requests: r.Requests, Tokens: r.Tokens, CostUSD: r.CostUSD, FirstTS: r.FirstTS, LastTS: r.LastTS})
	}
	return out, nil
}

// removeModuleMail drops the mail addresses of a removed module; the letters
// it had not received are marked dead.
func removeModuleMail(m *mail.Mail, name string, log *slog.Logger) {
	dead, err := m.RemoveModule(name)
	if err != nil {
		log.Error("module removed: mail addresses not dropped", "plugin", name, "err", err)
		return
	}
	if dead > 0 {
		log.Warn("module removed: undelivered letters marked dead", "plugin", name, "letters", dead)
	}
}

// moduleOwnedData is one kind of data the core keeps per module, tagged with
// the module's name: owners lists the modules that hold some, remove drops
// one module's.
type moduleOwnedData struct {
	what   string
	owners func() ([]string, error)
	remove func(module string)
}

// removeModuleLimits drops the AI limits of a removed module.
func removeModuleLimits(l *ailimits.Store, name string, log *slog.Logger) {
	if err := l.RemoveModule(name); err != nil {
		log.Error("module removed: AI limits not dropped", "plugin", name, "err", err)
	}
}

// moduleOwnedDataOf is every kind of per-module data the core keeps: the
// mail addresses and delivery cursors, and the AI limits.
func moduleOwnedDataOf(c *coreParts, log *slog.Logger) []moduleOwnedData {
	return []moduleOwnedData{
		{what: "mail addresses", owners: c.mail.AddressOwners, remove: func(name string) { removeModuleMail(c.mail, name, log) }},
		{what: "AI limits", owners: c.limits.Owners, remove: func(name string) { removeModuleLimits(c.limits, name, log) }},
	}
}

// removeModuleData drops every kind of data the core keeps for the removed
// module name. A disabled module keeps its data: only removal calls this.
func removeModuleData(data []moduleOwnedData, name string) {
	for _, d := range data {
		d.remove(name)
	}
}

// sweepOwnerlessModuleData drops, at daemon start, the data of each module
// that has neither an installed record nor an embedded registration: what a
// removal left behind when one of its steps failed. It runs after the
// embedded modules are added and before any installed module starts, with
// modules off too: a disabled or not-started module keeps its data.
func sweepOwnerlessModuleData(host *plugins.Host, data []moduleOwnedData, log *slog.Logger) {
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
func (pl *pluginParts) moduleState(m plugins.Manifest, running bool) error {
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
		"tariboy": true, "tariboyd": true, "tariboy-shim": true,
		"tariboy-store": true, "tariboy-plugin-telegram": true,
	}
	for _, alias := range runtimeAliases {
		names[alias.payload] = true
		names[alias.link] = true
	}
	return names
}

// agentBins links the agent programs of serving modules into <runtime>/bin,
// the directory and mechanism of the core's runtime aliases (see
// installRuntimeAlias). A link always points at a file of a module under the
// plugins directory.
type agentBins struct {
	runtimeDir string
	pluginsDir string
	reserved   map[string]bool
	log        *slog.Logger

	mu     sync.Mutex
	linked map[string]string // program name -> target
}

func newAgentBins(p paths.Paths, log *slog.Logger) *agentBins {
	return &agentBins{
		runtimeDir: p.RuntimeDir(), pluginsDir: p.PluginsDir(),
		reserved: coreProgramNames(), log: log, linked: map[string]string{},
	}
}

// moduleOf returns the module directory name of a target under the plugins
// directory, or "" when target is not a module file.
func (b *agentBins) moduleOf(target string) string {
	if !filepath.IsAbs(target) {
		return ""
	}
	rel, err := filepath.Rel(b.pluginsDir, target)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	module, rest, ok := strings.Cut(rel, string(filepath.Separator))
	if !ok || rest == "" {
		return ""
	}
	return module
}

// link points <runtime>/bin/<name> at target, a module file. It refuses a
// core command name and a link that another module or the core owns.
func (b *agentBins) link(name, target string) error {
	if err := checkProgramName(name); err != nil {
		return err
	}
	if b.reserved[name] {
		return fmt.Errorf("agent program %s has the name of a core command; not linked", name)
	}
	module := b.moduleOf(target)
	if module == "" {
		return fmt.Errorf("agent program %s target %s is not a module file", name, target)
	}
	sameModule := func(existing string) bool { return b.moduleOf(existing) == module }
	if _, err := linkRuntimeCommand(b.runtimeDir, name, target, sameModule); err != nil {
		return err
	}
	b.mu.Lock()
	b.linked[name] = target
	b.mu.Unlock()
	return nil
}

// checkProgramName refuses a program name that is not a plain plugin-style
// name, so link and unlink never reach a path outside <runtime>/bin even when
// a caller skipped the manifest check.
func checkProgramName(name string) error {
	if !plugins.ValidName(name) {
		return fmt.Errorf("agent program name %q is invalid", name)
	}
	return nil
}

// unlink removes <runtime>/bin/<name> when it is a link to a module file.
func (b *agentBins) unlink(name string) error {
	if err := checkProgramName(name); err != nil {
		return err
	}
	b.mu.Lock()
	delete(b.linked, name)
	b.mu.Unlock()
	link := filepath.Join(b.runtimeDir, "bin", name)
	target, err := os.Readlink(link)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("agent program %s: %w", name, err)
	}
	if b.moduleOf(target) == "" {
		return nil // the core's or someone else's: leave it
	}
	if err := os.Remove(link); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// active reports whether a serving module links the program name.
func (b *agentBins) active(name string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, ok := b.linked[name]
	return ok
}

// sweep runs at daemon start, before any module serves. It removes the
// retired core links (retiredRuntimeAliases) an earlier version made to its
// own payload, and the module links a previous daemon left behind, except
// those in keep: program name to the file of a module that is installed,
// enabled and going to start (plugins.Host.AgentPrograms). Such a link stays,
// pointed at that file, so an agent's call reaches the module's 503 while it
// starts instead of "command not found"; the module links it again once it
// serves. A kept file that does not exist, or that belongs to another module
// than the link's, is not kept.
func (b *agentBins) sweep(keep map[string]string) {
	dir := filepath.Join(b.runtimeDir, "bin")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.Type()&os.ModeSymlink == 0 {
			continue
		}
		b.removeRetired(e.Name())
		if b.keepLink(e.Name(), keep[e.Name()]) {
			continue
		}
		if err := b.unlink(e.Name()); err != nil {
			b.log.Warn("remove stale module program link", "program", e.Name(), "err", err)
		}
	}
}

// keepLink keeps <runtime>/bin/<name>, pointed at want, when it links a
// file of the module that want belongs to and want exists. It reports whether
// the link stays.
func (b *agentBins) keepLink(name, want string) bool {
	if want == "" || checkProgramName(name) != nil {
		return false
	}
	target, err := os.Readlink(filepath.Join(b.runtimeDir, "bin", name))
	if err != nil {
		return false
	}
	module := b.moduleOf(target)
	if module == "" || module != b.moduleOf(want) {
		return false
	}
	if info, err := os.Stat(want); err != nil || !info.Mode().IsRegular() {
		return false
	}
	if target == want {
		return true
	}
	sameModule := func(existing string) bool { return b.moduleOf(existing) == module }
	if _, err := linkRuntimeCommand(b.runtimeDir, name, want, sameModule); err != nil {
		b.log.Warn("repoint module program link", "program", name, "err", err)
		return false
	}
	return true
}

// removeRetired removes <runtime>/bin/<name> when it is a retired core link:
// an absolute link to the retired payload outside the plugins directory. A
// link the operator pointed elsewhere stays.
func (b *agentBins) removeRetired(name string) {
	for _, alias := range retiredRuntimeAliases {
		if alias.link != name {
			continue
		}
		link := filepath.Join(b.runtimeDir, "bin", name)
		target, err := os.Readlink(link)
		if err != nil || !filepath.IsAbs(target) || filepath.Base(target) != alias.payload || b.moduleOf(target) != "" {
			return
		}
		if err := os.Remove(link); err != nil && !errors.Is(err, os.ErrNotExist) {
			b.log.Warn("remove retired core program link", "program", name, "err", err)
		}
	}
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
