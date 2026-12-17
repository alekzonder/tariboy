package modulehost

import (
	"log/slog"
	"net/http"
	"strings"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/mail"
)

// Sender is the slice of the mail service the module API needs.
type Sender interface {
	Send(mail.Letter) ([]mail.Letter, error)
}

// API is the protocol 1 module-facing daemon surface: a module that declares mail.send
// sends letters as module:<name>, authenticated by its module-token.
type API struct {
	tokens *TokenRegistry
	mail   Sender
	log    *slog.Logger
	audit  func(module, action, detail string)
	// kindOwner names the owner of a letter kind (Host.MailKindOwner); a
	// module may not send a kind another module or the core owns.
	kindOwner func(kind string) (string, bool)
}

// NewAPI builds the module API. kindOwner (Host.MailKindOwner) may be nil:
// then every kind passes.
func NewAPI(tokens *TokenRegistry, m Sender, log *slog.Logger, audit func(module, action, detail string),
	kindOwner func(kind string) (string, bool)) *API {
	if log == nil {
		log = slog.Default()
	}
	if audit == nil {
		audit = func(string, string, string) {}
	}
	return &API{tokens: tokens, mail: m, log: log, audit: audit, kindOwner: kindOwner}
}

func (a *API) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/api/module/mail":
		a.send(w, r)
	default:
		api.WriteErr(w, http.StatusNotFound, "not_found", "unknown module route "+r.Method+" "+r.URL.Path)
	}
}

// token extracts the module-token from Authorization: Bearer or X-Module-Token.
func token(r *http.Request) string {
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		return strings.TrimSpace(h[len("Bearer "):])
	}
	return strings.TrimSpace(r.Header.Get("X-Module-Token"))
}

func (a *API) auth(w http.ResponseWriter, r *http.Request) (Identity, bool) {
	id, ok := a.tokens.Resolve(token(r))
	if !ok {
		api.WriteErr(w, http.StatusUnauthorized, "unauthorized", "invalid module token")
		return Identity{}, false
	}
	if id.Protocol != ProtocolVersion {
		api.WriteErr(w, http.StatusForbidden, "forbidden", "module "+id.Name+" is not a protocol 1 module")
		return Identity{}, false
	}
	return id, true
}

// send is POST /api/module/mail {to, subject, text, kind, data, notice,
// instant, idempotency_key}: the letter goes from module:<name>, a request unless
// notice is set. A letter stored dead because the recipient's inbox is full
// answers 409 inbox_full, so the module can tell its user. A kind another
// module or the core owns answers 403 forbidden (CheckSendKind).
func (a *API) send(w http.ResponseWriter, r *http.Request) {
	id, ok := a.auth(w, r)
	if !ok {
		return
	}
	if !id.Send {
		api.WriteErr(w, http.StatusForbidden, "forbidden", "module "+id.Name+" does not declare mail.send")
		return
	}
	var body struct {
		To             string         `json:"to"`
		Subject        string         `json:"subject"`
		Text           string         `json:"text"`
		Kind           string         `json:"kind"`
		Data           map[string]any `json:"data"`
		Notice         bool           `json:"notice"`
		Instant        bool           `json:"instant"`
		IdempotencyKey string         `json:"idempotency_key"`
	}
	if !api.DecodeJSONBody(w, r, maxModuleBodyBytes, &body) {
		return
	}
	if len(body.IdempotencyKey) > 256 {
		api.WriteErr(w, http.StatusBadRequest, "bad_idempotency_key", "idempotency_key is too long")
		return
	}
	if err := CheckSendKind(a.kindOwner, id.Name, body.Kind); err != nil {
		api.WriteErr(w, http.StatusForbidden, "forbidden", err.Error())
		return
	}
	letters, err := a.mail.Send(mail.Letter{
		From: "module:" + id.Name, To: body.To, Subject: body.Subject, Body: body.Text, Kind: body.Kind,
		Data: body.Data, NeedsReply: !body.Notice, Instant: body.Instant,
		IdempotencyKey: moduleIdempotencyKey(id.Name, body.IdempotencyKey),
	})
	if err != nil {
		api.WriteError(w, a.log, "module "+id.Name+" mail", err)
		return
	}
	for _, l := range letters {
		if l.DeadReason == mail.DeadQueueLimit {
			api.WriteErrData(w, http.StatusConflict, "inbox_full", "the inbox of "+l.To+" is full; the letter is stored dead",
				map[string]any{"letter": l})
			return
		}
	}
	a.audit(id.Name, "mail", body.To)
	api.WriteOK(w, mail.MailSendResult{Letters: letters})
}

// maxModuleBodyBytes bounds a module's letter.
const maxModuleBodyBytes = 1 << 20

func moduleIdempotencyKey(module, key string) string {
	if key == "" {
		return ""
	}
	return "module:" + module + ":" + key
}
