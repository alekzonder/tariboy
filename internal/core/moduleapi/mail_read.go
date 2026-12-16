package moduleapi

import (
	"net/http"
	"strings"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
)

const (
	defaultLettersLimit = 100
	maxLettersLimit     = 500
)

// MailLettersResponse is the answer of GET mail/letters on the wire: each
// letter is the whole mail.Letter JSON, as mail/send answers it, and
// modproto.MailLettersResponse reads the part a module needs. Declaring the
// route with modproto.Letter would give the OpenAPI document a second schema
// named Letter.
type MailLettersResponse struct {
	// Letters are the letters selected, in the requested order.
	Letters []mail.Letter `json:"letters"`
}

// readLetters is GET mail/letters?to=&kinds=&state=&idempotency_key=&order=&limit=:
// the letters of the module's kinds to one recipient.
func (a *API) readLetters(w http.ResponseWriter, r *http.Request, id modulehost.Identity) {
	if a.cfg.Mail == nil {
		unavailable(w, "mail")
		return
	}
	match, ok := lettersMatch(w, r, id)
	if !ok {
		return
	}
	letters, err := a.cfg.Mail.ListMatching(match)
	if err != nil {
		api.WriteError(w, a.cfg.Log, "module "+id.Name+" mail letters", err)
		return
	}
	api.WriteOK(w, MailLettersResponse{Letters: letters})
}

// lettersMatch validates the query of mail/letters and turns it into a
// mail.Match; a bad query is answered here.
func lettersMatch(w http.ResponseWriter, r *http.Request, id modulehost.Identity) (mail.Match, bool) {
	q := r.URL.Query()
	match := mail.Match{To: q.Get("to")}
	var kinds []string
	for k := range strings.SplitSeq(q.Get("kinds"), ",") {
		if k = strings.TrimSpace(k); k != "" {
			kinds = append(kinds, k)
		}
	}
	if match.To == "" || len(kinds) == 0 {
		api.WriteErr(w, http.StatusBadRequest, "invalid_argument", "to and kinds are required")
		return mail.Match{}, false
	}
	var ok bool
	if match.Kinds, ok = ownKinds(w, id, kinds); !ok {
		return mail.Match{}, false
	}
	switch q.Get("state") {
	case "", "open":
		match.OpenOnly = true
	case "any":
	default:
		api.WriteErr(w, http.StatusBadRequest, "invalid_argument", "state must be open or any")
		return mail.Match{}, false
	}
	switch q.Get("order") {
	case "", "oldest":
	case "newest":
		match.Newest = true
	default:
		api.WriteErr(w, http.StatusBadRequest, "invalid_argument", "order must be oldest or newest")
		return mail.Match{}, false
	}
	key := q.Get("idempotency_key")
	if len(key) > maxKeyBytes {
		api.WriteErr(w, http.StatusBadRequest, "bad_idempotency_key", "idempotency_key is too long")
		return mail.Match{}, false
	}
	match.IdempotencyKey = idempotencyKey(id, key)
	if match.Limit, ok = intParam(w, q.Get("limit"), "limit", defaultLettersLimit, 1, maxLettersLimit); !ok {
		return mail.Match{}, false
	}
	return match, true
}
