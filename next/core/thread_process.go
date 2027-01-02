package core

import (
	"context"
	"errors"
	"net"
	"os"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/execution"
	"github.com/alekzonder/tariboy/next/core/shim"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"go.opentelemetry.io/otel/attribute"
)

// readThreadResult requires a released startup lock. An empty status means retry the read.
func readThreadResult(spec execution.Spec, canceled bool) (shim.IterationResult, string, string, error) {
	res, err := execution.Result(spec)
	if err != nil {
		var pathErr *os.PathError
		if errors.As(err, &pathErr) && !errors.Is(err, os.ErrNotExist) {
			return res, "", "", err
		}
		res.ExitCode, res.EndedAt = -1, time.Now().UTC().Format(time.RFC3339Nano)
		return res, "lost", "shim exited without a valid result", err
	}
	switch {
	case res.TerminationReason == "hard_timeout":
		return res, "timeout", res.TerminationReason, nil
	case canceled:
		return res, "canceled", "canceled", nil
	case res.ExitCode != 0:
		return res, "failed", res.TerminationReason, nil
	default:
		return res, "completed", "", nil
	}
}

func (t Thread) process() bool { return !harnesskit.DescribeMode(t.ExecutionMode).Session }

func (s *Threads) processSpec(t Thread) execution.Spec {
	if t.Agent != "" {
		spec := s.r.spec(t.Agent, t.IterationID)
		spec.Mode = t.ExecutionMode
		return spec
	}
	return execution.Spec{
		Standalone: true, PrepareProxy: s.r.opts.PrepareProxy, Agent: t.ID, IterationID: t.RunID, IterationDir: s.dir(t), Socket: s.target(t).Socket,
		Mode: t.ExecutionMode, Harness: t.Harness, Model: t.Model, Effort: t.Effort, PermissionMode: t.PermissionMode,
		SessionID: t.SessionID, HarnessOptions: t.HarnessOptions, Idle: s.r.opts.ThreadIdleTimeout,
		CWD: t.CWD, ShimBin: s.r.opts.ShimBin, Env: s.r.opts.Environment,
	}
}

// Start runs a fresh command in a standalone process thread, without replaying prior input.
func (s *Threads) Start(ctx context.Context, id, prompt string) (started Thread, err error) {
	ctx, end := s.r.begin(ctx, "core.thread.start", attribute.String("thread_id", id))
	defer func() { end(err) }()
	if prompt == "" {
		return Thread{}, harnesskit.ErrInvalid
	}
	err = s.change(ctx, id, func(ctx context.Context, t *Thread) error {
		if t.Agent != "" || !t.process() {
			return harnesskit.ErrUnsupported
		}
		if t.RunID != "" {
			return harnesskit.ErrBusy
		}
		if t.ArchivedAt != "" {
			return errArchived
		}
		if err := s.launchThread(ctx, t, prompt); err != nil {
			return err
		}
		started = t.withActions()
		return nil
	})
	return started, err
}

func (s *Threads) sendProcess(ctx context.Context, t *Thread, p ThreadSend) (err error) {
	ctx, end := s.r.begin(ctx, "core.thread.process", attribute.String("thread_id", t.ID), attribute.String("run_id", t.RunID))
	defer func() { end(err) }()
	if p.RequestID != "" || p.RunID != t.RunID || t.Reason == "canceled" {
		return harnesskit.ErrBusy
	}
	if p.ClientRequestID != "" {
		return harnesskit.ErrUnsupported
	}
	if t.Status == "new" && t.RunID == "" {
		return s.openThread(ctx, t, p.Text, "", p.Environment)
	}
	if t.RunID == "" || t.Proxied != (s.r.opts.PrepareThreadMode != nil || s.r.opts.PrepareProxy != nil) {
		return harnesskit.ErrBusy
	}
	spec := s.processSpec(*t)
	if !spec.Features().Send {
		return harnesskit.ErrUnsupported
	}
	return execution.Send(ctx, spec, p.Text)
}

