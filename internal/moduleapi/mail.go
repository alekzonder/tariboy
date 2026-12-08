package moduleapi

import (
	"net/http"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/internal/api"
	"github.com/alekzonder/tariboy/internal/mail"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/plugins"
)

// maxBodyBytes bounds a module's request body, as for /api/plugin/mail.
const maxBodyBytes = 1 << 20

// maxKeyBytes bounds an idempotency key.
const maxKeyBytes = 256

// sendMail is POST mail/send: the letter goes from plugin:<name> or from one
// of the module's declared senders, a request unless notice is set. A letter
// stored dead because the recipient's inbox is full answers 409 inbox_full.
func (a *API) sendMail(w http.ResponseWriter, r *http.Request, id plugins.Identity) {
	if a.cfg.Mail == nil {
		unavailable(w, "mail")
		return
	}
	var body modproto.MailSendRequest
	if !api.DecodeJSONBody(w, r, maxBodyBytes, &body) {
		return
	}
	from := body.From
	if from == "" {
		from = "plugin:" + id.Name
	}
	if from != "plugin:"+id.Name && !slices.Contains(id.Senders, from) {
		api.WriteErr(w, http.StatusForbidden, "forbidden", "module "+id.Name+" may not send as "+from)
		return
	}
	if len(body.IdempotencyKey) > maxKeyBytes {
		api.WriteErr(w, http.StatusBadRequest, "bad_idempotency_key", "idempotency_key is too long")
		return
	}
	letters, err := a.cfg.Mail.Send(mail.Letter{
		From: from, To: body.To, Subject: body.Subject, Body: body.Text, Kind: body.Kind,
		Data: body.Data, NeedsReply: !body.Notice, Instant: body.Instant,
		IdempotencyKey: idempotencyKey(id, body.IdempotencyKey),
	})
	if err != nil {
		api.WriteError(w, a.cfg.Log, "module "+id.Name+" mail", err)
		return
	}
	for _, l := range letters {
		if l.DeadReason == mail.DeadQueueLimit {
			api.WriteErrData(w, http.StatusConflict, "inbox_full", "the inbox of "+l.To+" is full; the letter is stored dead",
				map[string]any{"letter": l})
			return
		}
	}
	api.WriteOK(w, mail.MailSendResult{Letters: letters})
}

// idempotencyKey namespaces a module's key as plugin:<name>:<key>, except a
// key that starts with one of the module's legacy prefixes, which keeps the
// form of the data the module took over. An empty key stays empty.
func idempotencyKey(id plugins.Identity, key string) string {
	if key == "" {
		return ""
	}
	for _, prefix := range id.LegacyKeyPrefixes {
		if strings.HasPrefix(key, prefix) {
			return key
		}
	}
	return "plugin:" + id.Name + ":" + key
}
