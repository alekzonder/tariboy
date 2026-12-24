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
	if err != nil || m.RunID != run || run == "" {
		return false, err
	}
	return s.active(Thread{Metadata: m})
}

func (s *Threads) snapshot(ctx context.Context, t *Thread) error {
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
	t.Resume, t.History = r.Resume, r.History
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

func (s *Threads) poll(ctx context.Context) error {
	list, err := s.store.List(ctx, "", true)
	if err != nil {
		return err
	}
	for _, m := range list {
		if _, ok := s.busy.Load(m.ID); ok {
			continue
		}
		t := Thread{Metadata: m}
		active, err := s.active(t)
		if err != nil {
			return err
		}
		var ids []string
		if active {
			if err = s.snapshot(ctx, &t); err != nil {
				return err
			}
			ids = t.requestIDs()
			last, _ := s.observed.Load(m.RunID)
			previous, _ := last.([]string)
			if t.Status == m.Status && t.Reason == m.Reason && t.SessionID == m.SessionID && t.NativeTitle == m.NativeTitle && slices.Equal(previous, ids) {
				continue
			}
		}
		err = s.withThread(ctx, m.ID, true, func(ctx context.Context, current *Thread) error {
			if !active || current.RunID != m.RunID || !current.UpdatedAt.Equal(m.UpdatedAt) {
				return nil
			}
			if err := s.save(ctx, &t); err != nil {
				return err
			}
			s.observed.Store(m.RunID, ids)
			return nil
		})
		if err != nil && !errors.Is(err, harnesskit.ErrBusy) {
			return err
		}
	}
	return nil
}

func (s *Threads) ensure(ctx context.Context, t *Thread) error {
	if t.Status == "lost" {
		return harnesskit.ErrSessionLost
	}
	if t.RunID != "" {
		if t.Proxied != (s.r.opts.PrepareThread != nil) {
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
	s.r.mu.Lock()
	started := s.r.loopDone != nil
	s.r.mu.Unlock()
	if !started {
		return errors.New("runtime not running")
	}
	o := s.r.opts
	t.RunID, t.Status, t.Reason = "run_"+uuid.NewString(), "starting", ""
	t.Proxied = o.PrepareThread != nil
	if err := s.save(ctx, t); err != nil {
		return err
	}
	spec := execution.SessionSpec{ShimBin: o.ShimBin, Env: o.Environment, SessionConfig: shim.SessionConfig{
		SessionTarget: s.target(*t), Config: native(t.Config, t.SessionID), Dir: s.dir(*t), Idle: o.ThreadIdleTimeout,
	}}
	if o.PrepareThread != nil {
		url, err := o.PrepareThread(ctx, t.ID, t.RunID, t.Harness)
		if err != nil || url == "" {
			if len(diagnostickit.Public(err)) == 0 {
				caps, _ := harnesskit.Catalog(t.Harness, "session")
				err = diagnostickit.New("proxy.lease", fmt.Sprintf("%s session requires version %s: provider key or lease unavailable", caps.Harness, caps.VerifiedVersion))
			}
			return errors.Join(err, s.finish(context.WithoutCancel(ctx), t))
		}
		spec.ProxyURL = url
	}
	if err := execution.LaunchSession(ctx, spec); err != nil {
		return errors.Join(err, s.finish(context.WithoutCancel(ctx), t))
	}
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
func (s *Threads) finish(ctx context.Context, t *Thread) error {
	run := t.RunID
	data, err := os.ReadFile(filepath.Join(s.dir(*t), "session.json"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var r shim.SessionReply
	t.Status, t.Reason = "interrupted", harnesskit.ErrClosed.Error()
	if json.Unmarshal(data, &r) == nil && r.Owner == t.ID && r.Run == run {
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
	t.RunID = ""
	if err := s.save(ctx, t); err != nil {
		return err
	}
	s.observed.Delete(run)
	if f := s.r.opts.FinishedThread; f != nil {
		f(t.ID, run)
	}
	return nil
}
