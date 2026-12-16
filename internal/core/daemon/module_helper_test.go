package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/testutil"
)

// Environment of the fake protocol 2 module the test binary turns into.
const (
	fakeModuleEnv = "TARIBOY_FAKE_MODULE"
	// fakeModuleLogEnv names the file the module appends "start <pid>",
	// "hook <name> <reason>" and "signal TERM" to.
	fakeModuleLogEnv = "TARIBOY_FAKE_MODULE_LOG"
	// fakeModuleTokenEnv names the file the module writes the token of its
	// life to, so a test can call the daemon as the module.
	fakeModuleTokenEnv = "TARIBOY_FAKE_MODULE_TOKEN"
)

// fakeModuleMain uses protocol 2 except for the protocol 1 mail source.
// It prints its handshake and serves
// /health, /commands/... and /tools/... (answering with its pid and the
// identity it was given) and /hooks/... on the assigned socket.
func fakeModuleMain() {
	name := os.Getenv("TARIBOY_MODULE_NAME")
	sock := os.Getenv("TARIBOY_MODULE_SOCKET")
	record := func(line string) {
		f, err := os.OpenFile(os.Getenv(fakeModuleLogEnv), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return
		}
		fmt.Fprintln(f, line)
		f.Close()
	}
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM)
	go func() {
		<-sigs
		record("signal TERM")
		os.Exit(0)
	}()
	_ = os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		os.Exit(1)
	}
	record(fmt.Sprintf("start %d", os.Getpid()))
	if path := os.Getenv(fakeModuleTokenEnv); path != "" {
		_ = os.WriteFile(path+".tmp", []byte(os.Getenv("TARIBOY_MODULE_TOKEN")), 0o600)
		_ = os.Rename(path+".tmp", path)
	}
	protocol := 2
	if name == "mail-source" {
		protocol = 1
	}
	fmt.Printf(`{"name":%q,"version":"1.0.0","types":[],"protocol_version":%d,"socket":%q}`+"\n", name, protocol, sock)
	os.Stdout.Sync()
	answer := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{
			"path": r.URL.Path, "pid": os.Getpid(),
			"caller": r.Header.Get("X-Tariboy-Caller"), "agent": r.Header.Get("X-Tariboy-Agent"),
		}})
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })
	mux.HandleFunc("/commands/", answer)
	mux.HandleFunc("/tools/", answer)
	mux.HandleFunc("/hooks/", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		reason, _ := body["reason"].(string)
		record(strings.TrimSpace("hook " + strings.TrimPrefix(r.URL.Path, "/hooks/") + " " + reason))
		if r.URL.Path == "/hooks/maintenance.nightly" {
			_, _ = io.WriteString(w, `{"ok":true,"result":{"deleted":{"rows":4},"error":"partial cleanup"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"ok":true,"result":{}}`)
	})
	_ = http.Serve(ln, mux)
}

// fakeModuleManifest declares the operator command fake.ping (GET
// /api/fake/ping), the agent route POST /tools/fake/ping of capability fake
// and the module.stop hook. writeBundledFakeModule adds the agent program
// tfake, which only a core module may ship.
const fakeModuleManifest = `{
  "name": "fake", "version": "1.0.0", "protocol_version": 2, "exec": "run.sh",
  "capabilities": ["fake"],
  "api": {
    "commands": [{"path": "fake.ping", "summary": "Ping the fake module",
      "http": {"method": "GET", "path": "/api/fake/ping"},
      "result_schema": {"$ref": "#/components/schemas/FakePing"},
      "schemas": {"FakePing": {"type": "object"}}}],
    "groups": [{"path": "fake", "summary": "Fake module"}],
    "agent_routes": [{"method": "POST", "path": "/tools/fake/ping", "capability": "fake"}]
  },
  "hooks": ["module.stop"]
}`

// fakeModule is an installable package of the fake module. While the file
// block exists a new life exits before its handshake, so a test can hold the
// module down after killing it.
type fakeModule struct {
	dir, log, block, token string
}

