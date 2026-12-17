package daemon

import (
	"net/http"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/gateway"
	"github.com/alekzonder/tariboy/internal/core/registry"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// The private listener has already checked the supported command and fields.
// Resolve the current owner on each call, including after a Tasks restart.
func (c moduleCallbacks) telegramCommand(gw *gateway.Gateway) func(http.ResponseWriter, *http.Request, modproto.TelegramCommand) {
	return func(w http.ResponseWriter, r *http.Request, req modproto.TelegramCommand) {
		policy, ok := bundled.TelegramCommand(req)
		if !ok {
			api.WriteErr(w, http.StatusBadRequest, "bad_request", "unsupported Telegram command or argument")
			return
		}
		if policy.Owner != "" {
			gw.DispatchBundledCommand(w, r.Context(), req.Command, req.Params, policy)
			return
		}
		cmd, ok := c.reg.Get(req.Command)
		if !ok || cmd.Module != "" {
			api.WriteErr(w, http.StatusNotFound, "not_found", "agent command unavailable")
			return
		}
		result, err := registry.Call(c.cctx, r.Context(), cmd, req.Params)
		if (err != nil || !policy.Mutation) && r.Context().Err() != nil {
			api.WriteError(w, c.cctx.Log, cmd.Path, r.Context().Err())
			return
		}
		if err != nil {
			api.WriteError(w, c.cctx.Log, cmd.Path, err)
			return
		}
		api.WriteOK(w, result)
	}
}
