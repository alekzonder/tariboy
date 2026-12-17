package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// roundTripDirectory knows agent worker with an inbox cap of 1, the customer
// and the module telegram.
type roundTripDirectory struct{}

func (roundTripDirectory) AgentExists(name string) (bool, error)     { return name == "worker", nil }
func (roundTripDirectory) InboxCap(string) (int, error)              { return 1, nil }
func (roundTripDirectory) CustomerLogin() string                     { return "customer" }
func (roundTripDirectory) ModuleInstalled(name string) (bool, error) { return name == "telegram", nil }
func (d roundTripDirectory) ModuleReceivesMail(name string) (bool, error) {
	return d.ModuleInstalled(name)
}
func (roundTripDirectory) GroupMembers(string) ([]string, bool, error) { return nil, false, nil }

// TestTelegramInboundSendsLetterAndOutboundDelivers: a topic message reaches
// the agent as a request from module:telegram through the real module API, the
// agent's reply goes back to module:telegram, and its delivery lands in the
// agent's topic. With the inbox at its cap the next topic message is told so
// in the topic and polling moves on.
func TestTelegramInboundSendsLetterAndOutboundDelivers(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	m := mail.New(st, nil, roundTripDirectory{})
	tokens := modulehost.NewTokenRegistry(nil)
	host := modulehost.NewHost(modulehost.HostConfig{Tokens: tokens, ModulesDir: t.TempDir(), EmbeddedSocketDir: testutil.ShortDir(t)})
	t.Cleanup(host.StopAll)
	env, err := host.AddEmbedded(modulehost.TelegramManifest("1.0.0"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { host.StopEmbedded("telegram") })
	api := moduleapi.New(moduleapi.Config{
		Tokens: tokens, Mail: m, KindOwner: host.MailKindOwner,
		TelegramCommand: func(w http.ResponseWriter, _ *http.Request, cmd modproto.TelegramCommand) {
			if cmd.Command != "agent.ps" {
				t.Errorf("unexpected command %s", cmd.Command)
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": map[string]any{"agents": []AgentInfo{{Name: "worker"}}}})
		},
	})
	t.Cleanup(api.StopOperations)
	core := moduleapitest.Serve(t, api.PrivateHandler(), env.Token)

	var sent []map[string]any
	bot := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		sent = append(sent, body)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": map[string]any{"message_id": len(sent)}})
	}))
	defer bot.Close()
	state, err := OpenState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := state.Configure("token", []int64{11}); err != nil {
		t.Fatal(err)
	}
	if err := state.BindChat(-100123, 7); err != nil {
		t.Fatal(err)
	}
	if err := state.SetAgentTopic("worker", "worker", 9); err != nil {
		t.Fatal(err)
	}
	server := NewServer(state, NewBotClient(bot.URL), NewDaemonClient(core))
	topicMessage := func(id int64, text string) {
		t.Helper()
		message := TelegramMessage{From: &TelegramUser{ID: 11}, Chat: TelegramChat{ID: -100123, Type: "supergroup"},
			MessageThreadID: 9, Text: text}
		if err := server.ProcessUpdate(context.Background(), Update{UpdateID: id, Message: &message}); err != nil {
			t.Fatal(err)
		}
	}

	topicMessage(1, "deploy please")
	// Replay the update after a lost offset write. The inbox is already full.
	if err := state.SetOffset(1); err != nil {
		t.Fatal(err)
	}
	topicMessage(1, "deploy please")
	inbox, _, err := m.List(mail.BoxInbox, "agent:worker", 10, "")
	if err != nil || len(inbox) != 1 {
		t.Fatalf("worker inbox = %+v, %v", inbox, err)
	}
	in := inbox[0]
	if in.From != "module:telegram" || !in.NeedsReply || in.Body != "deploy please" || in.Data["telegram_update_id"] != float64(1) {
		t.Fatalf("inbound letter = %+v", in)
	}

	// The inbox is at its cap of one: the next message is stored dead and the
	// topic is told.
	topicMessage(2, "and this")
	if state.Snapshot().Offset != 3 || len(sent) != 1 || !strings.Contains(sent[0]["text"].(string), "inbox of worker is full") {
		t.Fatalf("offset = %d, bot messages = %#v", state.Snapshot().Offset, sent)
	}

	if _, _, err := m.Reply(mail.ReplyRequest{As: "agent:worker", ID: in.ID, Text: "deployed"}); err != nil {
		t.Fatal(err)
	}
	out, err := m.DrainBatch("module:telegram", 10)
	if err != nil || len(out) != 1 {
		t.Fatalf("telegram inbox = %+v, %v", out, err)
	}
	body, _ := json.Marshal(map[string]any{"letter": out[0]})
	response := httptest.NewRecorder()
	server.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/deliver", bytes.NewReader(body)))
	if response.Code != http.StatusOK || len(sent) != 2 || sent[1]["text"] != "deployed" || sent[1]["message_thread_id"] != float64(9) {
		t.Fatalf("deliver status = %d, bot messages = %#v", response.Code, sent)
	}
}
