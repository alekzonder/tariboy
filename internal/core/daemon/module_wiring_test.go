package daemon

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agentapi"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/commands"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/paths"
	"github.com/alekzonder/tariboy/internal/core/plugins"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const moduleInstallPath = "/api/plugins"

// A serving core module's operator command answers through the daemon socket
// and its program is linked; a crash makes the command answer 503 until the
// module serves again; disable removes both; a daemon stop asks the module to
// stop with reason stop before the signal.
func TestDaemonServesModuleAndLinksItsProgram(t *testing.T) {
	t.Parallel()
	base := testutil.ShortDir(t)
	p := paths.New(base)
	storetest.Seed(t, p.DB())
	mod, exeDir := writeBundledFakeModule(t, "")
	d := startModuleDaemon(t, base, exeDir, Options{})
	cl, stop := d.cl, d.stop
	sock := p.Socket()
	body := waitAnswer(t, sock, "GET", "/api/fake/ping", 200, `"caller":"operator"`)
	link := filepath.Join(p.RuntimeDir(), "bin", "tfake")
	if target := waitLink(t, link); !strings.HasPrefix(target, p.PluginsDir()+string(filepath.Separator)) {
		t.Fatalf("program link %s -> %q; want a module file", link, target)
	}

	mod.kill(t, pidOf(t, body))
	waitAnswer(t, sock, "GET", "/api/fake/ping", 503, modproto.CodeModuleUnavailable)
	if _, err := os.Lstat(link); err != nil {
		t.Fatalf("program link gone during a crash: %v", err)
	}
	mod.release(t)
	again := waitAnswer(t, sock, "GET", "/api/fake/ping", 200, `"caller":"operator"`)
	if pidOf(t, again) == pidOf(t, body) {
		t.Fatal("the restarted module has the old pid")
	}

	if _, err := cl.Call("POST", moduleInstallPath+"/fake/disable", nil); err != nil {
		t.Fatal(err)
	}
	waitAnswer(t, sock, "GET", "/api/fake/ping", 404, "not_found")
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatalf("program link after disable: %v", err)
	}
	if _, err := cl.Call("POST", moduleInstallPath+"/fake/enable", nil); err != nil {
		t.Fatal(err)
	}
	waitAnswer(t, sock, "GET", "/api/fake/ping", 200, `"caller":"operator"`)

	stop()
	got := mod.records(t)
	last := got[len(got)-2:]
	if !slices.Equal(last, []string{"hook module.stop stop", "signal TERM"}) {
		t.Fatalf("module records = %v, want module.stop stop then signal TERM last", got)
	}
}

