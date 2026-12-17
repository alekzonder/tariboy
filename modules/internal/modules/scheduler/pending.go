package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"time"

	p "github.com/alekzonder/tariboy/internal/schedulerproto"
	"github.com/alekzonder/tariboy/sdk/modkit"
)

func (s *process) pending(o p.Owner) ([]p.Pending, error) {
	rows, err := s.db.Query(`SELECT id,kind,spec,next_fire_at FROM schedules WHERE agent=? AND incarnation=? AND phase IN ('held','run')
 UNION ALL SELECT 'rule-'||revision,'rrule',spec,held_at FROM rules WHERE agent=? AND incarnation=? AND phase IN ('held','run') ORDER BY 4,1`, o.Agent, o.Incarnation, o.Agent, o.Incarnation)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []p.Pending{}
	for rows.Next() {
		var v p.Pending
		if err := rows.Scan(&v.ID, &v.Kind, &v.Spec, &v.At); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *process) resolve(ctx context.Context, o p.Owner, id, action string) (p.Resolution, error) {
	out := p.Resolution{ID: id, Action: action}
	if action != "run" && action != "cancel" {
		return out, ErrInvalid
	}
	var r timer
	err := r.scan(s.db.QueryRow(timerQuery+" WHERE agent=? AND incarnation=? AND 'rule-'||revision=? AND held_at<>''", o.Agent, o.Incarnation, id))
	if errors.Is(err, sql.ErrNoRows) {
		out.State, err = s.resolveMail(ctx, o, id, action)
	} else if err == nil {
		out.State, err = s.resolveRule(ctx, r, action)
	}
	return out, err
}

func (s *process) resolveRule(ctx context.Context, r timer, action string) (string, error) {
	switch r.phase {
	case "done", "canceled":
		return r.phase, nil
	case "run":
		if action == "run" {
			return "run", nil
		}
		state, err := s.request(ctx, r, "cancel")
		if err != nil {
			return "", err
		}
		if state == "started" {
			return "done", s.finish(r, "done")
		}
	case "held":
	default:
		return "", ErrNotFound
	}
	if action == "cancel" {
		return "canceled", s.finish(r, "canceled")
	}
	r.at = modkit.FormatTime(s.clock().Add(time.Second))
	err := s.db.QueryRow(`UPDATE rules SET phase='run',attempt=revision||':'||lower(hex(randomblob(16))),at=? WHERE revision=? RETURNING attempt`, r.at, r.Revision).Scan(&r.attempt)
	if err != nil {
		return "", err
	}
	return "run", s.arm(ctx, r, s.gate(r.Agent))
}

func (s *process) resolveMail(ctx context.Context, o p.Owner, id, action string) (string, error) {
	var phase string
	err := s.db.QueryRow("SELECT phase FROM schedules WHERE agent=? AND incarnation=? AND id=?", o.Agent, o.Incarnation, id).Scan(&phase)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	switch phase {
	case "done", "canceled":
		return phase, nil
	case "run":
		if action == "cancel" {
			return "", errBusy
		}
	case "held":
		if action == "cancel" {
			_, err = s.db.Exec("UPDATE schedules SET phase='canceled' WHERE id=?", id)
			return "canceled", err
		}
		if _, err = s.db.Exec("UPDATE schedules SET phase='run',enabled=1 WHERE id=?", id); err != nil {
			return "", err
		}
	default:
		return "", ErrNotFound
	}
	list, err := s.query("WHERE id=?", id)
	if err != nil {
		return "", err
	}
	return "done", s.fire(ctx, list[0])
}
