package moduleapi

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/plugins"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestComposeCallbacksRequirePrivateProvider(t *testing.T) {
	t.Parallel()
	reg := plugins.NewTokenRegistry(nil)
	const grant = modproto.PermComposeCallbacks
	trusted := callbackToken(t, reg, "compose", grant)
	missing := callbackToken(t, reg, "compose")
	disk, err := reg.Mint(plugins.Identity{Name: "compose", Bundled: true, Protocol: 2, Permissions: []string{grant}})
	if err != nil {
		t.Fatal(err)
	}
	// Isolate dispatch from manifest admission, which already rejects this grant.
	other := readToken(t, reg, "images.latest")
	id, _ := reg.Resolve(other)
	id.Permissions[0] = grant
	a := New(Config{Tokens: reg})
	defer a.StopOperations()
	private := a.PrivateHandler()
	for _, path := range []string{"compose/team/snapshot", "compose/setup/claim"} {
		check := func(h http.Handler, tok string, want int) {
			t.Helper()
			w := httptest.NewRecorder()
			h.ServeHTTP(w, callbackRequest(t, path, tok, "{}"))
			if w.Code != want {
				t.Fatalf("%s returned %d, want %d", path, w.Code, want)
			}
		}
		check(a, trusted, 404)
		check(private, disk, 403)
		check(private, other, 403)
		check(private, missing, 403)
		check(private, trusted, 503) // trusted, but no service configured
		revoked := callbackToken(t, reg, "compose", grant)
		reg.Revoke(revoked)
		check(private, revoked, 401)
	}
}
