package telegramplugin

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestDaemonClientUsesPrivateModuleAPI(t *testing.T) {
	t.Parallel()
	core := moduleapitest.Serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer life-token" || r.Method != http.MethodPost {
			t.Errorf("expected authenticated POST to %s", r.URL.Path)
		}
		switch r.URL.Path {
		case "/api/module/v1/telegram/command":
			var cmd modproto.TelegramCommand
			if err := json.NewDecoder(r.Body).Decode(&cmd); err != nil || cmd.Command != "agent.ps" || len(cmd.Params) != 0 {
				t.Errorf("command = %+v, error %v", cmd, err)
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": map[string]any{"agents": []AgentInfo{{Name: "worker", Alias: "Worker"}}, "count": 1}})
		case "/api/module/v1/mail/send":
			var body modproto.MailSendRequest
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if body.To != "agent:worker" || body.Text != "hello" || body.Subject != "Telegram: hello" || body.Kind != "message" || body.Notice || body.IdempotencyKey != "telegram:9" {
				t.Errorf("letter = %#v", body)
			}
			if forward, ok := body.Data["telegram_forward"].(map[string]any); !ok || forward["name"] != "News" || body.Data["telegram_update_id"] != float64(9) {
				t.Errorf("letter data = %#v", body.Data)
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": map[string]any{"letters": []any{}}})
		default:
			t.Errorf("unexpected daemon path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}), "life-token")
	client := NewDaemonClient(core)
	agents, err := client.ListAgents(t.Context())
	if err != nil || len(agents) != 1 || agents[0].Name != "worker" || agents[0].Alias != "Worker" {
		t.Fatalf("agents=%+v err=%v", agents, err)
	}
	if err := client.Send(t.Context(), InboundLetter{Agent: "worker", Text: "hello", UpdateID: 9, ExternalID: "telegram:9", Forward: map[string]any{"type": "channel", "name": "News"}}); err != nil {
		t.Fatal(err)
	}
}

func TestDaemonErrors(t *testing.T) {
	t.Parallel()
	core := moduleapitest.Serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/module/v1/mail/send" {
			writeJSON(w, http.StatusConflict, map[string]any{"ok": false, "error": map[string]string{"code": "inbox_full", "message": "full"}})
			return
		}
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": map[string]string{"code": "module_unavailable", "message": "offline"}})
	}), "token")
	client := NewDaemonClient(core)
	if err := client.Send(t.Context(), InboundLetter{Agent: "worker", Text: "hello"}); !IsInboxFull(err) {
		t.Fatalf("send to a full inbox = %v; want inbox_full", err)
	}
	var out any
	if err := client.Call(t.Context(), "tasks.list", nil, &out); err == nil || err.Error() != "daemon module_unavailable: offline" {
		t.Fatalf("command error = %v", err)
	}
}
