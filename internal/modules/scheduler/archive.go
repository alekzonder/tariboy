package scheduler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	p "github.com/alekzonder/tariboy/internal/schedulerproto"
	"github.com/alekzonder/tariboy/sdk/modkit"
	api "github.com/alekzonder/tariboy/sdk/protocol"
)

func (s *process) export(ctx context.Context, name string) (api.ExportResponse, error) {
	var out api.ExportResponse
	g := s.gate(name)
	if !g.TryLock() {
		return out, errBusy
	}
	defer g.Unlock()
	v, err := s.core.Agent(ctx, name)
	if err != nil {
		return out, err
	}
	if name != v.Name || !api.ValidAgentIncarnation(v.Incarnation) {
		return out, errChanged
	}
	a := Archive{Owner: p.Owner{Agent: name, Incarnation: v.Incarnation}, Letters: []Letter{}}
	var r timer
	err = r.scan(s.db.QueryRow(timerQuery+" WHERE agent=? AND incarnation=?", name, v.Incarnation))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	if err := s.settleSingleton(ctx, &r); err != nil {
		return out, err
	}
	a.Rule, a.RulePhase, a.HeldAt = r.Text, r.phase, r.held
	if a.RulePhase == "run" {
		return out, errBusy
	}
	list, err := s.List(name, v.Incarnation)
	if err != nil {
		return out, err
	}
	for _, row := range list {
		l := Letter{Schedule: row}
		if err := s.db.QueryRow("SELECT phase FROM schedules WHERE id=?", row.ID).Scan(&l.Phase); err != nil {
			return out, err
		}
		if l.Phase == "sending" || l.Phase == "run" {
			return out, errBusy
		}
		a.Letters = append(a.Letters, l)
	}
	out.Data, err = json.Marshal(a)
	return out, err
}

func (s *process) restore(ctx context.Context, req api.ImportRequest) error {
	a, err := decodeArchive(req)
	if err != nil {
		return modkit.Error{Code: "invalid_archive", Msg: err.Error()}
	}
	o := p.Owner{Agent: req.Agent, Incarnation: req.Incarnation}
	return s.write(ctx, o, func() error {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err := tx.Exec("DELETE FROM schedules WHERE agent=?; DELETE FROM rules WHERE agent=?", o.Agent, o.Agent); err != nil {
			return err
		}
		for _, l := range a.Letters {
			if err := restoreLetter(tx, o, l); err != nil {
				return err
			}
		}
		if a.Rule != "" {
			if _, err := tx.Exec("INSERT INTO rules(agent,incarnation,spec,phase,held_at) VALUES(?,?,?,?,?)", o.Agent, o.Incarnation, a.Rule, a.RulePhase, a.HeldAt); err != nil {
				return err
			}
		}
		return tx.Commit()
	})
}

func restoreLetter(tx *sql.Tx, o p.Owner, l Letter) error {
	v := l.Schedule
	if v.Recipient == "" {
		v.Recipient = p.RecipientForChannel(v.Agent, v.Channel)
	}
	base := v.ID
	if v.Agent != o.Agent {
		recipients := strings.Split(v.Recipient, ",")
		for i, recipient := range recipients {
			if strings.TrimSpace(recipient) == "agent:"+v.Agent {
				recipients[i] = "agent:" + o.Agent
			}
		}
		v.Recipient = strings.Join(recipients, ",")
		if suffix, ok := strings.CutPrefix(v.ID, "sch-"+v.Agent+"-"); ok {
			base = "sch-" + o.Agent + "-" + suffix
		} else {
			base = o.Agent + "-" + strings.TrimPrefix(v.ID, v.Agent+"-")
		}
	}
	id := base
	for n := 2; ; n++ {
		_, err := tx.Exec("INSERT INTO schedules ("+columns+",phase) VALUES(?,?,?,?,?,?,?,?,?,?,?)", o.Agent, o.Incarnation, id, v.Kind, v.Spec, v.Recipient, v.MessageTemplate, v.NextFireAt, v.Enabled, v.CreatedAt, l.Phase)
		if v.Agent == o.Agent || !modkit.IsUniqueViolation(err) {
			return err
		}
		id = fmt.Sprintf("%s-restored-%d", base, n)
	}
}
