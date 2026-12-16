package schedule

import (
	"cmp"
	"context"
	"slices"

	"github.com/alekzonder/tariboy/internal/schedulerproto"
)

// Combined preserves the chronological projection across both owners.
func (s *Store) Combined(ctx context.Context, svc schedulerproto.Services, o schedulerproto.Owner) ([]Schedule, error) {
	calendar, err := svc.List(ctx, o)
	if err != nil {
		return nil, err
	}
	var list []Schedule
	if s != nil {
		rows, err := s.db.Query(`SELECT id,agent,kind,spec,recipient,message_template,next_fire_at,enabled,created_at,correlation_id
			FROM schedules WHERE agent=? AND correlation_id<>''
			AND EXISTS (SELECT 1 FROM agent_identities WHERE name=? AND incarnation=?)`, o.Agent, o.Agent, o.Incarnation)
		if err != nil {
			return nil, err
		}
		list, err = scanSchedules(rows)
		if err != nil {
			return nil, err
		}
	}
	for _, v := range calendar {
		list = append(list, Schedule{ID: v.ID, Agent: v.Agent, Kind: v.Kind, Spec: v.Spec, Recipient: v.Recipient, NextFireAt: v.NextFireAt, Enabled: v.Enabled, CreatedAt: v.CreatedAt})
	}
	slices.SortFunc(list, func(a, b Schedule) int { return cmp.Or(cmp.Compare(a.CreatedAt, b.CreatedAt), cmp.Compare(a.ID, b.ID)) })
	return list, nil
}

func (s *Store) Cancel(ctx context.Context, svc schedulerproto.Services, o schedulerproto.Owner, id string) error {
	if s != nil {
		if canceled, err := s.cancelDeadline(o, id); err != nil || canceled {
			return err
		}
	}
	return svc.Cancel(ctx, o, id)
}
