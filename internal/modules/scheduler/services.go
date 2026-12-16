package scheduler

import (
	"context"
	"database/sql"
	"errors"

	"github.com/alekzonder/tariboy/internal/recurrence"
	p "github.com/alekzonder/tariboy/internal/schedulerproto"
	"github.com/alekzonder/tariboy/sdk/modkit"
)

func service[I, O any](m *Module, name, summary string, fn func(context.Context, *process, I) (O, error)) modkit.Service {
	return modkit.ServiceOf(name, summary, admit(m, fn))
}

func (s *process) write(ctx context.Context, o p.Owner, f func() error) error {
	g := s.gate(o.Agent)
	if !g.TryLock() {
		return errBusy
	}
	defer g.Unlock()
	if err := s.owner(ctx, o); err != nil {
		return err
	}
	return f()
}

func (m *Module) services() []modkit.Service {
	return []modkit.Service{
		service(m, p.ListService, "List scheduled letters", func(_ context.Context, s *process, o p.Owner) (p.ListResult, error) {
			rows, err := s.List(o.Agent, o.Incarnation)
			return p.ListResult{Schedules: rows}, err
		}),
		service(m, p.AddService, "Add a scheduled letter", func(ctx context.Context, s *process, in Schedule) (Schedule, error) {
			var out Schedule
			err := s.write(ctx, p.Owner{Agent: in.Agent, Incarnation: in.Incarnation}, func() error {
				if in.Recipient == "" {
					in.Recipient = p.RecipientForChannel(in.Agent, in.Channel)
				}
				in.Channel = ""
				var err error
				out, err = s.Add(in)
				return err
			})
			return out, err
		}),
		service(m, p.CancelService, "Cancel a scheduled letter", func(ctx context.Context, s *process, in p.Target) (p.CancelResult, error) {
			err := s.write(ctx, in.Owner, func() error { return s.Cancel(in.Owner.Agent, in.Owner.Incarnation, in.ID) })
			return p.CancelResult{Canceled: err == nil}, err
		}),
		service(m, p.RuleService, "Read automatic iteration schedule", func(_ context.Context, s *process, o p.Owner) (p.Summary, error) { return s.summary(o) }),
		service(m, p.SetRuleService, "Change automatic iteration schedule", func(ctx context.Context, s *process, in p.Change) (p.Summary, error) {
			var out p.Summary
			err := s.write(ctx, in.Owner, func() error {
				if err := s.change(ctx, in.Owner, in.Text); err != nil {
					return err
				}
				var err error
				out, err = s.summary(in.Owner)
				return err
			})
			return out, err
		}),
		service(m, p.SummariesService, "Read agent schedule projections", func(ctx context.Context, s *process, in p.Batch) (p.BatchResult, error) {
			var out p.BatchResult
			for _, o := range in.Owners {
				if err := ctx.Err(); err != nil {
					return out, err
				}
				v, err := s.summary(o)
				if err != nil {
					return out, err
				}
				out.Summaries = append(out.Summaries, v)
			}
			return out, nil
		}),
		service(m, p.PendingService, "Read missed one-time schedules", func(_ context.Context, s *process, o p.Owner) (p.PendingResult, error) {
			items, err := s.pending(o)
			return p.PendingResult{Items: items}, err
		}),
		service(m, p.ResolveService, "Resolve a missed one-time schedule", func(ctx context.Context, s *process, in p.Decision) (p.Resolution, error) {
			var out p.Resolution
			err := s.write(ctx, in.Owner, func() error {
				var err error
				out, err = s.resolve(ctx, in.Owner, in.ID, in.Action)
				return err
			})
			return out, err
		}),
	}
}

func (s *process) summary(o p.Owner) (p.Summary, error) {
	var r timer
	err := r.scan(s.db.QueryRow(timerQuery+" WHERE agent=? AND incarnation=?", o.Agent, o.Incarnation))
	out := p.Summary{Agent: o.Agent, Incarnation: o.Incarnation, Schedule: r.Text}
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil || r.phase != "" {
		return out, err
	}
	if next, ok := recurrence.NextRRule(r.Text, s.clock(), s.location); ok {
		out.ScheduleNextAt = modkit.FormatTime(next)
	}
	return out, err
}
