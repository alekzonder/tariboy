package core

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/agent"
	"github.com/alekzonder/tariboy/next/core/internal/execution"
	"github.com/alekzonder/tariboy/next/core/internal/iteration"
	"github.com/alekzonder/tariboy/next/core/shim"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
)

type Iteration = iteration.Iteration
type Iterations struct {
	r       *Runtime
	store   *iteration.Store
	reading map[string]bool // Exclusive native history reads, guarded by r.mu.
	readers sync.WaitGroup
}

func openIterations(r *Runtime) (*Iterations, error) {
	s, err := iteration.Open(r.store.DB)
	if err != nil {
		return nil, err
	}
	return &Iterations{r: r, store: s, reading: make(map[string]bool)}, nil
}

func (s *Iterations) Get(ctx context.Context, id string) (Iteration, error) {
	return s.store.Get(ctx, id)
}

// List returns the agent's iterations, newest first.
func (s *Iterations) List(ctx context.Context, name string) ([]Iteration, error) {
	return s.store.List(ctx, name)
}

func (s *Iterations) active(ctx context.Context, name string) (bool, error) {
	it, err := s.store.Latest(ctx, name)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return it.Status == "running", err
}

func (s *Iterations) Start(ctx context.Context, name string) (Iteration, error) {
	return s.StartWithPrompt(ctx, name, "")
}

// StartWithPrompt adds instructions for this iteration only.
func (s *Iterations) StartWithPrompt(ctx context.Context, name, prompt string) (Iteration, error) {
	s.r.mu.Lock()
	defer s.r.mu.Unlock()
	if s.r.loopDone == nil || s.r.lifetime.Err() != nil {
		return Iteration{}, errors.New("runtime not running")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(s.r.lifetime, cancel)
	defer stop()
	a, err := s.r.Agents.Get(ctx, name)
	if err != nil {
		return Iteration{}, err
	}
	if err := s.r.Agents.idle(ctx, name); err != nil {
		return Iteration{}, err
	}
	return s.launch(ctx, a, "manual", prompt)
}

func (s *Iterations) Cancel(ctx context.Context, id string) error {
	s.r.mu.Lock()
	defer s.r.mu.Unlock()
	it, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if it.Status != "running" {
		return errors.New("iteration already finished")
	}
	if !s.needsCancel(it) {
		return nil
	}
	return s.cancel(ctx, it, nil)
}

func (s *Iterations) needsCancel(it Iteration) bool {
	if it.Status != "running" || it.Reason == "canceled" {
		return false
	}
	// An exit published before the next poll wins over a late Stop.
	_, err := execution.Result(s.r.spec(it.Agent, it.ID))
	return err != nil
}

// Record the intent before contacting a shim that might still be starting.
func (s *Iterations) cancel(ctx context.Context, it Iteration, stop *Agent) error {
	if s.r.lifetime.Err() != nil {
		return errors.New("runtime is stopping")
	}
	it.Reason = "canceled"
	err := s.change(ctx, "canceling", &it, func(tx *sql.Tx) (bool, error) {
		stopped := stop != nil && stop.Running
		if stopped {
			stop.Running = false
			if err := agent.Save(ctx, tx, *stop); err != nil {
				return false, err
			}
		}
		return stopped, iteration.Update(ctx, tx, &it)
	})
	if err == nil {
		s.r.signal()
	}
	return err
}

func (s *Iterations) live(ctx context.Context, id string) (execution.Spec, error) {
	it, err := s.Get(ctx, id)
	if err != nil {
		return execution.Spec{}, err
	}
	if it.Status != "running" {
		return execution.Spec{}, errors.New("iteration already finished")
	}
	if it.ExecutionMode != "tmux" {
		return execution.Spec{}, harnesskit.ErrUnsupported
	}
	if it.Reason == "canceled" {
		return execution.Spec{}, harnesskit.ErrBusy
	}
	return s.r.spec(it.Agent, it.ID), nil
}

func (s *Iterations) Status(ctx context.Context, id string) (shim.StatusResult, error) {
	it, err := s.Get(ctx, id)
	if err != nil {
		return shim.StatusResult{}, err
	}
	if it.Status != "running" {
		return shim.StatusResult{}, errors.New("iteration already finished")
	}
	if it.ExecutionMode == "session" {
		reply, err := s.target(it).Call(ctx, shim.SessionRequest{Method: "status"})
		return shim.StatusResult{IterationID: id, PID: reply.PID, Running: err == nil, StartedAt: it.StartedAt.Format(time.RFC3339Nano)}, err
	}
	return execution.Status(s.r.spec(it.Agent, id))
}

func (s *Iterations) Attach(ctx context.Context, id string, cols, rows int) (net.Conn, error) {
	spec, err := s.live(ctx, id)
	if err != nil {
		return nil, err
	}
	return execution.Attach(spec, cols, rows)
}

func (s *Iterations) Resize(ctx context.Context, id string, cols, rows int) error {
	spec, err := s.live(ctx, id)
	if err != nil {
		return err
	}
	return execution.Resize(spec, cols, rows)
}

// Logs reads up to the last 512 KiB from one stream, or a merged journal for an empty stream.
func (s *Iterations) Logs(ctx context.Context, id, stream string) ([]byte, error) {
	it, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	dir := s.r.spec(it.Agent, it.ID).IterationDir
	if stream == "" {
		return combinedLogs(dir, it.ExecutionMode == "session")
	}
	if it.ExecutionMode == "session" && (stream == "stdout" || stream == "stderr") {
		return nil, harnesskit.ErrUnsupported
	}
	return rawLog(dir, stream)
}

func (s *Iterations) change(ctx context.Context, kind string, it *Iteration, write func(*sql.Tx) (stopped bool, err error)) error {
	var e, stop Event
	err := s.r.store.Update(ctx, func(tx *sql.Tx) error {
		stopped, err := write(tx)
		if err != nil {
			return err
		}
		if stopped {
			stop, err = s.r.Agents.appendEvent(ctx, tx, "stopped", it.Agent)
			if err != nil {
				return err
			}
		}
		e, err = s.r.bus.Append(ctx, tx, "core.iteration."+kind, struct {
			ID     string `json:"id"`
			Agent  string `json:"agent"`
			Status string `json:"status"`
		}{it.ID, it.Agent, it.Status})
		return err
	})
	if err == nil {
		if stop.ID != 0 {
			s.r.bus.Notify(stop)
		}
		s.r.bus.Notify(e)
	}
	return err
}

// ListPage returns iterations newest first. Continue after the last returned ID.
func (s *Iterations) ListPage(ctx context.Context, name, after string) ([]Iteration, error) {
	return s.store.ListPage(ctx, name, after)
}
