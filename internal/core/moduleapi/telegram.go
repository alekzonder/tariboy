package moduleapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/plugins"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// Registry binding keeps undeclared arguments. Restrict both names and fields
// here so adding an operator option never makes it available to the bot.
var telegramArgs = map[string][]string{
	"agent.ps":           {},
	"agent.run":          {"name", "image"},
	"agent.inspect":      {"name"},
	"agent.start":        {"name"},
	"agent.stop":         {"name"},
	"agent.kill":         {"name"},
	"agent.alias.set":    {"name", "value"},
	"agent.reprovision":  {"name", "image"},
	"agent.harness":      {"name", "value"},
	"agent.model":        {"name", "value"},
	"agent.effort":       {"name", "value"},
	"agent.cwd":          {"name", "value"},
	"agent.interactive":  {"name", "value"},
	"loop.interval":      {"name", "value"},
	"loop.timeout":       {"name", "value"},
	"loop.hard-timeout":  {"name", "value"},
	"loop.max-idle":      {"name", "value"},
	"loop.on-timeout":    {"name", "value"},
	"loop.on-error":      {"name", "value"},
	"tasks.list":         {"scope_agent"},
	"tasks.get":          {"key"},
	"tasks.create":       {"queue", "title", "assignee", "idempotency_key"},
	"tasks.update":       {"key", "revision", "assignee", "status"},
	"tasks.comments.add": {"key", "body", "idempotency_key"},
}

func badTelegramCommand(w http.ResponseWriter) {
	api.WriteErr(w, http.StatusBadRequest, "bad_request", "unsupported Telegram command or argument")
}

func validTelegramCommand(cmd modproto.TelegramCommand) bool {
	args, ok := telegramArgs[cmd.Command]
	if !ok || cmd.Params == nil {
		return false
	}
	for k, v := range cmd.Params {
		if !slices.Contains(args, k) {
			return false
		}
		switch v.(type) {
		case string, bool, float64:
		default:
			return false
		}
	}
	return true
}

func (a *API) telegramCommand(w http.ResponseWriter, r *http.Request, id plugins.Identity) {
	raw := readBoundedJSON(w, r)
	if raw == nil {
		return
	}
	var cmd modproto.TelegramCommand
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if r.URL.RawQuery != "" || dec.Decode(&cmd) != nil || !validTelegramCommand(cmd) {
		badTelegramCommand(w)
		return
	}
	if _, err := a.liveIdentity(r, id); err != nil {
		api.WriteError(w, a.cfg.Log, "Telegram command", err)
		return
	}
	if r.Context().Err() != nil {
		unavailable(w, "Telegram command")
		return
	}
	// Agent launches can outlast the request upload deadline.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(20 * time.Second))
	a.cfg.TelegramCommand(w, r, cmd)
}
