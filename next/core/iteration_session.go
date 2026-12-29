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
	"github.com/alekzonder/tariboy/next/core/internal/storage"
	"github.com/alekzonder/tariboy/next/core/shim"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"go.opentelemetry.io/otel/attribute"
)

func (s *Iterations) Send(ctx context.Context, id, text string) (err error) {
	ctx, end := s.r.begin(ctx, "core.iteration.send", attribute.String("iteration_id", id))
	defer func() { end(err) }()
	it, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	spec := s.spec(it)
	if !spec.Features().Send {
		return harnesskit.ErrUnsupported
	}
	if it.Status != "running" || it.Reason == "canceled" {
		return harnesskit.ErrBusy
	}
	if spec.Features().Session && (it.Delivery == "" || it.Delivery == "pending") {
		if err := s.waitForTurn(ctx, it.ID, spec.Target()); err != nil {
			return err
		}
	}
	if spec.Features().Session {
		var finish func(error)
		ctx, finish = s.r.begin(ctx, "core.iteration.steer", attribute.String("iteration_id", it.ID), attribute.String("thread_id", it.ThreadID))
		defer func() { finish(err) }()
	}
	return execution.Send(ctx, spec, text)
}

// A running row can precede both the socket and the first turn. Only poll
// status during startup, never replay a write with an uncertain result.
func (s *Iterations) waitForTurn(ctx context.Context, id string, target shim.SessionTarget) (err error) {
	ctx, end := s.r.begin(ctx, "core.iteration.wait", attribute.String("iteration_id", id))
	defer func() { end(err) }()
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
func (s *Iterations) SendKeys(ctx context.Context, id string, items []harnesskit.KeyItem) (err error) {
	ctx, end := s.r.begin(ctx, "core.iteration.send_keys", attribute.String("iteration_id", id))
	defer func() { end(err) }()
	spec, err := s.live(ctx, id)
	if err != nil {
		return err
	}
	return execution.SendKeys(ctx, spec, items)
}

type IterationHistory struct {
	Scope  string             `json:"scope"`
	Events []harnesskit.Event `json:"events"`
}

// Watch reads the running session's bounded event buffer without replaying history.
func (s *Iterations) Watch(ctx context.Context, id string, after uint64) (ThreadBatch, error) {
	_, r, err := s.sessionCall(ctx, id, shim.SessionRequest{Method: "watch", After: after})
	return ThreadBatch{RunID: r.Run, Seq: r.Seq, Gap: r.Gap, Events: r.Events}, err
}

// SessionOutput includes pending decisions even when the original events have left the buffer.
func (s *Iterations) SessionOutput(ctx context.Context, id string) (IterationOutput, error) {
	it, r, err := s.sessionCall(ctx, id, shim.SessionRequest{Method: "watch"})
	out := IterationOutput{ID: id, Status: it.Status, CWD: it.CWD, Permissions: r.Permissions, Events: r.Events, Gap: r.Gap}
	if err != nil || len(out.Permissions) == 0 {
		return out, err
	}
	return out.bounded()
}

// Pending decisions take priority over the oldest events in the watch frame.
func (out IterationOutput) bounded() (IterationOutput, error) {
	raw, err := json.Marshal(out)
	if err != nil || len(raw) <= storage.PageBytes {
		return out, err
	}
	used := len(raw)
	if !out.Gap {
		used += len(`,"gap":true`)
		out.Gap = true
	}
	for used > storage.PageBytes {
		if len(out.Events) == 0 {
			return IterationOutput{}, rpckit.ErrTooLarge
		}
		event, _ := json.Marshal(out.Events[0])
		used -= len(event) + 1
		out.Events = out.Events[1:]
	}
	return out, nil
}

// Respond answers one live approval using the iteration's original shim.
func (s *Iterations) Respond(ctx context.Context, id, permission, choice string) (err error) {
	ctx, end := s.r.begin(ctx, "core.iteration.respond", attribute.String("iteration_id", id))
	defer func() { end(err) }()
	_, _, err = s.sessionCall(ctx, id, shim.SessionRequest{Method: "respond", Permission: permission, Choice: choice})
	return err
}

func (s *Iterations) sessionCall(ctx context.Context, id string, q shim.SessionRequest) (Iteration, shim.SessionReply, error) {
	it, err := s.Get(ctx, id)
	if err != nil {
		return it, shim.SessionReply{}, err
	}
	spec := s.spec(it)
	if q.Method == "respond" {
		if it.Status != "running" {
			return it, shim.SessionReply{}, errors.New("iteration already finished")
		}
		if it.Reason == "canceled" {
			return it, shim.SessionReply{}, harnesskit.ErrBusy
		}
	}
	if it.Status != "running" || !spec.Features().Session {
		return it, shim.SessionReply{}, harnesskit.ErrUnsupported
	}
	r, err := spec.Target().Call(ctx, q)
	if it.Reason == "canceled" {
		r.Permissions = nil
	}
	return it, r, err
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
	return s.history(ctx, id, nil)
}

func (s *Iterations) history(ctx context.Context, id string, thread *threadOperation) (_ IterationHistory, err error) {
	ctx, end := s.r.begin(ctx, "core.iteration.history", attribute.String("iteration_id", id))
	defer func() { end(err) }()
	var out IterationHistory
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	defer context.AfterFunc(s.r.lifetime, cancel)()
	it, err := s.Get(ctx, id)
	if err != nil {
		return out, err
	}
	if !s.spec(it).Features().Session {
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
		target := s.spec(latest).Target()
		if thread != nil && thread.paged {
			if caps.ExclusiveHistory {
				return out, harnesskit.ErrBusy
			}
			thread.target = &target
			return out, nil
		}
		r, e := target.Call(ctx, shim.SessionRequest{Method: "history"})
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
		c := harnesskit.Config{Harness: it.Harness, CWD: it.CWD, SessionID: it.SessionID, Env: s.r.opts.Environment}
		if thread != nil && thread.paged {
			_, err = thread.offline(ctx, c, s.r.Threads, it.ThreadID)
			out.Events = thread.events
		} else {
			out.Events, err = harnesskit.ReadHistory(ctx, c)
		}
		if err != nil {
			return IterationHistory{}, err
		}
	}
	if thread != nil {
		out.Scope = "session"
		return out, nil
	}
	return iterationScope(it, out), nil
}

func iterationScope(it Iteration, out IterationHistory) IterationHistory {
	out.Scope = "iteration"
	if it.SessionPolicy == "persistent" || it.Forked {
		if it.TurnID == "" || slices.ContainsFunc(out.Events, func(e harnesskit.Event) bool { return e.RequestID == "" }) {
			out.Scope = "session"
		} else {
			out.Events = slices.DeleteFunc(out.Events, func(e harnesskit.Event) bool { return e.RequestID != it.TurnID })
		}
	}
	return out
}

func (s *Iterations) updateSession(ctx context.Context, tx *sql.Tx, it *Iteration) (bool, error) {
	if err := iteration.Update(ctx, tx, it); err != nil {
		return false, err
	}
	if it.SessionPolicy != "persistent" && !(it.Forked && it.Delivery == "unknown") {
		return false, nil
	}
	a, err := agent.Get(ctx, tx, it.Agent)
	if err != nil {
		return false, err
	}
	wasRunning := a.Running
	// A launch in a separate context cannot replace a saved session until accepted.
	replacing := it.Forked || it.ThreadID != "" && a.CurrentThreadID != "" && it.ThreadID != a.CurrentThreadID
	switch {
	case replacing && it.Delivery == "lost":
		return false, nil
	case it.Delivery == "lost" || (replacing || a.SessionID == "" && a.SavedSession == nil) && it.Delivery == "unknown":
		a.ResetRequired, a.Running = true, false
	case it.Delivery == "accepted":
		a.CurrentThreadID = it.ThreadID
	default:
		return false, nil
	}
	if !replacing || it.Delivery == "accepted" {
		s.r.bindSession(&a, it.SessionID, it.Harness, it.Digest, it.CWD)
	}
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
	if it.Status == "failed" && it.Reason == "failed" {
		it.ErrorCode, it.ErrorMessage = harnesskit.SafeSessionError(it.Harness, res.ErrorCode, res.ErrorMessage)
	}
	if res.TerminationReason == "session lost" {
		it.Delivery = "lost"
	}
}

// IterationOutput is a bounded snapshot. A watch replaces the previous snapshot.
type IterationOutput struct {
	CWD         string             `json:"cwd,omitempty"`
	Permissions []harnesskit.Event `json:"permissions,omitempty"`
	ID          string             `json:"id"`
	Status      string             `json:"status"`
	Events      []harnesskit.Event `json:"events,omitempty"`
	Gap         bool               `json:"gap,omitempty"`
	Text        string             `json:"text,omitempty"`
}
