package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/cli"
	"github.com/alekzonder/tariboy/internal/compose"
	"github.com/alekzonder/tariboy/internal/modulemanifest"
	"github.com/alekzonder/tariboy/internal/modules/scripts"
	"github.com/alekzonder/tariboy/internal/modules/stores"
	tasksmodule "github.com/alekzonder/tariboy/internal/modules/tasks"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/version"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// installScriptsModule installs the bundled scripts module's manifest as the
// active version under the modules directory of the isolated base, as the
// daemon does on its first start; the module executable itself is not needed
// to list its commands.
func installScriptsModule(t *testing.T) {
	t.Helper()
	installModuleManifest(t, scripts.Manifest(version.Version))
}

func installModuleManifest(t *testing.T, m modproto.Manifest) {
	t.Helper()
	p, err := paths.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(p.ModulesDir(), m.Name)
	if err := os.MkdirAll(filepath.Join(dir, m.Version), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, m.Version, "module.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "active-version"), []byte(m.Version+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The script commands come from the installed scripts module: help lists
// them while the daemon is down, and lists none without the module or with
// modules off.
func TestHelpListsInstalledModuleCommands(t *testing.T) {
	isolate(t)
	group := "\n  script "
	if out, _, _ := runCLI(t, "--help"); strings.Contains(out, group) {
		t.Fatalf("help without the module lists scripts:\n%s", out)
	}
	installScriptsModule(t)
	if out, errOut, _ := runCLI(t, "--help"); !strings.Contains(out, group+"          Manage agent background scripts") || errOut != "" {
		t.Fatalf("help with the module = %q %q", out, errOut)
	}
	out, errOut, code := runCLI(t, "script", "--help")
	if code != 0 || !strings.Contains(out, "run") || !strings.Contains(out, "schedule") || errOut != "" {
		t.Fatalf("script --help = %d %q %q", code, out, errOut)
	}
	t.Setenv("TARIBOY_MODULES", "off")
	if out, _, _ := runCLI(t, "--help"); strings.Contains(out, group) {
		t.Fatalf("help with modules off lists scripts:\n%s", out)
	}
}

// Sequential because isolate changes the environment.
func TestInstalledTasksCommands(t *testing.T) {
	isolate(t)
	installModuleManifest(t, tasksmodule.ProcessManifest(version.Version))
	installScriptsModule(t)
	for _, group := range []string{"tasks", "workflow", "script"} {
		out, errOut, code := runCLI(t, group, "--help")
		if code != 0 || errOut != "" || out == "" {
			t.Errorf("%s help: exit %d, stderr %q, stdout %.180q", group, code, errOut, out)
		}
	}
}

// The CLI registers the tasks group before discovery. Help lists it with no
// installed module and with modules off, and its commands stay CLI-hidden.
func TestHelpListsTheTasksModuleGroup(t *testing.T) {
	isolate(t)
	group := "\n  tasks            Manage native Tariboy tasks"
	for _, modules := range []string{"", "off"} {
		t.Setenv("TARIBOY_MODULES", modules)
		out, errOut, _ := runCLI(t, "--help")
		if !strings.Contains(out, group) || errOut != "" {
			t.Fatalf("help with modules %q = %q %q", modules, out, errOut)
		}
		if strings.Contains(out, "task-queues") {
			t.Fatalf("help with modules %q lists a CLI-hidden task command:\n%s", modules, out)
		}
	}
}

// Sequential because isolate changes the environment and Chdir changes the working directory.
func TestWorkflowVersionOffline(t *testing.T) {
	isolate(t)
	t.Chdir(t.TempDir())
	t.Setenv("TARIBOY_MODULES", "off")
	if err := os.WriteFile("Workflowfile.yaml", []byte("workflow_version: 1.2.3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "Workflowfile.yaml")
	if err := os.WriteFile(path, []byte("workflow_version: 4.5.6\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"get"}, "1.2.3\n"},
		{[]string{"update", "minor", "--path", path}, "4.6.0\n"},
		{[]string{"get", "--path", path}, "4.6.0\n"},
		{[]string{"update", "patch"}, "1.2.4\n"},
	} {
		out, errOut, code := runCLI(t, append([]string{"workflow", "version"}, tc.args...)...)
		if code != 0 || errOut != "" || out != tc.want {
			t.Fatalf("workflow version %v = %d %q %q, want %q", tc.args, code, out, errOut, tc.want)
		}
	}
	for _, modules := range []string{"", "off"} {
		t.Setenv("TARIBOY_MODULES", modules)
		out, errOut, code := runCLI(t, "workflow", "--help")
		for _, verb := range []string{"validate", "build", "ls", "inspect", "rm", "version"} {
			if code != 0 || errOut != "" || !strings.Contains(out, "\n  "+verb+" ") {
				t.Fatalf("workflow help with modules %q = %d %q %q", modules, code, out, errOut)
			}
		}
	}
}

// Sequential because the CLI reads its socket and working directory from the process.
func TestWorkflowBuildCLI(t *testing.T) {
	runtime := isolate(t)
	t.Setenv("TARIBOY_MODULES", "off")
	dir := t.TempDir()
	t.Chdir(dir)
	for _, tc := range []struct {
		name         string
		args         []string
		path, source string
		fail, detach bool
	}{
		{name: "follow", args: []string{"--path", "./demo", "--json"}, path: filepath.Join(dir, "demo")},
		{name: "detach", args: []string{"team/demo", "--detach"}, source: "team/demo", detach: true},
		{name: "failed", args: []string{"team/demo"}, source: "team/demo", fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ln, err := net.Listen("unix", filepath.Join(runtime, "tariboyd.sock"))
			if err != nil {
				t.Fatal(err)
			}
			srv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var result string
				switch r.Method + " " + r.URL.Path {
				case "POST /api/workflow-images/build":
					var body struct {
						Path, Source, Initiator string
						Detach, Wait            bool
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Initiator != "cli" || body.Path != tc.path || body.Source != tc.source || body.Detach || body.Wait {
						t.Errorf("post: %+v, %v", body, err)
					}
					result = `{"operation":{"id":7,"status":"running","title":"workflow build demo"}}`
				case "GET /api/operations/7/log":
					if tc.detach {
						t.Error("detached CLI followed log")
					}
					result = `{"content":"parse demo\n","finished":true}`
				case "GET /api/operations/7":
					result = `{"id":7,"status":"succeeded","workflow_result":{"name":"demo","version":"1.0.0","digest":"abc"}}`
					if tc.fail {
						result = `{"id":7,"status":"failed","error_code":"workflow_invalid","error_message":"bad workflow source"}`
					}
				default:
					http.NotFound(w, r)
					return
				}
				fmt.Fprintf(w, `{"ok":true,"result":%s}`, result)
			})}
			go func() { _ = srv.Serve(ln) }()
			defer srv.Close()
			out, stderr, code := runCLI(t, append([]string{"workflow", "build"}, tc.args...)...)
			switch {
			case tc.detach:
				if code != 0 || out != "operation: 7\n" || stderr != "" {
					t.Fatal(code, out, stderr)
				}
			case tc.fail:
				if code == 0 || out != "" || !strings.Contains(stderr, "parse demo\n") || !strings.Contains(stderr, "bad workflow source") {
					t.Fatal(code, out, stderr)
				}
			default:
				var result struct{ Name, Digest string }
				if code != 0 || json.Unmarshal([]byte(out), &result) != nil || result.Name != "demo" || result.Digest != "abc" || stderr != "operation 7: workflow build demo\nparse demo\n" {
					t.Fatal(code, out, stderr)
				}
			}
		})
	}
}

// Sequential because isolate changes the environment.
func TestStoresModuleCommandsOffline(t *testing.T) {
	isolate(t)
	for _, state := range []string{"before installation", "installed", "off"} {
		switch state {
		case "installed":
			installModuleManifest(t, stores.New(version.Version, t.TempDir()).FullManifest())
		case "off":
			t.Setenv("TARIBOY_MODULES", "off")
		}
		out, stderr, code := runCLI(t, "store", "--help")
		for _, verb := range []string{"add", "auto", "list", "ref", "refresh", "remove", "show"} {
			if code != 0 || stderr != "" || !strings.Contains(out, "  "+verb+" ") {
				t.Fatalf("%s: exit %d %q %q", state, code, out, stderr)
			}
		}
	}
}

// Sequential because isolate changes the environment.
func TestStoreCLISelectionAndRefReset(t *testing.T) {
	runtime := isolate(t)
	ln, err := net.Listen("unix", filepath.Join(runtime, "tariboyd.sock"))
	if err != nil {
		t.Fatal(err)
	}
	srv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		raw, _ := json.Marshal(body)
		want := map[string]string{
			"POST /api/stores/team/auto": `{"image":["one","two"],"interval":45}`,
			"POST /api/stores/team/ref":  `{"ref":""}`,
		}
		if key := r.Method + " " + r.URL.Path; string(raw) != want[key] {
			t.Errorf("%s: %s, want %s", key, raw, want[key])
		}
		fmt.Fprint(w, `{"ok":true,"result":{}}`)
	})}
	go srv.Serve(ln)
	defer srv.Close()
	for _, args := range [][]string{{"store", "auto", "team", "--interval", "45", "--image", "one", "--image", "two"}, {"store", "ref", "team", ""}} {
		if _, stderr, code := runCLI(t, args...); code != 0 || stderr != "" {
			t.Fatalf("%q: exit %d %q", args, code, stderr)
		}
	}
}