// A daemon stopped while its handoff marker exists asks modules to stop with
// reason handoff.
func TestDaemonStopWithHandoffMarkerSendsHandoff(t *testing.T) {
	t.Parallel()
	base := testutil.ShortDir(t)
	p := paths.New(base)
	storetest.Seed(t, p.DB())
	mod := writeFakeModule(t)
	cl, stop := startIsolatedDaemon(t, base)
	if _, err := cl.Call("POST", moduleInstallPath, map[string]any{"path": mod.dir}); err != nil {
		t.Fatal(err)
	}
	waitAnswer(t, p.Socket(), "GET", "/api/fake/ping", 200, "operator")
	if err := os.WriteFile(p.HandoffMarker(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	stop()
	got := mod.records(t)
	if !slices.Equal(got[len(got)-2:], []string{"hook module.stop handoff", "signal TERM"}) {
		t.Fatalf("module records = %v, want module.stop handoff then signal TERM last", got)
	}
}

// The daemon's module wiring serves a module's agent route through a real
// tools socket and its command through a real API server on a unix socket; a
// crash makes both answer 503 and the restart brings them back.
func TestModuleRoutesThroughRealSockets(t *testing.T) {
	t.Parallel()
	base := testutil.ShortDir(t)
	p := paths.New(base)
	storetest.Seed(t, p.DB())
	proc := &process{log: slog.New(slog.NewTextHandler(io.Discard, nil)), paths: p}
	var stack shutdownStack
	t.Cleanup(func() { stack.run(proc.log, nil) })
	c, err := openStore(context.Background(), proc, &stack)
	if err != nil {
		t.Fatal(err)
	}
	pl := buildPlugins(proc, c)
	stack.push("plugins", pl.host.StopAll)
	reg := commands.BuildRegistry()
	srv := api.NewServer(reg, &dispatch.Ctx{Store: c.st, Log: proc.log, Plugins: pl.host})
	pl.modules = buildModules(proc, c, pl, reg, func() string { return "user:customer" }, srv.RouteTaken)
	srv.SetGateway(pl.modules.gateway)
	apiSock := filepath.Join(testutil.ShortDir(t), "api.sock")
	serveAPI, err := srv.BindUnix(apiSock)
	if err != nil {
		t.Fatal(err)
	}
	go serveAPI()
	stack.push("api", func() { _ = srv.Shutdown(context.Background()) })
	tools := agentapi.NewServer(agentapi.Deps{
		Agent: "bob", Plugins: []string{"fake"}, Log: proc.log,
		ModuleRoute: pl.modules.gateway.ServeAgent("bob", "bob-1"),
	})
	toolsSock := filepath.Join(testutil.ShortDir(t), "tools.sock")
	ln, err := tools.Listen(toolsSock)
	if err != nil {
		t.Fatal(err)
	}
	go tools.ServeListener(ln)
	stack.push("tools", func() { _ = tools.Shutdown(context.Background()) })

	mod := writeFakeModule(t)
	if _, err := pl.host.Install(mod.dir); err != nil {
		t.Fatal(err)
	}
	body := waitAnswer(t, toolsSock, "POST", "/tools/fake/ping", 200, `"agent":"bob"`)
	waitAnswer(t, apiSock, "GET", "/api/fake/ping", 200, `"caller":"operator"`)

	mod.kill(t, pidOf(t, body))
	waitAnswer(t, toolsSock, "POST", "/tools/fake/ping", 503, modproto.CodeModuleUnavailable)
	waitAnswer(t, apiSock, "GET", "/api/fake/ping", 503, modproto.CodeModuleUnavailable)
	mod.release(t)
	waitAnswer(t, toolsSock, "POST", "/tools/fake/ping", 200, `"agent":"bob"`)
	waitAnswer(t, apiSock, "GET", "/api/fake/ping", 200, `"caller":"operator"`)
}

// A module whose manifest the gateway refuses is stopped with the reason as
// its state, and its routes are not served.
func TestModuleRefusedByGatewayShowsError(t *testing.T) {
	t.Parallel()
	base := testutil.ShortDir(t)
	p := paths.New(base)
	storetest.Seed(t, p.DB())
	// The core already serves /api/plugins: a module command there conflicts.
	manifest := strings.Replace(fakeModuleManifest, `"path": "/api/fake/ping"`, `"path": "/api/plugins"`, 1)
	_, exeDir := writeBundledFakeModule(t, manifest)
	cl := startModuleDaemon(t, base, exeDir, Options{}).cl
	var view string
	if !testutil.WaitFor(20*time.Second, func() bool {
		raw, err := cl.Call("GET", moduleInstallPath, nil)
		view = string(raw)
		return err == nil && strings.Contains(view, `"state":"error"`) && strings.Contains(view, "activation")
	}) {
		t.Fatalf("plugin ls = %s, want the module in error with the activation reason", view)
	}
	if _, err := os.Lstat(filepath.Join(p.RuntimeDir(), "bin", "tfake")); !os.IsNotExist(err) {
		t.Fatalf("a refused module's program is linked: %v", err)
	}
}

func TestAgentBinsLinkRules(t *testing.T) {
	t.Parallel()
	base := testutil.ShortDir(t)
	p := paths.New(base)
	b := newAgentBins(p, slog.New(slog.NewTextHandler(io.Discard, nil)))
	file := func(module, name string) string {
		path := filepath.Join(p.PluginsDir(), module, "1.0.0", name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	bin := filepath.Join(p.RuntimeDir(), "bin")
	for _, name := range []string{"tmail", "tariboy", "tariboy-mail"} {
		if err := b.link(name, file("mod", name)); err == nil {
			t.Errorf("link(%s) = nil, want a refusal of a core name", name)
		}
	}
	if err := b.link("tmod", "/usr/bin/true"); err == nil {
		t.Error("a target outside the plugins directory was linked")
	}
	if err := b.link("tmod", file("mod", "tmod")); err != nil {
		t.Fatal(err)
	}
	if !b.active("tmod") {
		t.Fatal("linked program not active")
	}
	if err := b.link("tmod", file("other", "tmod")); err == nil {
		t.Error("another module took over the program of mod")
	}
	if err := b.link("tmod", file("mod", "tmod2")); err != nil {
		t.Errorf("the same module could not relink its program: %v", err)
	}
	// A foreign client link is left alone by link, unlink and sweep.
	if err := os.Symlink("/opt/tariboy/tariboy-tasks", filepath.Join(bin, "ttasks")); err != nil {
		t.Fatal(err)
	}
	if err := b.link("ttasks", file("tasks", "tariboy-tasks")); err == nil {
		t.Fatal("replaced foreign ttasks")
	}
	if err := b.unlink("ttasks"); err != nil {
		t.Fatal(err)
	}
	b.sweep(nil)
	if _, err := os.Lstat(filepath.Join(bin, "ttasks")); err != nil {
		t.Fatalf("foreign link removed: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(bin, "tmod")); !os.IsNotExist(err) {
		t.Fatalf("sweep left the module link: %v", err)
	}
	if b.active("tmod") {
		t.Fatal("swept program still active")
	}
}

// The tscripts link an earlier daemon made to its own tariboy-scripts payload
// is removed at start, so the scripts module can link its program; a link
// the operator pointed elsewhere stays.
func TestAgentBinsSweepRemovesRetiredCoreLink(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		target string
		kept   bool
	}{
		{"/opt/tariboy/tariboy-scripts", false},
		{"/usr/local/bin/my-scripts", true},
		{"tariboy-scripts", true}, // relative: not a link the daemon made
	} {
		p := paths.New(testutil.ShortDir(t))
		b := newAgentBins(p, slog.New(slog.NewTextHandler(io.Discard, nil)))
		bin := filepath.Join(p.RuntimeDir(), "bin")
		if err := os.MkdirAll(bin, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(c.target, filepath.Join(bin, "tscripts")); err != nil {
			t.Fatal(err)
		}
		b.sweep(nil)
		_, err := os.Lstat(filepath.Join(bin, "tscripts"))
		if kept := err == nil; kept != c.kept {
			t.Errorf("tscripts -> %s kept = %v, want %v", c.target, kept, c.kept)
		}
	}
}

// At daemon start the sweep keeps the link of a module that is going to
// start, pointed at the file of its active version, and removes the link of a
// module that is not: removed, disabled or held off by modules off (keep has
// no entry for it), or whose program now belongs to another module.
func TestAgentBinsSweepKeepsTheLinksOfEnabledModules(t *testing.T) {
	t.Parallel()
	p := paths.New(testutil.ShortDir(t))
	b := newAgentBins(p, slog.New(slog.NewTextHandler(io.Discard, nil)))
	file := func(module, version, name string) string {
		path := filepath.Join(p.PluginsDir(), module, version, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	bin := filepath.Join(p.RuntimeDir(), "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	links := map[string]string{
		"tsame":    file("same", "1.0.0", "tsame"),
		"tupdated": file("updated", "1.0.0", "tupdated"),
		"tgone":    file("gone", "1.0.0", "tgone"),
		"tmoved":   file("first", "1.0.0", "tmoved"),
		"tmissing": file("missing", "1.0.0", "tmissing"),
	}
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	keep := map[string]string{
		"tsame":    links["tsame"],
		"tupdated": file("updated", "2.0.0", "tupdated"),
		"tmoved":   file("second", "1.0.0", "tmoved"),
		"tmissing": filepath.Join(p.PluginsDir(), "missing", "2.0.0", "tmissing"),
	}
	b.sweep(keep)
	for name, want := range map[string]string{"tsame": keep["tsame"], "tupdated": keep["tupdated"]} {
		if got, err := os.Readlink(filepath.Join(bin, name)); err != nil || got != want {
			t.Errorf("%s -> %q, %v; want %s", name, got, err, want)
		}
	}
	for _, name := range []string{"tgone", "tmoved", "tmissing"} {
		if _, err := os.Lstat(filepath.Join(bin, name)); !os.IsNotExist(err) {
			t.Errorf("%s kept: %v", name, err)
		}
	}
}

// The link of an enabled core module survives a handoff restart of the
// daemon, before its next life serves, pointing at the file of its version;
// a daemon started with modules off removes it.
func TestDaemonRestartKeepsTheLinkOfAnEnabledModule(t *testing.T) {
	t.Parallel()
	base := testutil.ShortDir(t)
	p := paths.New(base)
	storetest.Seed(t, p.DB())
	mod, exeDir := writeBundledFakeModule(t, "")
	first := startModuleDaemon(t, base, exeDir, Options{})
	waitAnswer(t, p.Socket(), "GET", "/api/fake/ping", 200, `"caller":"operator"`)
	link := filepath.Join(p.RuntimeDir(), "bin", "tfake")
	target := waitLink(t, link)
	if err := os.WriteFile(p.HandoffMarker(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	first.stop()

	// The module cannot serve during the next daemon's life.
	if err := os.WriteFile(mod.block, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	second := startModuleDaemon(t, base, exeDir, Options{})
	if got, err := os.Readlink(link); err != nil || got != target {
		t.Fatalf("after a restart tfake -> %q, %v; want %s", got, err, target)
	}
	second.stop()

	startModuleDaemon(t, base, exeDir, Options{Modules: "off"})
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatalf("modules off kept the link: %v", err)
	}
}

// A daemon start over the same base starts an unchanged core module once,
// and after an update (a new version beside the daemon) spawns only the new
// version: the installed old version is never started.
func TestDaemonStartRunsOneLifeOfACoreModule(t *testing.T) {
	t.Parallel()
	base := testutil.ShortDir(t)
	p := paths.New(base)
	storetest.Seed(t, p.DB())
	mod, exeDir := writeBundledFakeModule(t, "")
	exe := filepath.Join(exeDir, "tariboy-module-fake")
	original, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	// Each executable records its build when it is spawned, before anything
	// else, so a life that is stopped at once still shows.
	build := func(name string) {
		t.Helper()
		script := strings.Replace(string(original), "#!/bin/sh\n", "#!/bin/sh\n[ \"$1\" = manifest ] || echo 'spawn "+name+"' >> '"+mod.log+"'\n", 1)
		if err := os.WriteFile(exe, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	run := func(what string, want []string) {
		t.Helper()
		before := len(mod.records(t))
		d := startModuleDaemon(t, base, exeDir, Options{})
		waitAnswer(t, p.Socket(), "GET", "/api/fake/ping", 200, `"caller":"operator"`)
		time.Sleep(500 * time.Millisecond)
		d.stop()
		got := mod.records(t)[before:]
		var lives []string
		for _, r := range got {
			switch {
			case strings.HasPrefix(r, "spawn "), strings.HasPrefix(r, "hook module.stop"):
				lives = append(lives, r)
			}
		}
		if !slices.Equal(lives, want) {
			t.Fatalf("%s: module records %v, want %v", what, got, want)
		}
	}
	build("1.0.0")
	// One life per daemon, ended by the daemon's own stop.
	run("first start", []string{"spawn 1.0.0", "hook module.stop stop"})
	run("unchanged restart", []string{"spawn 1.0.0", "hook module.stop stop"})

	manifestPath := filepath.Join(filepath.Dir(mod.dir), "bundled.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, []byte(strings.Replace(string(raw), `"version": "1.0.0"`, `"version": "1.1.0"`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	build("1.1.0")
	run("update", []string{"spawn 1.1.0", "hook module.stop stop"})
}

// waitLink waits for the program link of a module that serves and returns
// its target: the core links the program right after it activates the
// module, so an answer of the module can come first.
func waitLink(t *testing.T, link string) string {
	t.Helper()
	var target string
	if !testutil.WaitFor(10*time.Second, func() bool {
		var err error
		target, err = os.Readlink(link)
		return err == nil
	}) {
		t.Fatalf("the serving module's program %s was never linked", link)
	}
	return target
}

// link and unlink check the program name themselves: a name with a path
// separator or "..", which the manifest check already refuses, never reaches
// a file outside <runtime>/bin.
func TestAgentBinsRefuseUnsafeNames(t *testing.T) {
	t.Parallel()
	base := testutil.ShortDir(t)
	p := paths.New(base)
	b := newAgentBins(p, slog.New(slog.NewTextHandler(io.Discard, nil)))
	target := filepath.Join(p.PluginsDir(), "mod", "1.0.0", "tmod")
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	// A module link one level above <runtime>/bin, which unlink("../victim")
	// would reach without the check.
	victim := filepath.Join(p.RuntimeDir(), "victim")
	if err := os.MkdirAll(p.RuntimeDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, victim); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"../victim", "..", ".", "a/b", "", "/tmp/x", "UPPER"} {
		if err := b.link(name, target); err == nil {
			t.Errorf("link(%q) = nil, want a refusal", name)
		}
		if err := b.unlink(name); err == nil {
			t.Errorf("unlink(%q) = nil, want a refusal", name)
		}
	}
	if _, err := os.Lstat(victim); err != nil {
		t.Fatalf("a link outside <runtime>/bin was removed: %v", err)
	}
}

// writeBundledModule writes an executable tariboy-module-<name> that prints
// its manifest; requires names modules it requires.
func writeBundledModule(t *testing.T, dir, name string, requires ...string) {
	t.Helper()
	req := ""
	for i, r := range requires {
		if i > 0 {
			req += ","
		}
		req += `"` + r + `":">=0.0.0"`
	}
	exec := "tariboy-module-" + name
	manifest := `{"name":"` + name + `","version":"1.0.0","protocol_version":2,"exec":"` + exec + `","requires":{"modules":{` + req + `}}}`
	script := "#!/bin/sh\ncat <<'EOF'\n" + manifest + "\nEOF\n"
	if err := os.WriteFile(filepath.Join(dir, exec), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
}

// A bundled module that requires another installs whatever the directory
// order: it is retried after the module it requires.
func TestEnsureBundledRetriesRequiredModules(t *testing.T) {
	t.Parallel()
	exeDir := t.TempDir()
	writeBundledModule(t, exeDir, "alpha", "beta") // listed first, requires beta
	writeBundledModule(t, exeDir, "beta", "gamma")
	writeBundledModule(t, exeDir, "gamma")
	writeBundledModule(t, exeDir, "delta", "missing") // never installable
	st := storetest.Open(t)
	ps := plugins.NewStore(st, nil)
	host := plugins.NewHost(plugins.HostConfig{
		Store: ps, Tokens: plugins.NewTokenRegistry(nil), PluginsDir: filepath.Join(t.TempDir(), "plugins"),
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), ModulesOff: true,
	})
	proc := &process{log: slog.New(slog.NewTextHandler(io.Discard, nil)), exeDir: exeDir}
	ensureBundled(context.Background(), proc, host)
	for _, name := range []string{"alpha", "beta", "gamma"} {
		if _, ok, err := ps.Get(name); err != nil || !ok {
			t.Errorf("%s not installed: ok=%v err=%v", name, ok, err)
		}
	}
	if _, ok, _ := ps.Get("delta"); ok {
		t.Error("delta installed without its required module")
	}
}

// Leftover siblings from another version never stop the daemon: one whose
// manifest requires a newer core, one that prints garbage and one that hangs
// past the manifest timeout are logged and skipped, and a good sibling beside
// them is still installed.
func TestEnsureBundledSkipsStaleAndBrokenSiblings(t *testing.T) {
	t.Parallel()
	exeDir := t.TempDir()
	writeBundledModule(t, exeDir, "good")
	script := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(exeDir, "tariboy-module-"+name), []byte("#!/bin/sh\n"+body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	script("newer", `echo '{"name":"newer","version":"1.0.0","protocol_version":2,"exec":"tariboy-module-newer","requires":{"core":">=999.0.0"}}'`+"\n")
	script("garbage", "echo 'not json'\n")
	script("hangs", "exec sleep 30\n")
	st := storetest.Open(t)
	ps := plugins.NewStore(st, nil)
	host := plugins.NewHost(plugins.HostConfig{
		Store: ps, Tokens: plugins.NewTokenRegistry(nil), PluginsDir: filepath.Join(t.TempDir(), "plugins"),
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), ModulesOff: true, CoreVersion: "0.116.0",
	})
	proc := &process{log: slog.New(slog.NewTextHandler(io.Discard, nil)), exeDir: exeDir}
	ensureBundled(context.Background(), proc, host)
	if _, ok, err := ps.Get("good"); err != nil || !ok {
		t.Fatalf("good sibling not installed: ok=%v err=%v", ok, err)
	}
	for _, name := range []string{"newer", "garbage", "hangs"} {
		if _, ok, _ := ps.Get(name); ok {
			t.Errorf("%s was installed", name)
		}
	}
}
