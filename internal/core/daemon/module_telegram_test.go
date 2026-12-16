package daemon

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/gateway"
	"github.com/alekzonder/tariboy/internal/core/plugins"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestTelegramAgentAndTaskCommands(t *testing.T) {
	t.Parallel()
	_, mg, pl := moduleImageAPI(t)
	env, err := pl.host.AddEmbedded(plugins.Manifest{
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
	tasks, err := plugins.TasksManifest("1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	backend := gateway.NewHandlerBackend(func(name string) (http.Handler, bool) {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	w := httptest.NewRecorder()
	callbacks := moduleCallbacks{reg: mg.reg, cctx: mg.cctx}
	callbacks.telegramCommand(gw)(w, httptest.NewRequest("POST", "/", nil), req)
	if w.Code != 409 || !strings.Contains(w.Body.String(), `"code":"conflict"`) {
		t.Fatalf("task reply %d %s", w.Code, w.Body.String())
	}
}

func TestTelegramBundledStatus(t *testing.T) {
	bin := t.TempDir()
	if err := testutil.BuildTelegram(tasksBuildDir, bin); err != nil {
		t.Fatal(err)
	}
	d := startTasksAtReady(t, newModuleBase(t), bin, Options{})
	defer d.stop()
	waitAnswer(t, d.p.Socket(), "GET", "/api/plugins/telegram/routes", 200, `"token_configured":false`)
	waitAnswer(t, d.p.Socket(), "GET", "/api/plugin-contributions", 200, `"chat.setup"`)
}
