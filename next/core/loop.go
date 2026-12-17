package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/agent"
	"github.com/alekzonder/tariboy/next/core/internal/execution"
	"github.com/alekzonder/tariboy/next/core/internal/iteration"
	"github.com/google/uuid"
)

func (r *Runtime) run(ctx context.Context) {
	defer close(r.loopDone)
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-r.wake:
		}
		if err := r.Threads.poll(ctx); err != nil && ctx.Err() == nil {
			r.opts.Logger.Error("thread poll failed")
		}
		if err := r.Mail.expire(ctx); err != nil && ctx.Err() == nil {
			r.opts.Logger.Error("mail expiration", "err", err)
		}
		r.mu.Lock()
		err := r.Iterations.poll(ctx, false)
		r.mu.Unlock()
		if err != nil && ctx.Err() == nil {
			r.opts.Logger.Error("iteration loop", "err", err)
		}
	}
}

func (s *Iterations) recover(ctx context.Context) error { return s.poll(ctx, true) }

func (s *Iterations) poll(ctx context.Context, recovering bool) error {
	agents, err := s.r.Agents.List(ctx)
	if err != nil {
		return err
	}
	for _, a := range agents {
		if err := s.tick(ctx, a, recovering); err != nil {
			if recovering || ctx.Err() != nil {
				return err
			}
			s.r.opts.Logger.Error("iteration", "agent", a.Name, "err", err)
		}
	}
	return nil
}

func (s *Iterations) tick(ctx context.Context, a Agent, recovering bool) error {
	it, err := s.store.Latest(ctx, a.Name)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if it.Status == "running" {
		return s.observe(ctx, it, recovering)
	}
	if recovering || !a.Running {
		return nil
	}
	trigger := "mail"
	if a.IntervalSeconds > 0 && time.Since(it.EndedAt) >= time.Duration(a.IntervalSeconds)*time.Second {
		trigger = "interval"
	}
	_, err = s.launch(ctx, a, trigger)
	return err
}

func (s *Iterations) observe(ctx context.Context, it Iteration, recovering bool) error {
	spec := s.r.spec(it.Agent, it.ID)
	active, err := execution.Active(spec)
	if err != nil {
		return err
	}
	if active {
		if recovering {
			if err := s.r.restoreTools(it.Agent, it.ID); err != nil {
				return err
			}
		}
		if it.Reason == "canceled" && !recovering {
			return execution.Kill(spec)
		}
		return nil
	}
	res, err := execution.Result(spec)
	if err != nil {
		var pathErr *os.PathError
		if errors.As(err, &pathErr) && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		it.Status, it.Reason, it.ExitCode, it.EndedAt = "lost", "shim exited without a valid result", -1, time.Now().UTC()
	} else {
		it.EndedAt, _ = time.Parse(time.RFC3339Nano, res.EndedAt)
		it.ExitCode = res.ExitCode
		switch {
		case res.TerminationReason == "hard_timeout":
			it.Status, it.Reason = "timeout", res.TerminationReason
		case it.Reason == "canceled":
			it.Status = "canceled"
		case res.ExitCode != 0:
			it.Status, it.Reason = "failed", res.TerminationReason
		default:
			it.Status = "completed"
		}
	}
	return s.finish(ctx, it)
}

func (s *Iterations) finish(ctx context.Context, it Iteration) error {
	if err := s.change(ctx, "finished", &it, iteration.Update); err != nil {
		return err
	}
	s.r.release(it.Agent, it.ID)
	if it.Status != "completed" && it.Status != "canceled" {
		s.r.opts.Logger.Warn("iteration ended", "agent", it.Agent, "id", it.ID, "status", it.Status, "exit_code", it.ExitCode)
	}
	return nil
}

var errNoMail = errors.New("no mail pending")

func (s *Iterations) launch(ctx context.Context, a Agent, trigger string) (Iteration, error) {
	it := Iteration{Agent: a.Name, Digest: a.Digest, Trigger: trigger, Status: "running"}
	var prompt strings.Builder
	err := s.change(ctx, "started", &it, func(ctx context.Context, tx *sql.Tx, it *Iteration) error {
		ids, err := agent.Pending(ctx, tx, a.Name)
		if err != nil {
			return err
		}
		if len(ids) == 0 && trigger == "mail" {
			return errNoMail
		}
		if len(ids) > 0 {
			if trigger != "manual" {
				it.Trigger = "mail"
			}
			it.Letters = ids
			prompt.WriteString("Inbox:\n")
			enc := json.NewEncoder(&prompt)
			for _, id := range ids {
				letter, err := s.r.Mail.store.Read(ctx, tx, "agent:"+a.Name, id)
				if err != nil {
					return err
				}
				if err := enc.Encode(letter); err != nil {
					return err
				}
			}
			if err := agent.Consume(ctx, tx, a.Name, ids[len(ids)-1]); err != nil {
				return err
			}
		}
		it.ID = uuid.NewString()
		it.StartedAt = time.Now().UTC()
		return iteration.Insert(ctx, tx, *it)
	})
	if errors.Is(err, errNoMail) {
		return Iteration{}, nil
	}
	if err != nil {
		return Iteration{}, err
	}
	spec, err := s.r.prepare(ctx, a, it.ID, prompt.String())
	if err == nil {
		err = execution.Launch(ctx, spec)
	}
	if err != nil {
		it.Status, it.Reason, it.ExitCode, it.EndedAt = "failed", "launch failed", -1, time.Now().UTC()
		// Host preparation errors may contain secrets. Only the caller of
		// a manual launch receives them. finish logs the public outcome.
		if trigger != "manual" {
			err = nil
		}
		return it, errors.Join(err, s.finish(context.WithoutCancel(ctx), it))
	}
	return it, nil
}
