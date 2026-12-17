package moduleapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"time"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func badTelegramCommand(w http.ResponseWriter) {
	api.WriteErr(w, http.StatusBadRequest, "bad_request", "unsupported Telegram command or argument")
}

func (a *API) telegramCommand(w http.ResponseWriter, r *http.Request, id modulehost.Identity) {
	raw := readBoundedJSON(w, r)
	if raw == nil {
		return
	}
	var cmd modproto.TelegramCommand
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	dec.UseNumber()
	if r.URL.RawQuery != "" || dec.Decode(&cmd) != nil {
		badTelegramCommand(w)
		return
	}
	for key, value := range cmd.Params {
		if number, ok := value.(json.Number); ok {
			n, err := number.Int64()
			if err != nil {
				badTelegramCommand(w)
				return
			}
			cmd.Params[key] = n
		}
	}
	if _, ok := bundled.TelegramCommand(cmd); !ok {
		badTelegramCommand(w)
		return
	}
	op := bundled.PrivateOperation{Permission: modproto.PermTelegramCallbacks, Label: "Telegram command", Owner: "Telegram"}
	if !a.privateLive(w, r, id, &op) {
		return
	}
	// Agent launches can outlast the request upload deadline.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(20 * time.Second))
	a.cfg.TelegramCommand(w, r, cmd)
}
