package moduleapi

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// Preserve the v1 empty-body behavior, but check the full request, including
// trailing input and chunked bodies, before deciding a condition is absent.
func decodeMailBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	return decodeWholeBody(w, r, maxBodyBytes, dst)
}

// Bound the full document, including trailing bytes on chunked requests.
func decodeWholeBody(w http.ResponseWriter, r *http.Request, limit int64, dst any) bool {
	data, err := readRequestBody(w, r, limit)
	if err == nil && len(bytes.Trim(data, " \r\n\t")) > 0 {
		err = json.Unmarshal(data, dst)
	}
	if err != nil {
		writeBodyError(w, err)
		return false
	}
	return true
}

type guardedSender interface {
	SendGuarded(mail.Letter, func(*sql.Tx) error) ([]mail.Letter, error)
}

type guardedCloser interface {
	CloseMatchingGuarded(mail.Match, string, func(*sql.Tx) (bool, error)) (int, error)
}

var (
	mailGuardUnavailable = api.UserError{Status: http.StatusServiceUnavailable, Code: "unavailable", Msg: "conditional mail is not available"}
	mailGuardForbidden   = api.UserError{Status: http.StatusForbidden, Code: "forbidden", Msg: "module may not use this mail condition"}
)

// mailRecipient runs only inside the mail writer. A missing identity on an
// existing agent is a read error, never a successful no-match.
func (a *API) mailRecipient(r *http.Request, id modulehost.Identity, tx *sql.Tx, to string) (modproto.AgentView, bool, error) {
	if _, err := a.liveIdentity(r, id); err != nil {
		return modproto.AgentView{}, false, err
	}
	if !a.toolCallbackAllowed(r, id) {
		return modproto.AgentView{}, false, mailGuardUnavailable
	}
	name := strings.TrimPrefix(to, "agent:")
	if a.cfg.Removing(name) {
		return modproto.AgentView{}, false, api.UserError{Status: http.StatusConflict, Code: modproto.CodeAgentRemoving, Msg: "agent removal in progress"}
	}
	return agent.ModuleAgentTx(tx, name)
}

func (a *API) sendLetter(r *http.Request, id modulehost.Identity, goal *modproto.GoalMailCondition, l mail.Letter) ([]mail.Letter, error) {
	if goal == nil {
		return a.cfg.Mail.Send(l)
	}
	if !slices.Contains(id.Permissions, modproto.PermAgentsRead) || !slices.Contains(id.Permissions, modproto.PermAgentsFields) ||
		!slices.Contains(id.AgentFields, bundled.GoalField) || l.From != modproto.GoalMailSender ||
		l.Kind != modproto.GoalMailKind || !slices.Contains(id.Kinds, l.Kind) {
		return nil, mailGuardForbidden
	}
	sender, ok := a.cfg.Mail.(guardedSender)
	if !ok || a.cfg.Removing == nil {
		return nil, mailGuardUnavailable
	}
	return sender.SendGuarded(l, func(tx *sql.Tx) error {
		view, found, err := a.mailRecipient(r, id, tx, l.To)
		if err != nil {
			return err
		}
		if !found || !view.Enabled || !view.GoalEnabled || view.Image == "bare:latest" ||
			goal.Incarnation != view.Incarnation || goal.GoalConfigRevision != view.GoalConfigRevision {
			return api.UserError{Status: http.StatusConflict, Code: modproto.CodeGoalConflict, Msg: "agent or Goal configuration changed"}
		}
		return nil
	})
}

func (a *API) closeLetters(r *http.Request, id modulehost.Identity, recipient *modproto.RecipientCondition, match mail.Match, note string) (int, error) {
	if recipient == nil {
		return a.cfg.Mail.CloseMatching(match, note)
	}
	if !slices.Contains(id.Permissions, modproto.PermAgentsRead) {
		return 0, mailGuardForbidden
	}
	closer, ok := a.cfg.Mail.(guardedCloser)
	if !ok || a.cfg.Removing == nil {
		return 0, mailGuardUnavailable
	}
	return closer.CloseMatchingGuarded(match, note, func(tx *sql.Tx) (bool, error) {
		view, found, err := a.mailRecipient(r, id, tx, match.To)
		return found && recipient.SourceSeq > view.EventAfter, err
	})
}
