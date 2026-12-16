package moduleapi

import (
	"net/http"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// maxBodyBytes bounds a module's request body, as for /api/module/mail.
const maxBodyBytes = 1 << 20

// maxKeyBytes bounds an idempotency key.
const maxKeyBytes = 256

// sendMail is POST mail/send: the letter goes from module:<name>, from one of
// the module's declared senders, or, with mail.send_as, from an agent or a
// user; a request unless notice is set. A letter stored dead because the
// recipient's inbox is full answers 409 inbox_full. The answer is the whole
// mail.Letter JSON; modproto.MailSendResponse reads a part of it. A kind
// another module or the core owns answers 403 forbidden
// (modulehost.CheckSendKind).
func (a *API) sendMail(w http.ResponseWriter, r *http.Request, id modulehost.Identity) {
	if a.cfg.Mail == nil {
		unavailable(w, "mail")
		return
	}
	var body modproto.MailSendRequest
	if !decodeMailBody(w, r, &body) {
		return
	}
	from := body.From
	if from == "" {
		from = "module:" + id.Name
	}
	if !maySendAs(id, from) {
		api.WriteErr(w, http.StatusForbidden, "forbidden", "module "+id.Name+" may not send as "+from)
		return
	}
	if len(body.IdempotencyKey) > maxKeyBytes {
		api.WriteErr(w, http.StatusBadRequest, "bad_idempotency_key", "idempotency_key is too long")
		return
	}
	if err := modulehost.CheckSendKind(a.cfg.KindOwner, id.Name, body.Kind); err != nil {
		api.WriteErr(w, http.StatusForbidden, "forbidden", err.Error())
		return
	}
	// Only host-registered embedded writers must use the new Goal contract.
	// Ordinary v1 tokens retain their original semantics even with a copied manifest.
	if body.IfGoal == nil && id.RequiresAgentIncarnation() && body.Kind == modproto.GoalMailKind &&
		slices.Contains(id.Senders, modproto.GoalMailSender) &&
		slices.Contains(id.Kinds, body.Kind) && slices.Contains(id.AgentFields, bundled.GoalField) {
		api.WriteErr(w, http.StatusBadRequest, "bad_request", "embedded Goal delivery requires if_goal")
		return
	}
	letters, err := a.sendLetter(r, id, body.IfGoal, mail.Letter{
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
			api.WriteErrData(w, http.StatusConflict, modproto.CodeInboxFull, "the inbox of "+l.To+" is full; the letter is stored dead",
				map[string]any{"letter": l})
			return
		}
	}
	api.WriteOK(w, mail.MailSendResult{Letters: letters})
}

// maySendAs reports whether module id may send as from: module:<name>, one of
// its declared senders, or, with mail.send_as, any agent:<name> or
// user:<login>. Whether that principal exists is the mail service's check
// (400 unknown_sender).
func maySendAs(id modulehost.Identity, from string) bool {
	if from == "module:"+id.Name || slices.Contains(id.Senders, from) {
		return true
	}
	if !slices.Contains(id.Permissions, modproto.PermMailSendAs) {
		return false
	}
	for _, scheme := range []string{"agent:", "user:"} {
		if name, ok := strings.CutPrefix(from, scheme); ok && name != "" {
			return true
		}
	}
	return false
}

// idempotencyKey namespaces a module's key as module:<name>:<key>, except a
// key that starts with one of the module's legacy prefixes, which keeps the
// form of the data the module took over. An empty key stays empty.
func idempotencyKey(id modulehost.Identity, key string) string {
	if key == "" {
		return ""
	}
	for _, prefix := range id.LegacyKeyPrefixes {
		if strings.HasPrefix(key, prefix) {
			return key
		}
	}
	return "module:" + id.Name + ":" + key
}
