package daemon

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/paths"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
)

const publishGrant = "events.publish:module.counter.added"
const subscribeGrant = "events.subscribe:module.counter.added"
const snapshotGrant = "services.call:counter:counter.snapshot"

func examplePackage(t *testing.T, name, gates, version string) string {
	t.Helper()
	dir := t.TempDir()
	exe := filepath.Join(dir, name)
	args := []string{"build", "-o", exe}
	if gates != "" {
		// Replace only the entry point, wrapping the real handlers in fault injection.
		fixture, err := filepath.Abs("testdata/counter.go")
		if err != nil {
			t.Fatal(err)
		}
		overlay := filepath.Join(t.TempDir(), "overlay.json")
		data, _ := json.Marshal(map[string]any{"Replace": map[string]string{"main.go": fixture}})
		if err := os.WriteFile(overlay, data, 0600); err != nil {
			t.Fatal(err)
		}
		args = append(args, "-overlay", overlay, "-ldflags", "-X main.gates="+gates+" -X main.version="+version)
	}
	build := exec.Command("go", args...)
	build.Dir = "../../../sdk/examples/" + name
	build.Env = append(os.Environ(), "HOME="+testutil.RealHome(), "GOWORK=off")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v %s", name, err, out)
	}
	manifest, err := exec.Command(exe, "manifest").Output()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "module.json"), manifest, 0600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestIndependentModules(t *testing.T) {
	base := testutil.ShortDir(t)
	t.Setenv("TARIBOY_BASE_DIR", base)
	t.Setenv("TARIBOY_RUNTIME_DIR", testutil.ShortDir(t))
	p := paths.New(base)
	storetest.Seed(t, p.DB())
	gates := testutil.ShortDir(t)
	counter := examplePackage(t, "counter", gates, "1.0.0")
	next := examplePackage(t, "counter", "", "")
	mirror := examplePackage(t, "mirror", "", "")
	_, exe := writeBundledFakeModule(t, "")
	d := startModuleDaemon(t, base, exe, Options{})
	sock := p.Socket()
	sibling := pidOf(t, waitAnswer(t, sock, "GET", "/api/fake/ping", 200, "pid"))
	install := func(dir string, grants ...string) error {
		_, err := d.cl.Call("POST", moduleInstallPath, map[string]any{"path": dir, "grant": grants})
		return err
	}
	if err := install(counter, []string{}...); err == nil || !strings.Contains(err.Error(), "grant") {
		t.Fatalf("unapproved publisher: %v", err)
	}
	if err := install(counter, publishGrant); err != nil {
		t.Fatal(err)
	}
	if err := install(mirror, subscribeGrant); err == nil || !strings.Contains(err.Error(), "grant") {
		t.Fatalf("unapproved service: %v", err)
	}
	if err := install(mirror, subscribeGrant, snapshotGrant); err != nil {
		t.Fatal(err)
	}
	waitAnswer(t, sock, "GET", "/api/mirror/live", 200, `"count":0`)
	add := func() {
		t.Helper()
		if _, err := d.cl.Call("POST", "/api/counter/add", nil); err != nil {
			t.Fatal(err)
		}
	}
	add()
	waitAnswer(t, sock, "GET", "/api/mirror", 200, `"count":1`)
	waitGate(t, gates, "retried")
	waitAnswer(t, sock, "GET", "/api/mirror/live", 200, `"count":1`)
	updateDuringSnapshot(t, d, gates, next)
	if pidOf(t, waitAnswer(t, sock, "GET", "/api/fake/ping", 200, "pid")) != sibling {
		t.Fatal("unrelated module restarted")
	}
	change := func(action string) {
		t.Helper()
		if _, err := d.cl.Call("POST", moduleInstallPath+"/"+action, nil); err != nil {
			t.Fatal(err)
		}
	}
	change("counter/disable")
	waitAnswer(t, sock, "GET", "/api/agents", 200, "ok")
	waitAnswer(t, sock, "GET", "/api/mirror/live", 503, "module_unavailable")
	waitAnswer(t, sock, "GET", "/api/mirror", 200, `"count":1`)
	change("counter/enable")
	waitAnswer(t, sock, "GET", "/api/mirror/live", 200, `"count":1`)
	change("mirror/disable")
	add()
	waitAnswer(t, sock, "GET", "/api/counter/status", 200, `"published":2`)
	d.stop()
	expirePairEvents(t, p)
	d = startModuleDaemon(t, base, exe, Options{})
	change("mirror/enable")
	waitAnswer(t, sock, "GET", "/api/mirror/live", 200, `"count":2`)
	waitAnswer(t, sock, "GET", "/api/mirror", 200, `"count":2`)
	add()
	waitAnswer(t, sock, "GET", "/api/mirror", 200, `"count":3`)
	old := examplePackage(t, "counter", gates, "0.9.0")
	if err := install(old, publishGrant); err == nil || !strings.Contains(err.Error(), "0.9.0") {
		t.Fatalf("incompatible downgrade: %v", err)
	}
	waitAnswer(t, sock, "GET", "/api/mirror/live", 200, `"count":3`)
	private := examplePackage(t, "counter", gates, "1.2.0")
	if err := install(private, publishGrant); err != nil {
		t.Fatal(err)
	}
	waitAnswer(t, sock, "GET", "/api/counter/status", 200, `"count":3`)
	waitAnswer(t, sock, "GET", "/api/mirror/live", 503, "module_unavailable")
	for _, name := range []string{"counter", "mirror"} {
		for _, dir := range []string{filepath.Join(p.RuntimeDir(), "bin"), filepath.Join(os.Getenv("HOME"), ".local", "bin")} {
			if _, err := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(err) {
				t.Fatalf("unexpected link for %s: %v", name, err)
			}
		}
	}
}

func expirePairEvents(t *testing.T, p paths.Paths) {
	t.Helper()
	st, err := store.Open(p.DB())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var n int
	if err := st.DB.QueryRow("SELECT count(*) FROM module_events WHERE type='module.counter.added'").Scan(&n); err != nil || n != 2 {
		t.Fatalf("event count %d: %v", n, err)
	}
	if _, err := st.DB.Exec("DELETE FROM module_events"); err != nil {
		t.Fatal(err)
	}
}

func waitGate(t *testing.T, dir, name string) {
	t.Helper()
	if !testutil.WaitFor(10*time.Second, func() bool { _, err := os.Stat(filepath.Join(dir, name)); return err == nil }) {
		t.Fatalf("missing %s", name)
	}
}

func updateDuringSnapshot(t *testing.T, d *moduleDaemon, gates, next string) {
	t.Helper()
	block := filepath.Join(gates, "block")
	if err := os.WriteFile(block, nil, 0600); err != nil {
		t.Fatal(err)
	}
	answer := make(chan string, 1)
	go func() { _, body := unixCall(t, d.p.Socket(), "GET", "/api/mirror/live", ""); answer <- body }()
	waitGate(t, gates, "accepted")
	updated := make(chan error, 1)
	go func() {
		_, err := d.cl.Call("POST", moduleInstallPath, map[string]any{"path": next, "grant": []string{publishGrant}})
		updated <- err
	}()
	waitGate(t, gates, "stopping")
	if err := os.Remove(block); err != nil {
		t.Fatal(err)
	}
	if body := <-answer; !strings.Contains(body, `"count":1`) {
		t.Fatal(body)
	}
	if err := <-updated; err != nil {
		t.Fatal(err)
	}
	waitAnswer(t, d.p.Socket(), "GET", "/api/mirror/live", 200, `"count":1`)
}
