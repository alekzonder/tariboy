package moduleapi

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/store"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func badSchedulerCallback(w http.ResponseWriter) {
	api.WriteErr(w, http.StatusBadRequest, "bad_request", "invalid Scheduler callback")
}

func (a *API) schedulerLive(r *http.Request, id moduleIdentity) error {
	current, err := a.liveIdentity(r, id)
	if err != nil {
		return err
	}
	if current.Name != "scheduler" || !current.TrustedModule() || !slices.Contains(current.Permissions, modproto.PermSchedulerCallbacks) {
		return mailGuardForbidden
	}
	if a.stopping(r) {
		return mailGuardUnavailable
	}
	return nil
}

func (a *API) postDisabledPeriods(w http.ResponseWriter, r *http.Request, id moduleIdentity) {
	var req modproto.DisabledPeriodsRequest
	fields := strictBody(w, r, &req, badSchedulerCallback, "after")
	if fields == nil {
		return
	}
	if fields["after"] == nil || req.After < 0 || r.URL.RawQuery != "" {
		badSchedulerCallback(w)
		return
	}
	a.serveRead(w, r, id, func() (any, error) {
		if err := a.schedulerLive(r, id); err != nil {
			return nil, err
		}
		rows, err := a.cfg.Reader.QueryContext(r.Context(), `SELECT id,disabled_at,enabled_at FROM module_disabled_periods
 WHERE module IN ('',?) AND id>? ORDER BY id LIMIT 500`, id.Name, req.After)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := modproto.DisabledPeriodsResult{Periods: []modproto.DisabledPeriod{}}
		for rows.Next() {
			var p modproto.DisabledPeriod
			if err := rows.Scan(&p.ID, &p.DisabledAt, &p.EnabledAt); err != nil {
				return nil, err
			}
			if p.EnabledAt == "" {
				return nil, mailGuardUnavailable
			}
			out.Periods = append(out.Periods, p)
		}
		return out, rows.Err()
	})
}

func (a *API) postScheduledMail(w http.ResponseWriter, r *http.Request, id moduleIdentity) {
	var req modproto.ScheduledMailRequest
	fields := strictBody(w, r, &req, badSchedulerCallback, "agent", "incarnation", "schedule_id", "next_fire_at", "to", "kind", "subject", "text", "data", "notice")
	if fields == nil {
		return
	}
	key := "schedule:" + req.ScheduleID + ":" + req.NextFireAt
	at, err := store.ParseTime(req.NextFireAt)
	if err != nil || store.FormatTime(at) != req.NextFireAt || r.URL.RawQuery != "" || !modproto.ValidAgentName(req.Agent) ||
		strings.TrimSpace(req.Incarnation) == "" || strings.TrimSpace(req.ScheduleID) == "" || len(key) > maxKeyBytes ||
		strings.TrimSpace(req.To) == "" || req.Kind == "" || fields["notice"] == nil || fields["subject"] == nil || fields["text"] == nil {
		badSchedulerCallback(w)
		return
	}
	err = a.sendScheduledMail(r, id, req, key)
	switch {
	case errors.Is(err, store.ErrEffectConflict):
		api.WriteErr(w, http.StatusConflict, "occurrence_conflict", err.Error())
	case errors.Is(err, store.ErrModuleDisabled):
		unavailable(w, "Scheduler")
	case err != nil:
		api.WriteError(w, a.cfg.Log, "scheduled mail", err)
	default:
		api.WriteOK(w, modproto.ScheduledMailResult{Completed: true})
	}
}

var errAlreadyDelivered = errors.New("scheduled mail already delivered")

func (a *API) sendScheduledMail(r *http.Request, id moduleIdentity, req modproto.ScheduledMailRequest, key string) error {
	if err := a.schedulerLive(r, id); err != nil {
		return err
	}
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	effect := store.ModuleEffect{
		Publisher: id.Name, Incarnation: req.Incarnation, Effect: "mail",
		Occurrence: key, Digest: fmt.Sprintf("%x", sha256.Sum256(body)),
	}
	if done, err := effect.Recorded(a.cfg.Reader); err != nil || done {
		return err
	}
	sender, ok := a.cfg.Mail.(guardedSender)
	if !ok || a.cfg.Removing == nil {
		return mailGuardUnavailable
	}
	if req.Data == nil {
		req.Data = map[string]any{}
	}
	req.Data["schedule_id"] = req.ScheduleID
	l := mail.Letter{
		From: "system:schedule", To: req.To, Subject: req.Subject, Body: req.Text,
		Kind: req.Kind, Data: req.Data, NeedsReply: !req.Notice, IdempotencyKey: key,
	}
	_, err = sender.SendGuarded(l, func(tx *sql.Tx) error {
		if err := a.schedulerLive(r, id); err != nil {
			return err
		}
		seen, err := effect.Record(tx)
		if err != nil {
			return err
		}
		if seen {
			return errAlreadyDelivered
		}
		owner, found, err := a.mailRecipient(r, id, tx, "agent:"+req.Agent)
		if err != nil {
			return err
		}
		if !found || owner.Incarnation != req.Incarnation {
			return api.UserError{Status: http.StatusConflict, Code: "agent_changed", Msg: "schedule owner changed"}
		}
		return nil
	})
	if errors.Is(err, errAlreadyDelivered) {
		return nil
	}
	return err
}
