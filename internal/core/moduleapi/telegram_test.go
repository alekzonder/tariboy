package moduleapi

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/modulehost"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestTelegramCommand(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	tok := callbackToken(t, reg, "telegram", modproto.PermTelegramCallbacks)
	missing := callbackToken(t, reg, "telegram")
	calls := 0
	a := New(Config{Tokens: reg, TelegramCommand: func(w http.ResponseWriter, r *http.Request, cmd modproto.TelegramCommand) {
		calls++
		if cmd.Command == "loop.interval" {
			if cmd.Params["value"] != int64(9007199254740993) {
				t.Errorf("rounded value %v", cmd.Params["value"])
			}
		} else if cmd.Command != "agent.run" || cmd.Params["name"] != "one" || cmd.Params["image"] != "basic:latest" {
			t.Fatalf("unexpected command %+v", cmd)
		}
		w.WriteHeader(http.StatusAccepted)
	}})
	defer a.StopOperations()
	check := func(h http.Handler, token, body string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, callbackRequest(t, "telegram/command", token, body))
		if w.Code != want {
			t.Fatalf("%s got %d %s, want %d", body, w.Code, w.Body.String(), want)
		}
	}
	const valid = `{"command":"agent.run","params":{"name":"one","image":"basic:latest"}}`
	private := a.PrivateHandler()
	check(a, tok, valid, 404)
	check(private, missing, valid, 403)
	for _, body := range []string{
		`{"command":"agent.run","params":{"name":true,"image":"basic:latest"}}`,
		`{"command":"agent.interactive","params":{"name":"one","value":"true"}}`,
		`{"command":"loop.interval","params":{"name":"one","value":2.5}}`,
		`{"command":"tasks.update","params":{"key":"K-1","revision":"1"}}`,
		`{"command":"agent.rm","params":{"name":"one"}}`,
		`{"command":"agent.run","params":{"name":"one","image":"basic:latest","env":{"x":"y"}}}`,
		`{"command":"tasks.update","params":{"key":"K-1","revision":1,"title":"edit"}}`,
		`{"command":"agent.ps","params":{},"path":"/api/agents"}`,
		`{"command":"agent.ps"}`,
		`{"command":"agent.ps","params":null}`,
	} {
		check(private, tok, body, 400)
	}
	check(private, tok, valid, 202)
	check(private, tok, `{"command":"loop.interval","params":{"name":"one","value":9007199254740993}}`, 202)
	check(private, tok, `{"command":"tasks.update","params":{"key":"K-1","revision":9007199254740993}}`, 400)
	check(private, tok, `{"command":"loop.interval","params":{"name":"one","value":-9223372036854775809}}`, 400)
	// Simulate a lost grant between authentication and dispatch.
	id, _ := reg.Resolve(missing)
	w := httptest.NewRecorder()
	a.telegramCommand(w, callbackRequest(t, "telegram/command", missing, valid), id)
	if w.Code != http.StatusForbidden {
		t.Errorf("missing grant at dispatch: %d", w.Code)
	}
	reg.Revoke(tok)
	check(private, tok, valid, 401)
	if calls != 2 {
		t.Fatalf("calls = %d", calls)
	}
}
