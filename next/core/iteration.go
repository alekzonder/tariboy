package core

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"sync"

	"github.com/alekzonder/tariboy/next/core/internal/agent"
	"github.com/alekzonder/tariboy/next/core/internal/execution"
	"github.com/alekzonder/tariboy/next/core/internal/iteration"
	"github.com/alekzonder/tariboy/next/core/shim"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"go.opentelemetry.io/otel/attribute"
)

type Iteration = iteration.Iteration
type Iterations struct {
	r       *Runtime
	store   *iteration.Store
	reading map[string]bool // Exclusive native history reads, guarded by r.mu.
	readers sync.WaitGroup
}

func (s *Iterations) Get(ctx context.Context, id string) (Iteration, error) {
	return s.store.Get(ctx, id)
}

// List returns the agent's iterations, newest first.
func (s *Iterations) List(ctx context.Context, name string) ([]Iteration, error) {
	return s.store.List(ctx, name)
}

// Active verifies a retained lease against the recorded iteration and its live shim.
func (s *Iterations) Active(ctx context.Context, agent, id string) (bool, error) {
	it, err := s.Get(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil || it.Agent != agent || it.Status != "running" {
		return false, err
	}
	return execution.Active(s.spec(it))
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
	return s.StartInThread(ctx, name, prompt, "")
}

// StartInThread guards a manual continuation against concurrent reset or fork.
func (s *Iterations) StartInThread(ctx context.Context, name, prompt, threadID string) (Iteration, error) {
	return s.StartWithEnvironment(ctx, name, prompt, threadID, nil)
}

func (s *Iterations) StartWithEnvironment(ctx context.Context, name, prompt, threadID string, change *EnvironmentChange) (Iteration, error) {
	return s.StartAgent(ctx, name, prompt, threadID, change, false, AgentAttachment{})
}

// AgentAttachment binds a manual agent launch to a staged operator upload.
type AgentAttachment struct {
	PrincipalID string
	BatchID     string
}

// StartAgent guards an explicit new conversation against competing session changes.
func (s *Iterations) StartAgent(ctx context.Context, name, prompt, threadID string, change *EnvironmentChange, newThread bool, file AgentAttachment) (_ Iteration, err error) {
	ctx, end := s.r.begin(ctx, "core.iteration.start", attribute.String("trigger", "manual"))
	defer func() { end(err) }()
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
	if threadID != "" && (a.SessionPolicy != "persistent" || a.CurrentThreadID != threadID) {
		return Iteration{}, harnesskit.ErrBusy
	}
	if (newThread || file.BatchID != "") && a.SessionPolicy == "persistent" && threadID != a.CurrentThreadID {
		return Iteration{}, harnesskit.ErrBusy
	}
	if newThread {
		if !harnesskit.DescribeMode(a.ExecutionMode).Session {
			return Iteration{}, harnesskit.ErrUnsupported
		}
		// Clear only the proposed launch. Confirmed delivery changes the durable binding.
		a.SessionID, a.CurrentThreadID = "", ""
	}
	it, err := s.r.Threads.launchAgent(ctx, a, "manual", prompt, Thread{}, change, file)
	if it.ID != "" {
		s.r.annotate(ctx, attribute.String("iteration_id", it.ID))
	}
	return it, err
}

func (s *Iterations) Cancel(ctx context.Context, id string) (err error) {
	ctx, end := s.r.begin(ctx, "core.iteration.cancel", attribute.String("iteration_id", id))
	defer func() { end(err) }()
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

func (s *Iterations) spec(it Iteration) execution.Spec {
	spec := s.r.spec(it.Agent, it.ID)
	spec.Mode, spec.StartedAt = it.ExecutionMode, it.StartedAt
	return spec
}

func (s *Iterations) live(ctx context.Context, id string) (execution.Spec, error) {
	it, err := s.Get(ctx, id)
	if err != nil {
		return execution.Spec{}, err
	}
	if it.Status != "running" {
		return execution.Spec{}, errors.New("iteration already finished")
	}
	spec := s.spec(it)
	if !spec.Features().Terminal {
		return execution.Spec{}, harnesskit.ErrUnsupported
	}
	if it.Reason == "canceled" {
		return execution.Spec{}, harnesskit.ErrBusy
	}
	return spec, nil
}

func (s *Iterations) Status(ctx context.Context, id string) (shim.StatusResult, error) {
	it, err := s.Get(ctx, id)
	if err != nil {
		return shim.StatusResult{}, err
	}
	if it.Status != "running" {
		return shim.StatusResult{}, errors.New("iteration already finished")
	}
	return execution.Status(ctx, s.spec(it))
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
	return execution.Resize(s.r.shimContext(ctx), spec, cols, rows)
}

// Logs reads up to the last 512 KiB from one stream, or a merged journal for an empty stream.
func (s *Iterations) Logs(ctx context.Context, id, stream string) ([]byte, error) {
	it, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	return runLogs(s.spec(it), stream)
}

func runLogs(spec execution.Spec, stream string) ([]byte, error) {
	dir := spec.IterationDir
	if stream == "" {
		return combinedLogs(dir, spec.Features().Session)
	}
	if spec.Features().Session && (stream == "stdout" || stream == "stderr") {
		return nil, harnesskit.ErrUnsupported
	}
	return rawLog(dir, stream)
}

func (s *Iterations) change(ctx context.Context, kind string, it *Iteration, write func(*sql.Tx) (stopped bool, err error)) error {
	var e, stop, changed Event
	err := s.r.store.Update(ctx, func(tx *sql.Tx) error {
		stopped, err := write(tx)
		if err != nil {
			return err
		}
		if it.ThreadID != "" {
			changed, err = s.r.Threads.recordIteration(ctx, tx, *it)
			if err != nil {
				return err
			}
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
		if changed.ID != 0 {
			s.r.bus.Notify(changed)
		}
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
