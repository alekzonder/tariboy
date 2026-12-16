package daemon

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/gateway"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestTelegramAgentAndTaskCommands(t *testing.T) {
	t.Parallel()
	_, mg, pl := moduleImageAPI(t)
	env, err := pl.host.AddEmbedded(modulehost.Manifest{
		Name: "telegram", Version: "1", ProtocolVersion: 2, Permissions: []string{modproto.PermTelegramCallbacks},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pl.host.StopEmbedded(env.Name) })
	client := moduleapitest.Serve(t, pl.modules.api.PrivateHandler(), env.Token)
	var agents struct {
		Agents []any `json:"agents"`
	}
	if err := client.TelegramCommand(t.Context(), modproto.TelegramCommand{Command: "agent.ps", Params: map[string]any{}}, &agents); err != nil || agents.Agents == nil {
		t.Fatalf("agent.ps = %+v, %v", agents, err)
	}
	var out any
	req := modproto.TelegramCommand{Command: "tasks.get", Params: map[string]any{"key": "K-1"}}
	err = client.TelegramCommand(t.Context(), req, &out)
	if !modproto.IsModuleUnavailable(err) {
		t.Fatalf("tasks offline: %v", err)
	}
	tasks, err := modulehost.TasksManifest("1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	var replace func()
	backend := gateway.NewHandlerBackend(func(name string) (http.Handler, bool) {
		if replace != nil {
			replace()
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if replace != nil || !tasks.State.TrustedService {
				t.Error("request reached an unverified or replaced handler")
			}
			var body struct {
				Params map[string]any `json:"params"`
			}
			if r.URL.Path != "/commands/tasks.get" || json.NewDecoder(r.Body).Decode(&body) != nil || body.Params["key"] != "K-1" {
				t.Errorf("wrong task request %s %+v", r.URL.Path, body)
			}
			api.WriteErr(w, 409, "conflict", "changed")
		}), name == "tasks"
	})
	gw := gateway.New(mg.reg, backend, nil, nil, nil)
	if err := gw.Activate(tasks); err != nil {
		t.Fatal(err)
	}
	callbacks := moduleCallbacks{reg: mg.reg, cctx: mg.cctx}
	call := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		callbacks.telegramCommand(gw)(w, httptest.NewRequest("POST", "/", nil), req)
		return w
	}
	if w := call(); w.Code != 503 {
		t.Errorf("unverified owner: %d %s", w.Code, w.Body)
	}
	tasks.State.TrustedService, tasks.State.ServiceLife = true, t.Context().Done()
	if err := gw.Activate(tasks); err != nil {
		t.Fatal(err)
	}
	replace = func() {
		tasks.State.ServiceLife = make(chan struct{})
		if err := gw.Activate(tasks); err != nil {
			t.Fatal(err)
		}
	}
	if w := call(); w.Code != 503 {
		t.Errorf("owner replaced during dispatch: %d %s", w.Code, w.Body)
	}
	replace = nil
	w := call()
	if w.Code != 409 || !strings.Contains(w.Body.String(), `"code":"conflict"`) {
		t.Fatalf("task reply %d %s", w.Code, w.Body.String())
	}
	gw.Deactivate(tasks.Name)
	t.Run("withdrawal", func(t *testing.T) {
		for _, tc := range []struct {
			command string
			params  map[string]any
			want    int
		}{
			{"tasks.get", map[string]any{"key": "K-1"}, 503},
			{"tasks.update", map[string]any{"key": "K-1", "revision": int64(1), "status": "done"}, 200},
		} {
			life := make(chan struct{})
			tasks.State.TrustedService, tasks.State.ServiceLife = true, life
			backend := gateway.NewHandlerBackend(func(name string) (http.Handler, bool) {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					close(life)
					api.WriteOK(w, "confirmed")
				}), name == "tasks"
			})
			gw := gateway.New(mg.reg, backend, nil, nil, nil)
			if err := gw.Activate(tasks); err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			callbacks.telegramCommand(gw)(w, httptest.NewRequest("POST", "/", nil), modproto.TelegramCommand{Command: tc.command, Params: tc.params})
			if w.Code != tc.want || strings.Contains(w.Body.String(), "confirmed") != (tc.want == 200) {
				t.Errorf("%s returned %d %s", tc.command, w.Code, w.Body)
			}
			gw.Deactivate(tasks.Name)
		}
	})
}

func TestTelegramBundledStatus(t *testing.T) {
	bin := t.TempDir()
	if err := testutil.BuildTelegram(tasksBuildDir, bin); err != nil {
		t.Fatal(err)
	}
	d := startTasksAtReady(t, newModuleBase(t), bin, Options{})
	defer d.stop()
	waitAnswer(t, d.p.Socket(), "GET", "/api/modules/telegram/routes", 200, `"token_configured":false`)
	waitAnswer(t, d.p.Socket(), "GET", "/api/module-contributions", 200, `"chat.setup"`)
}
