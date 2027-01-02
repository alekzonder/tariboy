package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/execution"
	"github.com/alekzonder/tariboy/next/core/shim"
	"github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
)

func (s *Threads) target(t Thread) shim.SessionTarget {
	// Keep the socket path short and reconnect to shims launched before run IDs had a prefix.
	socket := s.r.socket(t.RunID, "thread")
	if !strings.HasPrefix(t.RunID, "run_") {
		socket = filepath.Join(s.r.opts.RuntimeDir, "t"+t.RunID)
	}
	return shim.SessionTarget{Owner: t.ID, Run: t.RunID, Socket: socket}
}
func (s *Threads) dir(t Thread) string { return filepath.Join(s.r.opts.BaseDir, "sessions", t.RunID) }
func (s *Threads) active(t Thread) (bool, error) {
	return execution.Active(execution.Spec{IterationDir: s.dir(t)})
}

// Active verifies a proxy lease against both the registered run and its lock.
func (s *Threads) Active(ctx context.Context, id, run string) (bool, error) {
	m, err := s.store.Get(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil || m.Agent != "" || m.RunID != run || run == "" {
		return false, err
	}
	return s.active(Thread{Metadata: m})
}

func (s *Threads) snapshot(ctx context.Context, t *Thread) error {
	if t.Agent != "" {
		return s.snapshotAgent(ctx, t)
	}
	if t.process() {
		return s.snapshotProcess(ctx, t)
	}
	ctx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	r, err := s.target(*t).Call(ctx, shim.SessionRequest{Method: "status"})
	if err != nil {
		if t.Status != "starting" {
			t.Status = "uncertain"
		}
		return nil
	}
	if t.SessionID != "" && t.SessionID != r.SessionID {
		return harnesskit.ErrInvalid
	}
	t.Status, t.Reason, t.SessionID = r.State, r.Outcome, r.SessionID
	t.Resume, t.History, t.Steering = r.Resume, r.History, r.Steering
	t.RequestID, t.Permissions = r.RequestID, r.Permissions
	if r.NativeTitle != nil {
		t.NativeTitle = *r.NativeTitle
	}
	return nil
}

// A turn can finish and another reach the same status between polls.
func (t Thread) requestIDs() []string {
	if t.RequestID == "" && len(t.Permissions) == 0 {
		return nil
	}
	ids := make([]string, 1, 1+len(t.Permissions))
	ids[0] = t.RequestID
	for _, p := range t.Permissions {
		ids = append(ids, p.PermissionID)
	}
	slices.Sort(ids[1:])
	return ids
}

func (s *Threads) poll(ctx context.Context, recovering bool) error {
	list, err := s.store.List(ctx, "", true)
	if err != nil {
		return err
	}
	var agents, output bool
	for _, m := range list {
		t := Thread{Metadata: m}
		agents = agents || t.Agent != ""
		output = output || t.Agent == "" && (t.process() || t.Status == "generating")
		if err := s.observe(ctx, t, recovering); err != nil && !errors.Is(err, harnesskit.ErrBusy) {
			if recovering || ctx.Err() != nil {
				return err
			}
			s.r.opts.Logger.Error("thread observation failed", "id", t.ID, "err", err)
		}
	}
	if agents && !recovering {
		if err := s.r.bus.Publish("iteration.output", nil); err != nil {
			return err
		}
	}
	if output {
		return s.r.bus.Publish("thread.output", nil)
	}
	return nil
}

// Start already holds the agent lifecycle lock during recovery.
func (s *Threads) observe(ctx context.Context, t Thread, recovering bool) error {
	if t.Agent != "" && !recovering {
		s.r.mu.Lock()
		defer s.r.mu.Unlock()
		current, err := s.store.Get(ctx, t.ID)
		if err != nil {
			return err
		}
		if current.RunID != t.RunID {
			return nil
		}
		t.Metadata = current
	} else if t.Agent == "" {
		if _, ok := s.busy.Load(t.ID); ok {
			return nil
		}
	}
	spec := s.processSpec(t)
	active, err := execution.Active(spec)
	if err != nil {
		return err
	}
	if active && !recovering && s.r.shimPolls != nil {
		select {
		case s.r.shimPolls <- shimPoll{target: spec.Target(), session: spec.Features().Session}:
		default:
		}
	}
	if active && t.Reason == "canceled" && !recovering && (t.Agent != "" || t.process()) {
		return execution.Cancel(ctx, spec)
	}
	if t.Agent != "" {
		return s.observeAgent(ctx, t, active, recovering)
	}
	return s.observeStandalone(ctx, t, active)
}

func (s *Threads) observeStandalone(ctx context.Context, t Thread, active bool) error {
	m := t.Metadata
	var ids []string
	if active {
		if err := s.snapshot(ctx, &t); err != nil {
			return err
		}
		ids = t.requestIDs()
		last, _ := s.observed.Load(m.RunID)
		previous, _ := last.([]string)
		if t.Status == m.Status && t.Reason == m.Reason && t.SessionID == m.SessionID && t.NativeTitle == m.NativeTitle && slices.Equal(previous, ids) {
			return nil
		}
	}
	err := s.withThread(ctx, m.ID, true, func(ctx context.Context, current *Thread) error {
		if !active || current.RunID != m.RunID || !current.UpdatedAt.Equal(m.UpdatedAt) {
			return nil
		}
		if err := s.save(ctx, &t); err != nil {
			return err
		}
		s.observed.Store(m.RunID, ids)
		return nil
	})
	return err
}

func (s *Threads) ensure(ctx context.Context, t *Thread, change *EnvironmentChange) (err error) {
	ctx, end := s.r.begin(ctx, "core.thread.ensure", attribute.String("thread_id", t.ID), attribute.String("run_id", t.RunID))
	defer func() { end(err) }()
	if t.Status == "lost" || t.ParentThreadID != "" && t.SessionID == "" && t.RunID == "" {
		return harnesskit.ErrSessionLost
	}
	if change != nil {
		return s.openThread(ctx, t, "", "", change)
	}
	if t.RunID != "" {
		if t.Proxied != (s.r.opts.PrepareThreadMode != nil || s.r.opts.PrepareProxy != nil) {
			return errors.New("unload the thread to apply proxy changes")
		}
		if t.Status == "starting" || t.Status == "uncertain" {
			return harnesskit.ErrBusy
		}
		return nil
	}
	if t.SessionID != "" && t.Resume != harnesskit.Supported {
		return harnesskit.ErrSessionLost
	}
	return s.launchThread(ctx, t, "")
}

func (s *Threads) launchThread(ctx context.Context, t *Thread, prompt string) error {
	return s.openThread(ctx, t, prompt, "", nil)
}

func (s *Threads) openThread(ctx context.Context, t *Thread, prompt, forkID string, change *EnvironmentChange) (err error) {
	ctx, end := s.r.begin(ctx, "core.thread.launch", attribute.String("thread_id", t.ID))
	defer func() { end(err) }()
	s.r.mu.Lock()
	started := s.r.loopDone != nil
	s.r.mu.Unlock()
	if !started {
		return errors.New("runtime not running")
	}
	var plan *resourcePlan
	if change != nil {
		plan, err = s.prepareChange(ctx, t, change)
	} else {
		plan, err = s.planResources(ctx, s.r.store.DB, *t, nil)
	}
	if err != nil {
		return err
	}
	o := s.r.opts
	t.RunID, t.Status, t.Reason, t.ExitCode = "run_"+uuid.NewString(), "starting", "", nil
	s.r.annotate(ctx, attribute.String("run_id", t.RunID))
	t.Proxied = o.PrepareThreadMode != nil || o.PrepareProxy != nil
	if err := s.saveWithResources(ctx, t, plan); err != nil {
		return err
	}
	var url string
	if o.PrepareThreadMode != nil {
		url, err = o.PrepareThreadMode(ctx, t.ID, t.RunID, t.Harness, t.ExecutionMode)
		if (err != nil || url == "") && len(diagnostickit.Public(err)) == 0 {
			err = diagnostickit.New("proxy.lease", fmt.Sprintf("%s %s: proxy lease unavailable", t.Harness, t.ExecutionMode))
		}
	}
	if err == nil {
		spec := s.processSpec(*t)
		spec.Prompt, spec.ProxyURL, spec.ForkSessionID = prompt, url, forkID
		spec.Image = plan.image
		err = execution.Launch(ctx, spec)
	}
	if err != nil {
		t.Status, t.Reason = "failed", "launch failed"
		return errors.Join(err, s.releaseThread(context.WithoutCancel(ctx), t))
	}
	if t.process() {
		s.r.signal()
		return nil
	}
	return s.waitReady(ctx, t)
}

func (s *Threads) waitReady(ctx context.Context, t *Thread) (err error) {
	ctx, end := s.r.begin(ctx, "core.thread.ready", attribute.String("thread_id", t.ID), attribute.String("run_id", t.RunID))
	defer func() { end(err) }()
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	for {
		if err := s.snapshot(ctx, t); err != nil {
			return err
		}
		if t.Status == "ready" {
			return s.save(ctx, t)
		}
		active, err := s.active(*t)
		if err != nil {
			return err
		}
		if !active {
			if err := s.finish(ctx, t); err != nil {
				return err
			}
			return (shim.SessionReply{Error: t.Reason}).Err()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func (s *Threads) waitStopped(ctx context.Context, t *Thread) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for {
		active, err := s.active(*t)
		if err != nil {
			return err
		}
		if !active {
			return s.finish(ctx, t)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// Only consume results after the lock is free. Preserve native identity even
// when the process disappears without publishing a result.
func (s *Threads) finish(ctx context.Context, t *Thread) (err error) {
	ctx, end := s.r.begin(ctx, "core.thread.finish", attribute.String("thread_id", t.ID), attribute.String("run_id", t.RunID))
	defer func() { end(err) }()
	if t.process() {
		res, status, reason, err := readThreadResult(s.processSpec(*t), t.Reason == "canceled")
		if status == "" {
			return err
		}
		t.Status, t.Reason, t.ExitCode = status, reason, &res.ExitCode
		return s.releaseThread(ctx, t)
	}
	data, err := os.ReadFile(filepath.Join(s.dir(*t), "session.json"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var r shim.SessionReply
	t.Status, t.Reason = "interrupted", harnesskit.ErrClosed.Error()
	if json.Unmarshal(data, &r) == nil && r.Owner == t.ID && r.Run == t.RunID {
		if r.SessionID != "" && (t.SessionID == "" || r.SessionID == t.SessionID) {
			t.SessionID, t.Resume, t.History = r.SessionID, r.Resume, r.History
			if r.NativeTitle != nil {
				t.NativeTitle = *r.NativeTitle
			}
			if r.State == "unloaded" {
				t.Status, t.Reason = "unloaded", r.Outcome
			}
		}
		if r.Err() != nil {
			t.Reason = r.Err().Error()
		}
		if errors.Is(r.Err(), harnesskit.ErrSessionLost) {
			t.Status = "lost"
		}
	}
	if t.SessionID != "" && t.Resume == harnesskit.Unsupported {
		t.Status = "lost"
	}
	return s.releaseThread(ctx, t)
}

func (s *Threads) releaseThread(ctx context.Context, t *Thread) error {
	s.r.annotate(ctx, attribute.String("thread_status", t.Status))
	run := t.RunID
	var started string
	if s.processStarted(*t) {
		started = run
	}
	t.LastRunID, t.RunID = run, ""
	if err := s.saveThread(ctx, t, nil, started); err != nil {
		return err
	}
	s.observed.Delete(run)
	if f := s.r.opts.FinishedThread; f != nil {
		f(t.ID, run)
	}
	return nil
}
