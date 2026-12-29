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
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/google/uuid"
)

func (r *Runtime) run(ctx context.Context) {
	defer close(r.loopDone)
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	cleanup := time.NewTicker(time.Hour)
	defer cleanup.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-cleanup.C:
			r.Threads.cleanupAttachments(ctx, false)
		case <-ticker.C:
		case <-r.wake:
		}
		if err := r.Threads.poll(ctx, false); err != nil && ctx.Err() == nil {
			r.opts.Logger.Error("thread poll failed")
		}
		if err := r.Mail.expire(ctx); err != nil && ctx.Err() == nil {
			r.opts.Logger.Error("mail expiration", "err", err)
		}
		r.mu.Lock()
		err := r.Iterations.schedule(ctx)
		r.mu.Unlock()
		if err != nil && ctx.Err() == nil {
			r.opts.Logger.Error("iteration loop", "err", err)
		}
	}
}

func (s *Iterations) schedule(ctx context.Context) error {
	agents, err := s.r.Agents.List(ctx)
	if err != nil {
		return err
	}
	for _, a := range agents {
		if !a.Running || s.reading[a.Name] || a.ResetRequired || a.SessionConflict() != "" {
			continue
		}
		if err := s.tick(ctx, a); err != nil {
			if ctx.Err() != nil {
				return err
			}
			s.r.opts.Logger.Error("iteration", "agent", a.Name, "err", err)
		}
	}
	return nil
}

func (s *Iterations) tick(ctx context.Context, a Agent) error {
	it, err := s.store.Latest(ctx, a.Name)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if it.Status == "running" {
		return nil
	}
	trigger := "mail"
	if a.IntervalSeconds > 0 && time.Since(it.EndedAt) >= time.Duration(a.IntervalSeconds)*time.Second {
		trigger = "interval"
	}
	_, err = s.launch(ctx, a, trigger, "")
	return err
}

func (threads *Threads) observeAgent(ctx context.Context, t Thread, active, recovering bool) error {
	s := threads.r.Iterations
	it, err := s.Get(ctx, t.IterationID)
	if err != nil {
		return err
	}
	if it.Status != "running" || it.ThreadID != t.ID {
		return nil
	}
	spec := s.spec(it)
	if active {
		if recovering {
			if err := s.r.restoreTools(it.Agent, it.ID); err != nil {
				return err
			}
		}
		if spec.Features().Session && (it.Delivery == "" || it.Delivery == "pending") && binding(&it, spec.IterationDir) {
			return s.change(ctx, "bound", &it, func(tx *sql.Tx) (bool, error) { return s.updateSession(ctx, tx, &it) })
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
	return s.r.Threads.launchAgent(ctx, a, trigger, instructions, Thread{}, nil, AgentAttachment{})
}

func (threads *Threads) launchAgent(ctx context.Context, a Agent, trigger, instructions string, source Thread, change *EnvironmentChange, file AgentAttachment) (Iteration, error) {
	s := threads.r.Iterations
	if err := sessionError(a); err != nil {
		return Iteration{}, err
	}
	it := Iteration{Agent: a.Name, ExecutionMode: a.ExecutionMode, SessionPolicy: a.SessionPolicy, Harness: a.Harness, SessionID: a.SessionID, Digest: a.Digest, Trigger: trigger, Status: "running"}
	it.CWD = s.r.agentCWD(a)
	it.Model, it.Effort, it.PermissionMode = a.Model, a.Effort, a.PermissionMode
	if source.ID != "" {
		it.SessionID = ""
		it.Forked = true
	} else if a.SessionPolicy == "persistent" {
		it.ThreadID = a.CurrentThreadID
	}

	it.ID = "iter_" + uuid.NewString()
	var plan *resourcePlan
	var batch AttachmentBatch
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
		var err error
		plan, err = threads.reserve(ctx, tx, a, &it, source.ID, change)
		if err != nil {
			return false, err
		}
		if file.BatchID != "" {
			batch, err = threads.pinAgentAttachments(ctx, tx, it, instructions, file)
			if err != nil {
				return false, err
			}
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
	spec, err := threads.prepareAgent(ctx, a, it.ID, batch)
	if err == nil {
		spec.Env = append(spec.Env, "TARIBOY_THREAD_ID="+it.ThreadID)
		spec.SessionID = it.SessionID
		spec.Image = plan.image
		spec.Image.ImageName = a.Image
		spec.ForkSessionID = source.SessionID
		if instructions != "" {
			if instructions == batch.Suffix {
				spec.Prompt += "\n"
			}
			spec.Prompt += "\n" + instructions
		}
		err = execution.Launch(ctx, spec)
	}
	if err != nil {
		// Launch returns errors only before handing the prompt to a running shim.
		if batch.BatchID != "" {
			threads.discardAttachments(context.WithoutCancel(ctx), batch.BatchID)
		}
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

func (s *Threads) prepareAgent(ctx context.Context, a Agent, id string, batch AttachmentBatch) (execution.Spec, error) {
	spec, err := s.r.prepare(ctx, a, id)
	if batch.BatchID == "" {
		return spec, err
	}
	if err == nil {
		err = s.checkAttachmentFiles(batch)
	}
	if err == nil && !rpckit.Authorized(ctx) {
		err = ErrAttachmentDenied
	}
	return spec, err
}
