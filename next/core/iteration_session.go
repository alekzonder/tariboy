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
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/agent"
	"github.com/alekzonder/tariboy/next/core/internal/execution"
	"github.com/alekzonder/tariboy/next/core/internal/iteration"
	"github.com/alekzonder/tariboy/next/core/shim"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
)

func (s *Iterations) target(it Iteration) shim.SessionTarget {
	return shim.SessionTarget{Owner: it.Agent, Run: it.ID, Socket: s.r.socket(it.ID, "shim")}
}

func (s *Iterations) launchSession(ctx context.Context, it Iteration, a Agent, spec execution.Spec) error {
	c := shim.SessionConfig{SessionTarget: s.target(it), Dir: spec.IterationDir, Deadline: spec.Deadline, Policy: a.SessionPolicy, ProxyURL: spec.ProxyURL,
		Config: harnesskit.Config{Harness: a.Harness, SessionID: a.SessionID, CWD: spec.CWD, Model: a.Model, Effort: a.Effort, PermissionMode: a.PermissionMode}}
	c.Config.Env = spec.Env
	prompt, err := c.Config.PrepareImage(ctx, c.Dir, spec.Prompt, a.SessionID == "", spec.Image)
	if err != nil {
		return err
	}
	c.Prompt = prompt
	return execution.LaunchSession(ctx, execution.SessionSpec{SessionConfig: c, ShimBin: spec.ShimBin, Env: c.Config.Env})
}

func (s *Iterations) Send(ctx context.Context, id, text string) error {
	it, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if it.ExecutionMode != "tmux" && it.ExecutionMode != "session" {
		return harnesskit.ErrUnsupported
	}
	if it.Status != "running" || it.Reason == "canceled" {
		return harnesskit.ErrBusy
	}
	if it.ExecutionMode == "tmux" {
		return execution.Send(s.r.spec(it.Agent, id), text)
	}
	target := s.target(it)
	if it.Delivery == "" || it.Delivery == "pending" {
		if err := s.waitForTurn(ctx, it.ID, target); err != nil {
			return err
		}
	}
	_, err = target.Call(ctx, shim.SessionRequest{Method: "steer", Text: text})
	return err
}

// A running row can precede both the socket and the first turn. Only poll
// status during startup, never replay a write with an uncertain result.
func (s *Iterations) waitForTurn(ctx context.Context, id string, target shim.SessionTarget) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		status, err := target.Call(ctx, shim.SessionRequest{Method: "status"})
		if err == nil {
			if status.State != "generating" {
				return harnesskit.ErrBusy
			}
			return nil
		}
		if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, harnesskit.ErrBusy) {
			return harnesskit.ErrBusy
		}
		select {
		case <-ctx.Done():
			return harnesskit.ErrBusy
		case <-ticker.C:
			it, err := s.Get(ctx, id)
			if err != nil || it.Status != "running" || it.Reason == "canceled" {
				return harnesskit.ErrBusy
			}
		}
	}
}

// Screen captures the current private tmux pane and its bounded scrollback.
func (s *Iterations) Screen(ctx context.Context, id string) (string, error) {
	spec, err := s.live(ctx, id)
	if err != nil {
		return "", err
	}
	return execution.Screen(spec)
}

// SendKeys writes ordered text or named keys without adding Enter.
func (s *Iterations) SendKeys(ctx context.Context, id string, items []harnesskit.KeyItem) error {
	spec, err := s.live(ctx, id)
	if err != nil {
		return err
	}
	return execution.SendKeys(spec, items)
}

type IterationHistory struct {
	Scope  string             `json:"scope"`
	Events []harnesskit.Event `json:"events"`
}

// Watch reads the running session's bounded event buffer without replaying history.
func (s *Iterations) Watch(ctx context.Context, id string, after uint64) (ThreadBatch, error) {
	it, err := s.Get(ctx, id)
	if err != nil {
		return ThreadBatch{}, err
	}
	if it.Status != "running" || it.ExecutionMode != "session" {
		return ThreadBatch{}, harnesskit.ErrUnsupported
	}
	r, err := s.target(it).Call(ctx, shim.SessionRequest{Method: "watch", After: after})
	return ThreadBatch{RunID: id, Seq: r.Seq, Gap: r.Gap, Events: r.Events}, err
}

// Reserve the agent under the lifecycle lock, then release it before harness I/O.
func (s *Iterations) beginHistory(name string) error {
	s.r.mu.Lock()
	defer s.r.mu.Unlock()
	if err := s.r.lifetime.Err(); err != nil {
		return err
	}
	if s.reading[name] {
		return harnesskit.ErrBusy
	}
	s.reading[name] = true
	s.readers.Add(1)
	return nil
}

func (s *Iterations) endHistory(name string) {
	s.r.mu.Lock()
	delete(s.reading, name)
	s.r.mu.Unlock()
	s.readers.Done()
}

