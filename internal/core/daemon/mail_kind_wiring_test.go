package daemon

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/paths"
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
// holds mail.send may not send task.question, the kind of the installed Tasks
// module, or budget.warn, a kind of the core, through the module API or the
// module mail route of a started daemon; a kind nobody declares passes.
func TestDaemonRefusesAModuleALetterKindItDoesNotOwn(t *testing.T) {
	base := testutil.ShortDir(t)
	p := paths.New(base)
	storetest.Seed(t, p.DB())
	mod := writeFakeModule(t)
	manifest := strings.Replace(fakeModuleManifest, `"capabilities": ["fake"],`,
		`"capabilities": ["fake"], "permissions": ["mail.send"], "mail": {"send": true},`, 1)
	if manifest == fakeModuleManifest {
		t.Fatal("fake manifest has no capabilities line to extend")
	}
	if err := os.WriteFile(filepath.Join(mod.dir, "module.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	d := startTasksDaemon(t, base, Options{})
	sock := d.p.Socket()
	install := func(m fakeModule) string {
		t.Helper()
		if _, err := d.cl.Call("POST", "/api/modules", map[string]any{"path": m.dir}); err != nil {
			t.Fatal(err)
		}
		var token string
		if !testutil.WaitFor(10*time.Second, func() bool {
			raw, err := os.ReadFile(m.token)
			token = string(raw)
			return err == nil && token != ""
		}) {
			t.Fatal("the fake module never wrote its token")
		}
		return token
	}
	source := writeFakeModule(t)
	const v1 = `{"name":"mail-source","version":"1.0.0","protocol_version":1,"types":["mail-source"],"mail":{"send":true},"exec":"run.sh"}`
	if err := os.WriteFile(filepath.Join(source.dir, "module.json"), []byte(v1), 0o600); err != nil {
		t.Fatal(err)
	}
	v1Token, v2Token := install(source), install(mod)
	to := "user:" + tasks.DefaultCustomerLogin
	letter := func(kind string) string { return `{"to":"` + to + `","text":"x","notice":true,"kind":"` + kind + `"}` }
	for _, tc := range []struct{ route, name, token, wrong, rejection string }{
		{"/api/module/v1/mail/send", "fake", v2Token, v1Token, "module mail-source is not a protocol 2 module"},
		{"/api/module/mail", "mail-source", v1Token, v2Token, "module fake is not a protocol 1 module"},
	} {
		route, token := tc.route, tc.token
		if code, body := postAs(t, sock, route, tc.wrong, letter("fake.note")); code != http.StatusForbidden || !strings.Contains(body, tc.rejection) {
			t.Errorf("%s with wrong protocol = %d %s; want 403 %q", route, code, body, tc.rejection)
		}
		for kind, owner := range map[string]string{"task.question": "tasks", "budget.warn": "the core"} {
			code, body := postAs(t, sock, route, token, letter(kind))
			want := "module " + tc.name + " may not send letters of kind " + kind + ": it belongs to " + owner
			if code != http.StatusForbidden || !strings.Contains(body, `"code":"forbidden"`) || !strings.Contains(body, want) {
				t.Errorf("%s of kind %s = %d %s; want 403 forbidden %q", route, kind, code, body, want)
			}
		}
		if code, body := postAs(t, sock, route, token, letter("fake.note")); code != http.StatusOK {
			t.Errorf("%s of kind fake.note = %d %s; want 200", route, code, body)
		}
	}
}