func (s *Threads) snapshotProcess(ctx context.Context, t *Thread) error {
	st, err := execution.Status(ctx, s.processSpec(*t))
	if err == nil && st.Running && st.PID > 0 {
		t.Status = "running"
	} else if t.Status != "starting" {
		t.Status = "uncertain"
	}
	return nil
}

func (s *Threads) cancelProcess(ctx context.Context, t *Thread) error {
	if _, err := execution.Result(s.processSpec(*t)); err == nil {
		return harnesskit.ErrBusy
	}
	t.Reason = "canceled"
	if err := s.save(ctx, t); err != nil {
		return err
	}
	s.r.signal()
	return nil
}

func (s *Threads) terminal(ctx context.Context, id, run string) (execution.Spec, error) {
	m, err := s.store.Get(ctx, id)
	if err != nil {
		return execution.Spec{}, err
	}
	if run == "" || m.RunID != run || m.Reason == "canceled" {
		return execution.Spec{}, harnesskit.ErrBusy
	}
	if m.Agent != "" {
		return s.r.Iterations.live(ctx, m.IterationID)
	}
	if m.Proxied != (s.r.opts.PrepareThreadMode != nil || s.r.opts.PrepareProxy != nil) {
		return execution.Spec{}, harnesskit.ErrBusy
	}
	spec := s.processSpec(Thread{Metadata: m})
	if !spec.Features().Terminal {
		return execution.Spec{}, harnesskit.ErrUnsupported
	}
	return spec, nil
}

func (s *Threads) Screen(ctx context.Context, id, run string) (string, error) {
	spec, err := s.terminal(ctx, id, run)
	if err != nil {
		return "", err
	}
	return execution.Screen(spec)
}
func (s *Threads) SendKeys(ctx context.Context, id, run string, items []harnesskit.KeyItem) error {
	spec, err := s.terminal(ctx, id, run)
	if err != nil {
		return err
	}
	return execution.SendKeys(s.r.shimContext(ctx), spec, items)
}
func (s *Threads) Attach(ctx context.Context, id, run string, cols, rows int) (net.Conn, error) {
	spec, err := s.terminal(ctx, id, run)
	if err != nil {
		return nil, err
	}
	return execution.Attach(spec, cols, rows)
}
func (s *Threads) Resize(ctx context.Context, id, run string, cols, rows int) error {
	spec, err := s.terminal(ctx, id, run)
	if err != nil {
		return err
	}
	return execution.Resize(s.r.shimContext(ctx), spec, cols, rows)
}

// Logs reads the current run or, after exit, the last run's private journal.
func (s *Threads) Logs(ctx context.Context, id, stream string) ([]byte, error) {
	m, err := s.store.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.logs(Thread{Metadata: m}, stream)
}
func (s *Threads) logs(t Thread, stream string) ([]byte, error) {
	if t.RunID == "" {
		t.RunID = t.LastRunID
	}
	if t.RunID == "" {
		return nil, nil
	}
	return runLogs(s.processSpec(t), stream)
}

// Output uses one observed run for the whole snapshot, including the journal fallback.
func (s *Threads) Output(ctx context.Context, id string) (IterationOutput, error) {
	t, err := s.Get(ctx, id)
	if err != nil {
		return IterationOutput{}, err
	}
	out := IterationOutput{ID: id, Status: t.Status, CWD: t.CWD}
	if t.RunID != "" {
		features := harnesskit.DescribeMode(t.ExecutionMode)
		switch {
		case features.Session:
			r, e := s.processSpec(t).Target().Call(ctx, shim.SessionRequest{Method: "watch"})
			if e == nil {
				out.Events, out.Permissions, out.Gap = r.Events, r.Permissions, r.Gap
				if t.Reason == "canceled" {
					out.Permissions = nil
				}
				return out.bounded()
			}
		case features.Terminal:
			if text, e := s.Screen(ctx, id, t.RunID); e == nil {
				out.Text = text
				return out, nil
			}
		}
	}
	data, err := s.logs(t, "")
	out.Text = string(data)
	return out, err
}