func (s *Iterations) History(ctx context.Context, id string) (IterationHistory, error) {
	var out IterationHistory
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	defer context.AfterFunc(s.r.lifetime, cancel)()
	it, err := s.Get(ctx, id)
	if err != nil {
		return out, err
	}
	if it.ExecutionMode != "session" {
		return out, harnesskit.ErrUnsupported
	}
	caps, err := harnesskit.Catalog(it.Harness, it.ExecutionMode)
	if err != nil {
		return out, err
	}
	if caps.ExclusiveHistory {
		if err := s.beginHistory(it.Agent); err != nil {
			return out, err
		}
		defer s.endHistory(it.Agent)
	}
	latest, err := s.store.Latest(ctx, it.Agent)
	if err != nil {
		return out, err
	}
	if latest.Status == "running" && (latest.ID == id || it.SessionID != "" && latest.SessionID == it.SessionID && latest.Harness == it.Harness) {
		r, e := s.target(latest).Call(ctx, shim.SessionRequest{Method: "history"})
		if e != nil {
			return out, e
		}
		out.Events = r.Events
		if latest.ID == id {
			it.TurnID = r.TurnID
		}
	} else {
		if it.SessionID == "" {
			return out, harnesskit.ErrUnsupported
		}
		out.Events, err = harnesskit.ReadHistory(ctx, harnesskit.Config{Harness: it.Harness, CWD: it.CWD, SessionID: it.SessionID, Env: s.r.opts.Environment})
		if err != nil {
			return IterationHistory{}, err
		}
	}
	out.Scope = "iteration"
	if it.SessionPolicy == "persistent" {
		if it.TurnID == "" || slices.ContainsFunc(out.Events, func(e harnesskit.Event) bool { return e.RequestID == "" }) {
			out.Scope = "session"
		} else {
			out.Events = slices.DeleteFunc(out.Events, func(e harnesskit.Event) bool { return e.RequestID != it.TurnID })
		}
	}
	return out, nil
}

func (s *Iterations) updateSession(ctx context.Context, tx *sql.Tx, it *Iteration) (bool, error) {
	if err := iteration.Update(ctx, tx, it); err != nil {
		return false, err
	}
	if it.SessionPolicy != "persistent" {
		return false, nil
	}
	a, err := agent.Get(ctx, tx, it.Agent)
	if err != nil {
		return false, err
	}
	wasRunning := a.Running
	switch {
	case it.Delivery == "lost" || a.SessionID == "" && a.SavedSession == nil && it.Delivery == "unknown":
		a.ResetRequired, a.Running = true, false
	case it.Delivery == "accepted":
	default:
		return false, nil
	}
	s.r.bindSession(&a, it.SessionID, it.Harness, it.Digest, it.CWD)
	return wasRunning && !a.Running, agent.Save(ctx, tx, a)
}

func (s *Iterations) coreLog(it Iteration, stage string) {
	dir := filepath.Join(s.r.spec(it.Agent, it.ID).IterationDir, "logs")
	if err := os.MkdirAll(dir, 0700); err != nil {
		s.r.opts.Logger.Warn("iteration log unavailable", "id", it.ID)
		return
	}
	f, err := os.OpenFile(filepath.Join(dir, "core.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		s.r.opts.Logger.Warn("iteration log unavailable", "id", it.ID)
		return
	}
	defer f.Close()
	if it.ErrorCode != "" {
		fmt.Fprintln(f, time.Now().UTC().Format(time.RFC3339Nano), shim.Diagnostic(it.ErrorCode, it.ErrorMessage))
	}
	fmt.Fprintln(f, time.Now().UTC().Format(time.RFC3339Nano), it.ID, it.Agent, it.Trigger, it.ExecutionMode, stage, it.Status, it.Delivery, it.Reason)
}

func binding(it *Iteration, dir string) bool {
	b, err := os.ReadFile(filepath.Join(dir, "binding.json"))
	var res shim.IterationResult
	if err != nil || len(b) > 16<<10 || json.Unmarshal(b, &res) != nil || res.IterationID != it.ID || res.SessionID == "" || res.Delivery == it.Delivery {
		return false
	}
	if res.Delivery != "pending" && res.Delivery != "accepted" {
		return false
	}
	it.SessionID, it.TurnID, it.Delivery = res.SessionID, res.TurnID, res.Delivery
	return true
}

func sessionResult(it *Iteration, dir string, res shim.IterationResult, readErr error) {
	if readErr != nil {
		binding(it, dir)
		if it.Delivery != "accepted" {
			it.Delivery = "unknown"
		}
		return
	}
	if res.SessionID != "" {
		it.SessionID = res.SessionID
	}
	it.TurnID, it.Delivery = res.TurnID, res.Delivery
	if it.Harness == "codex" && it.Status == "failed" && it.Reason == "failed" && res.ErrorCode == "model_not_found" {
		it.ErrorCode = res.ErrorCode
		if harnesskit.CodexErrorModel(res.ErrorMessage) != "" {
			it.ErrorMessage = res.ErrorMessage
		}
	}
	if res.TerminationReason == "session lost" {
		it.Delivery = "lost"
	}
}

// IterationOutput is a bounded snapshot. A watch replaces the previous snapshot.
type IterationOutput struct {
	ID     string             `json:"id"`
	Status string             `json:"status"`
	Events []harnesskit.Event `json:"events,omitempty"`
	Gap    bool               `json:"gap,omitempty"`
	Text   string             `json:"text,omitempty"`
}
