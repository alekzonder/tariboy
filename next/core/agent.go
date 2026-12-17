package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/agent"
	"github.com/alekzonder/tariboy/next/core/internal/image"
)

type Agent = agent.Agent
type AgentConfig = agent.Config

type Agents struct {
	r     *Runtime
	store *agent.Store
}

func (r *Runtime) agentDir(name string) string { return filepath.Join(r.opts.BaseDir, "agents", name) }

func (s *Agents) Get(ctx context.Context, name string) (Agent, error) { return s.store.Get(ctx, name) }
func (s *Agents) List(ctx context.Context) ([]Agent, error)           { return s.store.List(ctx) }

func (s *Agents) Create(ctx context.Context, c AgentConfig) (Agent, error) {
	return s.configure(ctx, c, true)
}

// Update accepts capability changes during an iteration. Other settings
// can only change between iterations. It keeps the pinned image
// until the reference changes or Assign explicitly resolves it again.
func (s *Agents) Update(ctx context.Context, c AgentConfig) (Agent, error) {
	return s.configure(ctx, c, false)
}

func validate(c AgentConfig) error {
	if !agent.Valid(c.Name) || c.Image == "" || c.Harness == "" {
		return errors.New("invalid agent name, image or harness")
	}
	switch c.Harness {
	case "claude", "codex", "cursor", "opencode", "stub":
	default:
		return errors.New("unknown harness")
	}
	switch c.ExecutionMode {
	case "exec", "tmux":
		if c.SessionPolicy != "fresh" || c.PermissionMode != "" {
			return errors.New("session options require session mode")
		}
	case "session":
		if c.SessionPolicy != "fresh" && c.SessionPolicy != "persistent" || c.Harness == "stub" || c.Harness == "cursor" {
			return errors.New("invalid session policy or unsupported harness")
		}
	default:
		return errors.New("unknown execution mode")
	}
	if c.Interactive && c.ExecutionMode != "tmux" {
		return errors.New("interactive requires tmux")
	}
	const maxSeconds = int((1<<63 - 1) / time.Second)
	if c.IntervalSeconds < 0 || c.TimeoutSeconds < 0 || c.IntervalSeconds > maxSeconds || c.TimeoutSeconds > maxSeconds {
		return errors.New("invalid interval or timeout")
	}
	return nil
}

func (s *Agents) configure(ctx context.Context, c AgentConfig, create bool) (Agent, error) {
	if err := normalize(&c); err != nil {
		return Agent{}, err
	}
	s.r.mu.Lock()
	defer s.r.mu.Unlock()
	a, err := s.Get(ctx, c.Name)
	if create {
		if err == nil {
			return Agent{}, errors.New("agent already exists")
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return Agent{}, err
		}
	} else if err != nil {
		return Agent{}, err
	}
	if requiresReset(a, c) {
		return Agent{}, errReset
	}
	settings := c
	settings.Capabilities = a.Capabilities
	sameSettings := !create && reflect.DeepEqual(settings, a.Config)
	revoking := sameSettings && len(c.Capabilities) < len(a.Capabilities) && checkGrants(a.Capabilities, c.Capabilities) == nil
	if c.CWD != "" && !revoking {
		info, err := os.Stat(c.CWD)
		if err != nil || !info.IsDir() || !filepath.IsAbs(c.CWD) {
			return Agent{}, errors.New("expected an absolute working directory")
		}
	}
	if !sameSettings {
		if err := s.idle(ctx, c.Name); err != nil {
			return Agent{}, err
		}
	}
	if create || a.Image != c.Image {
		if err := s.pin(&a, c); err != nil {
			return Agent{}, err
		}
	} else if err := s.checkCapabilities(a, c); err != nil {
		return Agent{}, err
	}
	a.Config = c
	if create {
		return a, s.change(ctx, "created", a, agent.Insert)
	}
	return a, s.change(ctx, "updated", a, agent.Save)
}

func (s *Agents) idle(ctx context.Context, name string) error {
	busy, err := s.r.Iterations.active(ctx, name)
	if err != nil {
		return err
	}
	if busy {
		return errors.New("agent has an active iteration")
	}
	return nil
}

func checkGrants(requested, granted []string) error {
	for _, cap := range granted {
		if !slices.Contains(requested, cap) {
			return fmt.Errorf("capability %s not requested by image", cap)
		}
	}
	return nil
}

