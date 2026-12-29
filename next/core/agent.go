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
	"strings"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/agent"
	"github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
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

func (s *Agents) Create(ctx context.Context, c AgentConfig) (_ Agent, err error) {
	ctx, end := s.r.begin(ctx, "core.agent.create")
	defer func() { end(err) }()
	if c.ExecutionMode == "" && !c.Interactive {
		c.ExecutionMode = harnesskit.DefaultExecutionMode(c.Harness)
	}
	return s.configure(ctx, c, true)
}

// Update saves settings for the next iteration. Revocations take effect
// immediately. It keeps the pinned image
// until the reference changes or Assign explicitly resolves it again.
// An omitted mode keeps the current mode unless Interactive selects tmux.
func (s *Agents) Update(ctx context.Context, c AgentConfig) (_ Agent, err error) {
	ctx, end := s.r.begin(ctx, "core.agent.update")
	defer func() { end(err) }()
	return s.configure(ctx, c, false)
}

func (s *Agents) validate(ctx context.Context, c *AgentConfig, checkPermission bool) error {
	if !agent.Valid(c.Name) || c.Image == "" || c.Harness == "" {
		return errors.New("invalid agent name, image or harness")
	}
	if checkPermission {
		cfg := harnesskit.Config{Harness: c.Harness, Mode: c.ExecutionMode, Iteration: true, CWD: c.CWD, Env: s.r.opts.Environment}
		caps, err := cfg.PermissionCatalog(ctx)
		if err != nil {
			return err
		}
		mode, err := harnesskit.ResolvePermission(harnesskit.Agent, c.PermissionMode, caps)
		if err != nil {
			return err
		}
		c.PermissionMode = string(mode)
	}
	features := harnesskit.DescribeMode(c.ExecutionMode)
	if c.SessionPolicy != "fresh" && c.SessionPolicy != "persistent" {
		return errors.New("invalid session policy or unsupported harness")
	}
	if c.Interactive && !features.Terminal {
		return errors.New("interactive requires tmux")
	}
	const maxSeconds = int((1<<63 - 1) / time.Second)
	if c.IntervalSeconds < 0 || c.TimeoutSeconds < 0 || c.IntervalSeconds > maxSeconds || c.TimeoutSeconds > maxSeconds {
		return errors.New("invalid interval or timeout")
	}
	return nil
}

func (s *Agents) configure(ctx context.Context, c AgentConfig, create bool) (Agent, error) {
	s.r.mu.Lock()
	defer s.r.mu.Unlock()
	a, err := s.getForChange(ctx, c.Name)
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
	if !create && c.ExecutionMode == "" && !c.Interactive {
		c.ExecutionMode = a.ExecutionMode
	}
	c.SetDefaults()
	if err := s.validate(ctx, &c, create || c.PermissionMode != a.PermissionMode || c.Harness != a.Harness || c.ExecutionMode != a.ExecutionMode); err != nil {
		return Agent{}, err
	}
	if !create && a.Image != c.Image {
		c.Capabilities = nil
	}
	return s.saveConfig(ctx, a, c, create)
}

// saveConfig requires the runtime lock and a validated configuration.
func (s *Agents) saveConfig(ctx context.Context, a Agent, c AgentConfig, create bool) (Agent, error) {
	previous := a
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
	if create {
		if err := s.idle(ctx, c.Name); err != nil {
			return Agent{}, err
		}
		if err := s.finishPendingRemoval(ctx, c.Name, nil); err != nil {
			return Agent{}, err
		}
	}
	if create || a.Image != c.Image {
		a.Config = c
		if err := s.pin(&a); err != nil {
			return Agent{}, err
		}
	} else {
		if err := s.checkCapabilities(a, c); err != nil {
			return Agent{}, err
		}
		a.Config = c
	}
	if create {
		err := s.change(ctx, "created", a, agent.Insert)
		if err == nil {
			s.annotateInstance(ctx, a.Name)
		}
		return a, err
	}
	return s.saveUpdate(ctx, previous, a)
}

func (s *Agents) idle(ctx context.Context, name string) error {
	if s.r.Iterations.reading[name] {
		return harnesskit.ErrBusy
	}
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
	info, err := s.r.Images.Inspect("sha256:" + a.Digest)
	if err != nil {
		return err
	}
	return checkGrants(info.Capabilities, c.Capabilities)
}

func (s *Agents) pin(a *Agent) error {
	info, err := s.r.Images.Inspect(a.Image)
	if err != nil {
		return err
	}
	if a.Capabilities == nil {
		a.Capabilities = info.Capabilities
	} else if err := checkGrants(info.Capabilities, a.Capabilities); err != nil {
		return err
	}
	a.Digest = info.Digest
	return nil
}

func (s *Agents) Assign(ctx context.Context, name, ref string) (_ Agent, err error) {
	ctx, end := s.r.begin(ctx, "core.agent.assign")
	defer func() { end(err) }()
	s.r.mu.Lock()
	defer s.r.mu.Unlock()
	a, err := s.getForChange(ctx, name)
	if err != nil {
		return Agent{}, err
	}
	previous := a
	a.Image, a.Capabilities = ref, nil
	if err := s.pin(&a); err != nil {
		return Agent{}, err
	}
	return s.saveUpdate(ctx, previous, a)
}