// Sequential because isolate changes the environment.
func TestExternalModuleDiscovery(t *testing.T) {
	runtime := isolate(t)
	t.Setenv("TARIBOY_MODULES", "")
	socket := filepath.Join(runtime, "selected.sock")
	m := modproto.Manifest{Name: "weather", Version: "1.0", ProtocolVersion: modproto.ProtocolV2, Exec: "weather",
		API: modproto.API{Groups: []modproto.Group{{Path: "sky", Summary: "Weather data"}}, Commands: []modproto.Command{{
			Path: "sky.now", Summary: "Current weather", Args: []modproto.Arg{{Name: "city", Type: "string", Required: true}},
			HTTP: &modproto.HTTPRoute{Method: "GET", Path: "/api/local/{city}"}, ResultSchema: map[string]any{"$ref": "#/components/schemas/Weather"},
		}}}}
	extension := m.API.Commands[0]
	extension.Path, extension.Summary = "agent.weather", "Agent forecast"
	extension.HTTP = &modproto.HTTPRoute{Method: "GET", Path: "/api/forecast/{city}"}
	m.API.Commands = append(m.API.Commands, extension)
	installModuleManifest(t, m)
	if out, stderr, code := runCLI(t, "agent", "--help"); code != 0 || !strings.Contains(out, "Agent forecast") {
		t.Errorf("offline group help missing extension: %d %q", code, stderr)
	}
	m.API.Commands[0].HTTP.Path = "/api/sky/{city}"
	if out, stderr, code := runCLI(t, "sky", "now", "--help"); code != 0 || !strings.Contains(out, "Current weather") {
		t.Fatalf("offline help: %d %q %q", code, out, stderr)
	}
	if _, stderr, code := runCLI(t, "sky", "now", "Paris"); code != 2 || !strings.Contains(stderr, "not running") {
		t.Fatalf("offline invoke: %d %q", code, stderr)
	}
	check := func(code int, want string, args ...string) {
		t.Helper()
		out, stderr, got := runCLI(t, append([]string{"--socket", socket}, args...)...)
		if got != code || !strings.Contains(out+stderr, want) {
			t.Errorf("%v: exit %d, stdout %.180q, stderr %.180q", args, got, out, stderr)
		}
	}
	check(2, "unknown command", "sky", "now", "--help")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var disabled atomic.Bool
	var calls atomic.Int32
	srv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/module-contributions":
			if disabled.Load() {
				fmt.Fprint(w, `{"ok":true,"result":{}}`)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"command_sets": []modulemanifest.CommandSet{
				{Name: m.Name, Groups: m.API.Groups, Commands: m.API.Commands},
			}}})
		case "GET /api/sky/Paris":
			calls.Add(1)
			fmt.Fprint(w, `{"ok":true,"result":{"forecast":"sunny"}}`)
		case "GET /api/sky/down":
			w.WriteHeader(503)
			fmt.Fprint(w, `{"ok":false,"error":{"code":"module_unavailable","message":"weather unavailable"}}`)
		default:
			t.Errorf("unexpected request %s", r.URL)
		}
	})}
	go srv.Serve(ln)
	defer srv.Close()
	check(0, "Weather data", "--help")
	check(0, "Agent forecast", "agent", "--help")
	check(0, "Agent forecast", "agent")
	check(0, "Current weather", "sky", "now", "--help")
	check(2, "city", "sky", "now")
	check(0, "sunny", "sky", "now", "Paris")
	check(1, "module_unavailable", "sky", "now", "down")
	disabled.Store(true)
	check(2, "unknown command", "sky", "now", "Paris")
	disabled.Store(false)
	check(0, "sunny", "sky", "now", "Paris")
	if calls.Load() != 2 {
		t.Fatalf("calls = %d", calls.Load())
	}
}

