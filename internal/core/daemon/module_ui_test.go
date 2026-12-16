package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/modulemanifest"
	"github.com/alekzonder/tariboy/internal/testutil"
)

const uiActions = "/api/module-ui/actions"

func checkUIPost(t *testing.T, sock, path, body string, status int, want string) {
	t.Helper()
	if code, raw := unixCall(t, sock, "POST", path, body); code != status || !strings.Contains(raw, want) {
		t.Fatalf("%s = %d %s, want %d with %q", path, code, raw, status, want)
	}
}

func TestModuleUIRoutes(t *testing.T) {
	d := startTasksAtReady(t, newModuleBase(t), t.TempDir(), Options{})
	defer d.stop()
	sock := d.p.Socket()
	waitAnswer(t, sock, "GET", "/api/module-ui", 200, `"result":[]`)
	checkUIPost(t, sock, uiActions, `{"module":"demo","screen":"info","action":"show","revision":"v1"}`, 503, `"code":"module_unavailable"`)
	checkUIPost(t, sock, uiActions, `{"module":"demo","screen":"info","action":"show","revision":"v1","url":"other"}`, 400, `"code":"invalid_param"`)
}

func greeterPackage(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	exe := filepath.Join(dir, "greeter")
	build := exec.Command("go", "build", "-o", exe, "./examples/greeter")
	build.Dir = filepath.Join(tasksBuildDir, "../../../sdk")
	build.Env = append(os.Environ(), "HOME="+testutil.RealHome(), "GOWORK=off")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build greeter: %v\n%s", err, out)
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

func greeterRevision(t *testing.T, sock string) string {
	t.Helper()
	raw := waitAnswer(t, sock, "GET", "/api/module-ui", 200, `"module":"greeter"`)
	var env struct {
		Result []modulemanifest.UIRegistration
	}
	if err := json.Unmarshal([]byte(raw), &env); err != nil || len(env.Result) != 1 || env.Result[0].Revision == "" || len(env.Result[0].UI.Screens) != 3 {
		t.Fatalf("greeter registration: %s (%v)", raw, err)
	}
	return env.Result[0].Revision
}

// The daemon helper sets the isolated process environment.
func TestModuleUIGreeter(t *testing.T) {
	dir := greeterPackage(t)
	d := startTasksAtReady(t, newModuleBase(t), t.TempDir(), Options{})
	defer d.stop()
	sock := d.p.Socket()
	checkUIPost(t, sock, "/api/modules", fmt.Sprintf(`{"path":%q}`, dir), 403, `"code":"permission_denied"`)
	waitAnswer(t, sock, "GET", "/api/module-ui", 200, `"result":[]`)
	checkUIPost(t, sock, "/api/modules", fmt.Sprintf(`{"path":%q,"grant":["ui.display"]}`, dir), 200, `"installed":true`)
	rev := greeterRevision(t, sock)
	page := func(revision string) string {
		return fmt.Sprintf(`{"module":"greeter","revision":%q,"screen":"greeting","action":"show"}`, revision)
	}
	checkUIPost(t, sock, uiActions, page(rev), 200, `"message":"Hello"`)
	d.createAgent(t, "worker", "context")
	checkUIPost(t, sock, uiActions, fmt.Sprintf(`{"module":"greeter","revision":%q,"screen":"welcome","action":"greet","agent":"worker"}`, rev), 200, `"value":"worker"`)
	checkUIPost(t, sock, uiActions, fmt.Sprintf(`{"module":"greeter","revision":%q,"screen":"preferences","action":"save","fields":{"text":"Bonjour"}}`, rev), 200, `"message":"Greeting saved"`)
	checkUIPost(t, sock, "/api/modules/greeter/disable", "", 200, `"ok":true`)
	waitAnswer(t, sock, "GET", "/api/module-ui", 200, `"result":[]`)
	checkUIPost(t, sock, uiActions, page(rev), 503, `"code":"module_unavailable"`)
	checkUIPost(t, sock, "/api/modules/greeter/enable", "", 200, `"ok":true`)
	next := greeterRevision(t, sock)
	if next == rev {
		t.Fatal("reused registration")
	}
	checkUIPost(t, sock, uiActions, page(rev), 503, `"code":"module_unavailable"`)
	checkUIPost(t, sock, uiActions, page(next), 200, `"message":"Bonjour"`)
}