func (s *Agents) checkCapabilities(a Agent, c AgentConfig) error {
	// Revocation must still work if the snapshot has become unreadable.
	if checkGrants(a.Capabilities, c.Capabilities) == nil {
		return nil
	}
	info, err := image.Pinned(s.r.agentDir(a.Name), a.Digest)
	if err != nil {
		return err
	}
	return checkGrants(info.Capabilities, c.Capabilities)
}

func (s *Agents) pin(a *Agent, c AgentConfig) error {
	info, err := s.r.Images.store.Pin(c.Image, s.r.agentDir(c.Name))
	if err != nil {
		return err
	}
	if err := checkGrants(info.Capabilities, c.Capabilities); err != nil {
		return err
	}
	a.Image, a.Digest = c.Image, info.Digest
	return nil
}

func (s *Agents) Assign(ctx context.Context, name, ref string) (Agent, error) {
	s.r.mu.Lock()
	defer s.r.mu.Unlock()
	a, err := s.Get(ctx, name)
	if err != nil {
		return Agent{}, err
	}
	if err := s.idle(ctx, name); err != nil {
		return Agent{}, err
	}
	c := a.Config
	c.Image = ref
	if err := s.pin(&a, c); err != nil {
		return Agent{}, err
	}
	return a, s.change(ctx, "updated", a, agent.Save)
}

func (s *Agents) change(ctx context.Context, kind string, a Agent, write func(context.Context, *sql.Tx, Agent) error) error {
	if s.r.lifetime.Err() != nil {
		return errors.New("runtime is stopping")
	}
	var e Event
	err := s.r.store.Update(ctx, func(tx *sql.Tx) error {
		if err := write(ctx, tx, a); err != nil {
			return err
		}
		var err error
		e, err = s.r.bus.Append(ctx, tx, "core.agent."+kind, struct {
			Name string `json:"name"`
		}{a.Name})
		return err
	})
	if err == nil {
		s.r.bus.Notify(e)
		s.r.signal()
	}
	return err
}

func (s *Agents) Remove(ctx context.Context, name string) error {
	s.r.mu.Lock()
	defer s.r.mu.Unlock()
	a, err := s.Get(ctx, name)
	if err != nil {
		return err
	}
	if err := s.idle(ctx, name); err != nil {
		return err
	}
	return s.change(ctx, "removed", a, func(ctx context.Context, tx *sql.Tx, a Agent) error { return agent.Remove(ctx, tx, a.Name) })
}

func (s *Agents) Start(ctx context.Context, name string) error { return s.setRunning(ctx, name, true) }
func (s *Agents) Stop(ctx context.Context, name string) error  { return s.setRunning(ctx, name, false) }
func (s *Agents) setRunning(ctx context.Context, name string, running bool) error {
	s.r.mu.Lock()
	defer s.r.mu.Unlock()
	a, err := s.Get(ctx, name)
	if err != nil {
		return err
	}
	if running && a.ResetRequired {
		return errReset
	}
	if a.Running != running {
		a.Running = running
		kind := "started"
		if !running {
			kind = "stopped"
		}
		if err := s.change(ctx, kind, a, agent.Save); err != nil {
			return err
		}
	}
	if !running {
		return s.r.Iterations.stop(ctx, name)
	}
	return nil
}

// ListPage returns agents in name order. Continue after the last returned name.
func (s *Agents) ListPage(ctx context.Context, after string) ([]Agent, error) {
	return s.store.ListPage(ctx, after)
}

var errReset = errors.New("reset the agent session before continuing")

func (s *Agents) ResetSession(ctx context.Context, name string) error {
	s.r.mu.Lock()
	defer s.r.mu.Unlock()
	a, err := s.Get(ctx, name)
	if err != nil {
		return err
	}
	if err = s.idle(ctx, name); err != nil {
		return err
	}
	if a.SessionPolicy != "persistent" {
		return errors.New("agent has no persistent session")
	}
	a.SessionID, a.ResetRequired, a.Running = "", false, false
	return s.change(ctx, "updated", a, agent.Save)
}

func requiresReset(a Agent, c AgentConfig) bool {
	return (a.ResetRequired || a.SessionID != "") && (c.Harness != a.Harness || c.SessionPolicy != "persistent" || c.CWD != a.CWD)
}

func normalize(c *AgentConfig) error {
	if c.ExecutionMode == "" {
		c.ExecutionMode = "exec"
		if c.Interactive {
			c.ExecutionMode = "tmux"
		}
	}
	if c.SessionPolicy == "" {
		c.SessionPolicy = "fresh"
	}
	return validate(*c)
}
