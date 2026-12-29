package harnesskit

import (
	"context"
	"io"
	"maps"
	"slices"
	"sync"
	"time"
)

type Harness interface {
	Capabilities() Capabilities
	Status() Status
	Start(context.Context) error
	Cancel() error
	Close() error
	Send(string) error
	Respond(id, choice string) error
	Events() <-chan Event
	History(context.Context) ([]Event, error)
	Screen() (string, error)
	SendKeys([]KeyItem) error
	Attach(cols, rows int) (io.ReadWriteCloser, error)
	Resize(cols, rows int) error
}

type KeyItem struct {
	Text string `json:"text,omitempty"`
	Key  string `json:"key,omitempty"`
}

type Status struct {
	ExitCode int
	Snapshot
	State, SessionID string
	PID              int
	StartedAt        time.Time
}

// New validates configuration and captures launch settings without executing a CLI.
func New(c Config) (Harness, error) {
	if !DescribeMode(c.Mode).Session {
		return newProcess(c)
	}
	s, err := newSession(c)
	if err != nil {
		return nil, err
	}
	s.lifecycleEvents = true
	return s, nil
}

type lifecycle struct {
	mu        sync.Mutex
	config    Config
	initial   Capabilities
	cancel    context.CancelFunc
	startedAt time.Time
	state     string
}

func newSession(c Config) (*Session, error) {
	caps, err := c.Catalog()
	if err != nil || !DescribeMode(caps.Mode).Session {
		return nil, ErrUnsupported
	}
	if err = c.validate(caps); err != nil {
		return nil, err
	}
	c.Env = slices.Clone(c.Env)
	c.MCP = cloneMCP(c.MCP)
	c.Skills.OpenCodePaths = slices.Clone(c.Skills.OpenCodePaths)
	c.DisabledNativeMCP = slices.Clone(c.DisabledNativeMCP)
	c.Skills.SkillNames = slices.Clone(c.Skills.SkillNames)
	c.Skills.SkillDirs = maps.Clone(c.Skills.SkillDirs)
	c.HarnessOptions = maps.Clone(c.HarnessOptions)
	if c.Proxy != nil {
		proxy := *c.Proxy
		proxy.Routes = maps.Clone(proxy.Routes)
		c.Proxy = &proxy
	}
	s := &Session{
		iteration: c.Iteration,
		caps:      caps, cwd: c.CWD, id: c.SessionID, codex: c.Harness == "codex",
		closed: make(chan struct{}), done: make(chan struct{}), events: make(chan Event, 128),
		pending: make(map[string]func(frame)), permissions: make(map[string]approval),
	}

	s.life = lifecycle{config: c, initial: cloneCaps(caps), state: "new"}
	return s, nil
}

func cloneCaps(c Capabilities) Capabilities {
	c.Modes = slices.Clone(c.Modes)
	c.Fields = maps.Clone(c.Fields)
	c.HarnessOptions = maps.Clone(c.HarnessOptions)
	for _, fields := range []map[string]Field{c.Fields, c.HarnessOptions} {
		for k, f := range fields {
			f.Values = slices.Clone(f.Values)
			fields[k] = f
		}
	}
	return c
}

func (s *Session) Start(ctx context.Context) error {
	l := &s.life
	l.mu.Lock()
	if l.state != "new" {
		l.mu.Unlock()
		return ErrBusy
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	l.cancel, l.state, l.startedAt = cancel, "starting", time.Now()
	c := l.config
	l.config = Config{}
	l.mu.Unlock()
	err := ctx.Err()
	if err == nil {
		err = c.prepareProxy(ctx)
	}
	if err == nil {
		err = s.start(c)
	}
	if err != nil {
		close(s.events)
		close(s.done)
		l.mu.Lock()
		l.state = "closed"
		l.mu.Unlock()
		return err
	}
	s.caps.Installed = true
	switch {
	case s.claude != nil:
		err = s.openClaude(ctx, c)
	case s.codex:
		err = s.openCodex(ctx, c)
	default:
		err = s.openACP(ctx, c)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		s.mu.Lock()
		select {
		case <-s.closed:
			err = ErrClosed
		default:
			if c.SessionID != "" {
				s.refreshTitleLocked()
			}
			if s.lifecycleEvents {
				s.publish(Event{Kind: "started", SessionID: s.id})
			}
		}
		s.mu.Unlock()
	}
	if err != nil {
		l.state = "closed"
		s.stop()
		<-s.done
		return err
	}
	l.state = "running"
	return nil
}

func (s *Session) Close() error {
	l := &s.life
	l.mu.Lock()
	switch l.state {
	case "new":
		l.state = "closed"
		close(s.events)
		close(s.done)
	case "starting":
		l.cancel()
	case "running":
		s.stop()
	}
	l.mu.Unlock()
	<-s.done
	return nil
}

func (s *Session) ready() bool {
	s.life.mu.Lock()
	defer s.life.mu.Unlock()
	select {
	case <-s.done:
		return false
	default:
		return s.life.state == "running"
	}
}

func (s *Session) Status() Status {
	s.life.mu.Lock()
	defer s.life.mu.Unlock()
	st := Status{State: s.life.state, StartedAt: s.life.startedAt}
	if st.State == "new" || st.State == "starting" {
		return st
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st.PID, st.SessionID, st.Snapshot = s.pid, s.id, s.snapshotLocked()
	select {
	case <-s.done:
		st.State = "closed"
	default:
	}
	return st
}

func (s *Session) Capabilities() Capabilities {
	s.life.mu.Lock()
	defer s.life.mu.Unlock()
	if s.life.state == "new" || s.life.state == "starting" {
		return cloneCaps(s.life.initial)
	}
	return cloneCaps(s.caps)
}

func (*Session) Screen() (string, error)                     { return "", ErrUnsupported }
func (*Session) SendKeys([]KeyItem) error                    { return ErrUnsupported }
func (*Session) Attach(int, int) (io.ReadWriteCloser, error) { return nil, ErrUnsupported }
func (*Session) Resize(int, int) error                       { return ErrUnsupported }