func (s *Agents) saveUpdate(ctx context.Context, previous, a Agent) (Agent, error) {
	it, err := s.r.Iterations.store.Latest(ctx, a.Name)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Agent{}, err
	}
	active := it.Status == "running"
	s.r.bindSession(&a, previous.SessionID, previous.Harness, previous.Digest, s.r.agentCWD(previous))
	if a.CurrentThreadID != "" && previous.SessionID == "" {
		m, err := s.r.Threads.store.Get(ctx, a.CurrentThreadID)
		if err != nil {
			return Agent{}, err
		}
		if !harnesskit.DescribeMode(m.ExecutionMode).Session {
			a.SavedSession = nil
			if a.ExecutionMode != m.ExecutionMode || a.Harness != m.Harness || a.Digest != m.Digest || s.r.agentCWD(a) != m.CWD && !harnesskit.ResumeAcrossCWD(a.Harness) {
				a.SavedSession = &agent.SavedSession{ExecutionMode: m.ExecutionMode, Harness: m.Harness, Digest: m.Digest, CWD: m.CWD}
			}
		}
	}
	if active && it.SessionPolicy == "persistent" && previous.SessionID == "" && harnesskit.DescribeMode(it.ExecutionMode).Session {
		// The shim can still return a full-length, JSON-escaped native ID.
		pending := a
		pending.ResetRequired = true
		pending.CurrentThreadID = it.ThreadID
		s.r.bindSession(&pending, strings.Repeat("\x01", 1024), it.Harness, it.Digest, it.CWD)
		if err := agent.CheckSize(pending); err != nil {
			return Agent{}, err
		}
	}
	limit := active && !slices.Equal(previous.Capabilities, a.Capabilities)
	return a, s.change(ctx, "updated", a, func(ctx context.Context, tx *sql.Tx, a Agent) error {
		if limit {
			if err := agent.LimitGrants(ctx, tx, a); err != nil {
				return err
			}
		}
		return agent.Save(ctx, tx, a)
	})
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
		e, err = s.appendEvent(ctx, tx, kind, a.Name)
		return err
	})
	if err == nil {
		s.r.bus.Notify(e)
		s.r.signal()
	}
	return err
}

func (s *Agents) appendEvent(ctx context.Context, tx *sql.Tx, kind, name string) (Event, error) {
	return s.r.bus.Append(ctx, tx, "core.agent."+kind, struct {
		Name string `json:"name"`
	}{name})
}

func (s *Agents) Start(ctx context.Context, name string) (err error) {
	ctx, end := s.r.begin(ctx, "core.agent.start")
	defer func() { end(err) }()
	s.r.mu.Lock()
	defer s.r.mu.Unlock()
	a, err := s.getForChange(ctx, name)
	if err != nil {
		return err
	}
	if err := sessionError(a); err != nil {
		return err
	}
	if a.Running {
		return nil
	}
	a.Running = true
	return s.change(ctx, "started", a, agent.Save)
}

func (s *Agents) Stop(ctx context.Context, name string) (err error) {
	ctx, end := s.r.begin(ctx, "core.agent.stop")
	defer func() { end(err) }()
	s.r.mu.Lock()
	defer s.r.mu.Unlock()
	a, err := s.getForChange(ctx, name)
	if err != nil {
		return err
	}
	it, err := s.r.Iterations.store.Latest(ctx, name)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if s.r.Iterations.needsCancel(it) {
		return s.r.Iterations.cancel(ctx, it, &a)
	}
	if !a.Running {
		return nil
	}
	a.Running = false
	return s.change(ctx, "stopped", a, agent.Save)
}

// ListPage returns agents in name order. Continue after the last returned name.
func (s *Agents) ListPage(ctx context.Context, after string) ([]Agent, error) {
	return s.store.ListPage(ctx, after)
}

var errReset = errors.New("reset the agent session before continuing")

func (s *Agents) ResetSession(ctx context.Context, name string) (err error) {
	ctx, end := s.r.begin(ctx, "core.agent.reset")
	defer func() { end(err) }()
	s.r.mu.Lock()
	defer s.r.mu.Unlock()
	a, err := s.getForChange(ctx, name)
	if err != nil {
		return err
	}
	if err = s.idle(ctx, name); err != nil {
		return err
	}
	if a.SessionPolicy != "persistent" && a.CurrentThreadID == "" && a.SavedSession == nil && !a.ResetRequired {
		return errors.New("agent has no persistent session")
	}
	a.CurrentThreadID = ""
	a.SessionID, a.ResetRequired, a.Running, a.SavedSession = "", false, false, nil
	return s.change(ctx, "updated", a, agent.Save)
}

func (r *Runtime) agentCWD(a Agent) string {
	if a.CWD != "" {
		return a.CWD
	}
	return filepath.Join(r.agentDir(a.Name), "work")
}

func (r *Runtime) bindSession(a *Agent, id, harness, digest, cwd string) {
	if id != "" {
		a.SavedSession = &agent.SavedSession{ExecutionMode: "session", ID: id, Harness: harness, Digest: digest, CWD: cwd}
		a.SessionID = ""
	}
	b := a.SavedSession
	if b == nil || b.ID == "" || !harnesskit.DescribeMode(a.ExecutionMode).Session || a.SessionPolicy != "persistent" || b.Harness != a.Harness || b.Digest != a.Digest {
		return
	}
	if harnesskit.ResumeAcrossCWD(a.Harness) || b.CWD == r.agentCWD(*a) {
		a.SessionID, a.SavedSession = b.ID, nil
	}
}

func sessionError(a Agent) error {
	if a.ResetRequired {
		return errReset
	}
	if field := a.SessionConflict(); field != "" {
		return diagnostickit.New("agent.session_conflict", "Restore the previous "+field+" or reset the agent session").WithHint("Review agent get and use agent update to restore settings. An explicit agent session reset disables automatic runs.")
	}
	return nil
}