// Sequential because isolate changes the environment.
func TestBoundedDiscoverySkipsCore(t *testing.T) {
	t.Setenv("TARIBOY_MODULES", "")
	socket := filepath.Join(isolate(t), "selected.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	srv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
			t.Error("discovery did not cancel")
		}
	})}
	go srv.Serve(ln)
	defer srv.Close()
	if _, _, code := runCLI(t, "--socket", socket, "daemon", "stop", "--help"); code != 0 || requests.Load() != 0 {
		t.Fatal("core command performed discovery")
	}
	if _, _, code := runCLI(t, "--socket", socket, "--help"); code != 0 || requests.Load() != 1 {
		t.Fatal("root help failed to discover")
	}
}

func TestBundledNamesReservedOnRegistrationFailure(t *testing.T) {
	t.Parallel()
	reg := cli.BuildRegistry(cli.RegistryHandlers{Push: registryPush, Pull: registryPull, Login: registryLogin, Compose: compose.Local})
	var warnings strings.Builder
	registerBundledModules(reg, &warnings)
	reserved := registerBundledModules(reg, &warnings)
	if warnings.Len() == 0 || !slices.Equal(reserved, []string{"tasks", "assessments", "stores", "compose"}) {
		t.Fatalf("reserved %v, warnings %q", reserved, warnings.String())
	}
}

func TestDiscoverExtensionOfExistingGroup(t *testing.T) {
	t.Parallel()
	reg := cli.BuildRegistry(cli.RegistryHandlers{Push: registryPush, Pull: registryPull, Login: registryLogin, Compose: compose.Local})
	if isCoreCommand(reg, []string{"agent", "weather"}) {
		t.Fatal("unknown verb must discover")
	}
}
