package daemon

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
)

// postAs sends body to path on the daemon socket with token and returns the
// status and the body.
func postAs(t *testing.T, sock, path, token, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest("POST", "http://unix"+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := unixClient(sock).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

// TestDaemonRefusesAModuleALetterKindItDoesNotOwn: an installed module that
// holds mail.send may not send task.question, the kind of the embedded tasks
// module, or budget.warn, a kind of the core, through the module API or the
// plugin mail route of a started daemon; a kind nobody declares passes.
func TestDaemonRefusesAModuleALetterKindItDoesNotOwn(t *testing.T) {
	t.Parallel()
	base := testutil.ShortDir(t)
	p := paths.New(base)
	storetest.Seed(t, p.DB())
	mod := writeFakeModule(t)
	manifest := strings.Replace(fakeModuleManifest, `"capabilities": ["fake"],`,
		`"capabilities": ["fake"], "permissions": ["mail.send"], "mail": {"send": true},`, 1)
	if manifest == fakeModuleManifest {
		t.Fatal("fake manifest has no capabilities line to extend")
	}
	if err := os.WriteFile(filepath.Join(mod.dir, "plugin.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	d := startModuleDaemon(t, base, "", Options{})
	if _, err := d.cl.Call("POST", "/api/plugins", map[string]any{"path": mod.dir}); err != nil {
		t.Fatal(err)
	}
	sock := p.Socket()
	waitAnswer(t, sock, "GET", "/api/fake/ping", 200, "operator")
	var token string
	if !testutil.WaitFor(10*time.Second, func() bool {
		raw, err := os.ReadFile(mod.token)
		token = string(raw)
		return err == nil && token != ""
	}) {
		t.Fatal("the fake module never wrote its token")
	}
	to := "user:" + tasks.DefaultCustomerLogin
	letter := func(kind string) string { return `{"to":"` + to + `","text":"x","notice":true,"kind":"` + kind + `"}` }
	for _, route := range []struct{ path, role string }{
		{"/api/module/v1/mail/send", "module"}, {"/api/plugin/mail", "plugin"},
	} {
		for kind, owner := range map[string]string{"task.question": "tasks", "budget.warn": "the core"} {
			code, body := postAs(t, sock, route.path, token, letter(kind))
			want := route.role + " fake may not send letters of kind " + kind + ": it belongs to " + owner
			if code != http.StatusForbidden || !strings.Contains(body, `"code":"forbidden"`) || !strings.Contains(body, want) {
				t.Errorf("%s of kind %s = %d %s; want 403 forbidden %q", route.path, kind, code, body, want)
			}
		}
		if code, body := postAs(t, sock, route.path, token, letter("fake.note")); code != http.StatusOK {
			t.Errorf("%s of kind fake.note = %d %s; want 200", route.path, code, body)
		}
	}
}