func writeFakeModule(t *testing.T) fakeModule {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	m := fakeModule{dir: filepath.Join(work, "pkg"), log: filepath.Join(work, "module.log"), block: filepath.Join(work, "block"),
		token: filepath.Join(work, "token")}
	script := fmt.Sprintf("#!/bin/sh\n[ -e '%s' ] && exit 1\nexec env %s=module %s='%s' %s='%s' '%s'\n",
		m.block, fakeModuleEnv, fakeModuleLogEnv, m.log, fakeModuleTokenEnv, m.token, exe)
	for rel, body := range map[string]string{
		"module.json": fakeModuleManifest,
		"run.sh":      script,
		"bin/tfake":   "#!/bin/sh\necho fake\n",
	} {
		path := filepath.Join(m.dir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

// writeBundledFakeModule puts the fake module, with manifest
// (fakeModuleManifest when empty) and the agent program tfake, into a new
// directory as tariboy-module-fake: a core module that a daemon started with
// that directory as its executable directory discovers and installs. It
// returns the module and the directory.
func writeBundledFakeModule(t *testing.T, manifest string) (fakeModule, string) {
	t.Helper()
	m := writeFakeModule(t)
	if manifest == "" {
		manifest = fakeModuleManifest
	}
	bundled := strings.Replace(manifest, `"exec": "run.sh",`, `"exec": "tariboy-module-fake",`, 1)
	bundled = strings.Replace(bundled, `"hooks":`, `"agent_bins": [{"name": "tfake", "exec": "bin/tfake"}],
  "hooks":`, 1)
	if !strings.Contains(bundled, "tariboy-module-fake") || !strings.Contains(bundled, "tfake") {
		t.Fatal("fake manifest has no exec or hooks line to rewrite")
	}
	work := filepath.Dir(m.dir)
	manifestPath := filepath.Join(work, "bundled.json")
	exeDir := filepath.Join(work, "exe")
	script := "#!/bin/sh\nif [ \"$1\" = manifest ]; then cat '" + manifestPath + "'; exit 0; fi\nexec '" + filepath.Join(m.dir, "run.sh") + "'\n"
	for path, body := range map[string]string{
		manifestPath: bundled,
		filepath.Join(exeDir, "tariboy-module-fake"): script,
		filepath.Join(exeDir, "bin", "tfake"):        "#!/bin/sh\necho fake\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return m, exeDir
}

func (m fakeModule) records(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile(m.log)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

// kill holds the module down (block) and SIGKILLs its process.
func (m fakeModule) kill(t *testing.T, pid int) {
	t.Helper()
	if err := os.WriteFile(m.block, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
}

// release lets the next life of the module start.
func (m fakeModule) release(t *testing.T) {
	t.Helper()
	if err := os.Remove(m.block); err != nil {
		t.Fatal(err)
	}
}

// unixCall sends one request over a unix socket and returns the status and
// the body.
func unixCall(t *testing.T, sock, method, path, body string) (int, string) {
	t.Helper()
	c := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		},
	}}
	req, err := http.NewRequest(method, "http://unix"+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

// waitAnswer waits until method path on sock answers status with a body that
// contains want, and returns the body.
func waitAnswer(t *testing.T, sock, method, path string, status int, want string) string {
	t.Helper()
	var code int
	var body string
	if !testutil.WaitFor(20*time.Second, func() bool {
		code, body = unixCall(t, sock, method, path, "")
		return code == status && strings.Contains(body, want)
	}) {
		t.Fatalf("%s %s = %d %s, want %d with %q", method, path, code, body, status, want)
	}
	return body
}

// pidOf reads the module pid from an answer of the fake module.
func pidOf(t *testing.T, body string) int {
	t.Helper()
	var env struct {
		Result struct {
			PID int `json:"pid"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &env); err != nil || env.Result.PID == 0 {
		t.Fatalf("no pid in %s: %v", body, err)
	}
	return env.Result.PID
}
