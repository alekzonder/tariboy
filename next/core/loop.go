package core

import (
	"context"
	"database/sql"
	"errors"

	"slices"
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
	active := false
	for _, a := range agents {
		running, err := s.tick(ctx, a, recovering)
		active = active || running
		if err != nil {
			if recovering || ctx.Err() != nil {
				return err
			}
			s.r.opts.Logger.Error("iteration", "agent", a.Name, "err", err)
		}
	}
	// A single transient hint covers files, panes and shim output between lifecycle events.
	if active && !recovering {
		return s.r.bus.Publish("iteration.output", nil)
	}
	return nil
}

func (s *Iterations) tick(ctx context.Context, a Agent, recovering bool) (bool, error) {
	it, err := s.store.Latest(ctx, a.Name)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if it.Status == "running" {
		return true, s.r.Threads.observeAgent(ctx, it, recovering)
	}
	if recovering || !a.Running || s.reading[a.Name] || a.ResetRequired || a.SessionConflict() != "" {
		return false, nil
	}
	trigger := "mail"
	if a.IntervalSeconds > 0 && time.Since(it.EndedAt) >= time.Duration(a.IntervalSeconds)*time.Second {
		trigger = "interval"
	}
	_, err = s.launch(ctx, a, trigger, "")
	return false, err
}

func (threads *Threads) observeAgent(ctx context.Context, it Iteration, recovering bool) error {
	s := threads.r.Iterations
	spec := s.spec(it)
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
			return execution.Cancel(ctx, spec)
		}
		if spec.Features().Session && (it.Delivery == "" || it.Delivery == "pending") && binding(&it, spec.IterationDir) {
			return s.change(ctx, "bound", &it, func(tx *sql.Tx) (bool, error) { return false, iteration.Update(ctx, tx, &it) })
		}
		return nil
	}
	res, status, reason, err := readThreadResult(spec, it.Reason == "canceled")
	if status == "" {
		return err
	}
	it.Status, it.Reason, it.ExitCode = status, reason, res.ExitCode
	it.EndedAt, _ = time.Parse(time.RFC3339Nano, res.EndedAt)
	if spec.Features().Session {
		sessionResult(&it, spec.IterationDir, res, err)
	}
	return s.finish(ctx, it)
}

func (s *Iterations) finish(ctx context.Context, it Iteration) error {
	if err := s.change(ctx, "finished", &it, func(tx *sql.Tx) (bool, error) {
		if len(it.Letters) > 0 {
			if err := s.r.Mail.store.FinishDelivery(ctx, tx, it.ID, it.EndedAt, it.Status != "completed"); err != nil {
				return false, err
			}
		}
		if err := agent.EndGrants(ctx, tx, it.Agent); err != nil {
			return false, err
		}
		return s.updateSession(ctx, tx, &it)
	}); err != nil {
		return err
	}
	s.coreLog(it, "finished")
	s.r.release(it.Agent, it.ID)
	if it.Status != "completed" && it.Status != "canceled" {
		s.r.opts.Logger.Warn("iteration ended", "agent", it.Agent, "id", it.ID, "status", it.Status, "exit_code", it.ExitCode)
	}
	return nil
}

var errNoMail = errors.New("no mail pending")

func (s *Iterations) launch(ctx context.Context, a Agent, trigger, instructions string) (Iteration, error) {
	return s.r.Threads.launchAgent(ctx, a, trigger, instructions, Thread{})
}

func (threads *Threads) launchAgent(ctx context.Context, a Agent, trigger, instructions string, source Thread) (Iteration, error) {
	s := threads.r.Iterations
	if err := sessionError(a); err != nil {
		return Iteration{}, err
	}
	it := Iteration{Agent: a.Name, ExecutionMode: a.ExecutionMode, SessionPolicy: a.SessionPolicy, Harness: a.Harness, SessionID: a.SessionID, Digest: a.Digest, Trigger: trigger, Status: "running"}
	it.CWD = s.r.agentCWD(a)
	if source.ID != "" {
		it.SessionID = ""
		it.Forked = true
	} else if a.SessionPolicy == "persistent" {
		it.ThreadID = a.CurrentThreadID
	}

	it.ID = "iter_" + uuid.NewString()
	err := s.change(ctx, "started", &it, func(tx *sql.Tx) (bool, error) {
		if slices.Contains(a.Capabilities, "mail") {
			ids, err := s.r.Mail.store.Claim(ctx, tx, "agent:"+a.Name, it.ID, time.Now())
			if err != nil {
				return false, err
			}
			it.Letters = ids
		}
		if len(it.Letters) == 0 && trigger == "mail" {
			return false, errNoMail
		}
		if len(it.Letters) > 0 && trigger != "manual" {
			it.Trigger = "mail"
		}
		it.StartedAt = time.Now().UTC()
		if err := threads.reserve(ctx, tx, a, &it, source.ID); err != nil {
			return false, err
		}
		return false, iteration.Insert(ctx, tx, it)
	})
	if errors.Is(err, errNoMail) {
		return Iteration{}, nil
	}
	if err != nil {
		return Iteration{}, err
	}
	s.coreLog(it, "started")
	spec, err := s.r.prepare(ctx, a, it.ID)
	if err == nil {
		spec.Env = append(spec.Env, "TARIBOY_THREAD_ID="+it.ThreadID)
		spec.SessionID = it.SessionID
		spec.ForkSessionID = source.SessionID
		if instructions != "" {
			spec.Prompt += "\n" + instructions
		}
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
