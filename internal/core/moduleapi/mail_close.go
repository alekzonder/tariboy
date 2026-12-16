package moduleapi

import (
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// maxNoteBytes bounds the close note of mail/close.
const maxNoteBytes = 200

// maxCloseIDs bounds the ids of one mail/close, below the bound variables
// SQLite takes in one statement.
const maxCloseIDs = 1000

// closeMail is POST mail/close: it closes the open letters of the module's
// kinds the request selects and answers how many. The statement always
// carries the module's kinds, so ids cannot reach a letter of another kind.
// A repeated call closes nothing more.
func (a *API) closeMail(w http.ResponseWriter, r *http.Request, id modulehost.Identity) {
	if a.cfg.Mail == nil {
		unavailable(w, "mail")
		return
	}
	var body modproto.MailCloseRequest
	if !decodeMailBody(w, r, &body) {
		return
	}
	match, ok := closeMatch(w, id, body)
	if !ok {
		return
	}
	n, err := a.closeLetters(r, id, body.IfRecipient, match, body.Note)
	if err != nil {
		api.WriteError(w, a.cfg.Log, "module "+id.Name+" mail close", err)
		return
	}
	api.WriteOK(w, modproto.MailCloseResponse{Closed: n})
}

// closeMatch validates a close request and turns it into a mail.Match; a bad
// request is answered here.
func closeMatch(w http.ResponseWriter, id modulehost.Identity, body modproto.MailCloseRequest) (mail.Match, bool) {
	if len(body.IDs) == 0 && len(body.Kinds) == 0 {
		api.WriteErr(w, http.StatusBadRequest, "invalid_argument", "ids or kinds is required")
		return mail.Match{}, false
	}
	if len(body.IDs) > maxCloseIDs {
		api.WriteErr(w, http.StatusBadRequest, "invalid_argument", fmt.Sprintf("ids holds at most %d letters", maxCloseIDs))
		return mail.Match{}, false
	}
	if body.Note == "" || len(body.Note) > maxNoteBytes {
		api.WriteErr(w, http.StatusBadRequest, "invalid_argument", "note is required and at most 200 bytes")
		return mail.Match{}, false
	}
	for k := range body.Data {
		if !mail.ValidDataKey(k) {
			api.WriteErr(w, http.StatusBadRequest, "invalid_argument", "data key "+k+" must match "+mail.DataKeyPattern)
			return mail.Match{}, false
		}
	}
	// An empty author would read as "no author filter" once dropped; an
	// empty list already means that.
	if slices.Contains(body.Author, "") {
		api.WriteErr(w, http.StatusBadRequest, "invalid_argument", "an author must not be empty")
		return mail.Match{}, false
	}
	match := mail.Match{IDs: body.IDs, To: body.To, Data: body.Data, Author: body.Author}
	if body.CreatedBefore != "" {
		at, err := time.Parse(time.RFC3339Nano, body.CreatedBefore)
		// The zero time is "no bound" in mail.Match: refuse it rather than
		// close without a bound.
		if err != nil || at.IsZero() {
			api.WriteErr(w, http.StatusBadRequest, "invalid_argument", "created_before must be an RFC 3339 time after year 1")
			return mail.Match{}, false
		}
		match.CreatedBefore = at
	}
	kinds, ok := ownKinds(w, id, body.Kinds)
	if !ok {
		return mail.Match{}, false
	}
	match.Kinds = kinds
	return match, true
}

// ownKinds checks that every kind is one of the module's mail.kinds; empty
// kinds mean all of them. A foreign kind, or a module that declares none, is
// answered 403 forbidden.
func ownKinds(w http.ResponseWriter, id modulehost.Identity, kinds []string) ([]string, bool) {
	for _, k := range kinds {
		if !slices.Contains(id.Kinds, k) {
			api.WriteErr(w, http.StatusForbidden, "forbidden", "module "+id.Name+" does not declare mail kind "+k)
			return nil, false
		}
	}
	if len(kinds) > 0 {
		return kinds, true
	}
	if len(id.Kinds) == 0 {
		api.WriteErr(w, http.StatusForbidden, "forbidden", "module "+id.Name+" declares no mail kinds")
		return nil, false
	}
	return id.Kinds, true
}
