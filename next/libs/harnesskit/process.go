package harnesskit

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ProcessCommand records the group before exec while the bootstrap still holds the lease.
// The harness can close arbitrary descriptors without losing the fence.
func ProcessCommand(argv []string, lease *os.File) *exec.Cmd {
	if lease == nil {
		return exec.Command(argv[0], argv[1:]...)
	}
	args := []string{"-c", `echo "$$" >&3 || exit 1; exec 3>&-; exec "$@"`, "tariboy-launch"}
	cmd := exec.Command("/bin/sh", append(args, argv...)...)
	cmd.ExtraFiles = []*os.File{lease}
	return cmd
}

type process struct {
	mu     sync.Mutex
	config Config
	caps   Capabilities
	status Status
	events chan Event
	done   chan struct{}
	cancel context.CancelFunc
	term   *terminal
}

func newProcess(c Config) (Harness, error) {
	caps, err := c.Catalog()
	if err != nil {
		return nil, err
	}
	if err = c.validate(caps); err != nil {
		return nil, err
	}
	if !c.Bare {
		if !filepath.IsAbs(c.PromptPath) {
			return nil, ErrInvalid
		}
		info, err := os.Stat(c.PromptPath)
		if err != nil || !info.Mode().IsRegular() {
			return nil, ErrInvalid
		}
	}
	if c.Env == nil {
		c.Env = os.Environ()
	} else {
		c.Env = slices.Clone(c.Env)
	}
	c.MCP = cloneMCP(c.MCP)
	c.Skills.OpenCodePaths = slices.Clone(c.Skills.OpenCodePaths)
	c.DisabledNativeMCP = slices.Clone(c.DisabledNativeMCP)
	c.Skills.Args = slices.Clone(c.Skills.Args)
	c.Skills.Env = slices.Clone(c.Skills.Env)
	if c.Proxy != nil {
		proxy := *c.Proxy
		proxy.Routes = maps.Clone(proxy.Routes)
		c.Proxy = &proxy
	}
	if DescribeMode(c.Mode).Terminal {
		var tc TerminalConfig
		if c.Tmux != nil {
			tc = *c.Tmux
			tc.Supervisor = slices.Clone(tc.Supervisor)
			tc.Env = slices.Clone(tc.Env)
		}
		if c.StartupLease != nil && len(tc.Supervisor) == 0 {
			return nil, ErrInvalid
		}
		c.Tmux = &tc
	}
	if c.Harness == "claude" {
		c.SessionID = ensureUUID(c.SessionID)
	}
	caps.Model, caps.Effort, caps.PermissionMode = c.Model, c.Effort, c.PermissionMode
	return &process{config: c, caps: caps, status: Status{State: "new", ExitCode: -1, SessionID: c.SessionID}, events: make(chan Event, 2), done: make(chan struct{})}, nil
}

func (p *process) Capabilities() Capabilities {
	p.mu.Lock()
	defer p.mu.Unlock()
	return cloneCaps(p.caps)
}
func (p *process) Status() Status {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.status
}

func (p *process) Events() <-chan Event                   { return p.events }
func (*process) Respond(string, string) error             { return ErrUnsupported }
func (*process) History(context.Context) ([]Event, error) { return nil, ErrUnsupported }

func (p *process) Start(ctx context.Context) error {
	p.mu.Lock()
	if p.status.State != "new" {
		p.mu.Unlock()
		return ErrBusy
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	p.cancel = cancel
	p.status.State, p.status.StartedAt = "starting", time.Now()
	c, caps := p.config, cloneCaps(p.caps)
	p.config = Config{}
	p.mu.Unlock()

	pid, wait, err := p.spawn(ctx, c, &caps)
	if err == nil && c.Started != nil {
		err = c.Started(pid)
	}
	p.mu.Lock()
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		p.mu.Unlock()
		if wait != nil {
			cancel()
			wait(ctx)
		}
		p.finish(-1)
		return err
	}
	run, stop := context.WithCancel(context.Background())
	p.cancel, p.caps = stop, caps
	p.status.PID, p.status.State, p.status.Seq = pid, "running", 1
	p.events <- Event{Seq: 1, Kind: "started", SessionID: c.SessionID}
	p.mu.Unlock()
	go func() { defer stop(); p.finish(wait(run)) }()
	return nil
}

func (p *process) spawn(ctx context.Context, c Config, caps *Capabilities) (int, func(context.Context) int, error) {
	bin, err := c.preflight(ctx, caps)
	if err != nil {
		return 0, nil, err
	}
	if err = c.prepareProxy(ctx); err != nil {
		return 0, nil, err
	}
	argv, env, err := c.launch(bin)
	if err != nil {
		return 0, nil, err
	}
	if err = ctx.Err(); err != nil {
		return 0, nil, err
	}
	if DescribeMode(c.Mode).Terminal {
		t, pid, err := startTerminal(ctx, c, argv, env)
		if err != nil {
			return 0, nil, err
		}
		p.mu.Lock()
		p.term = t
		p.mu.Unlock()
		return pid, t.wait, nil
	}
	cmd := ProcessCommand(argv, c.StartupLease)
	cmd.Env, cmd.Dir, cmd.Stdout, cmd.Stderr = env, c.CWD, c.Stdout, c.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.WaitDelay = time.Second
	if cmd.Start() != nil {
		return 0, nil, ErrClosed
	}
	return cmd.Process.Pid, func(run context.Context) int { return waitProcess(run, cmd, c.TermGrace) }, nil
}

func waitProcess(ctx context.Context, cmd *exec.Cmd, grace time.Duration) int {
	// Keep the leader unreaped until its group has been stopped to pin the PID.
	pid := cmd.Process.Pid
	exited := make(chan error, 1)
	go func() { exited <- waitChildExit(pid) }()
	var err error
	select {
	case err = <-exited:
	case <-ctx.Done():
		syscall.Kill(-pid, syscall.SIGTERM)
		if grace <= 0 {
			grace = 2 * time.Second
		}
		select {
		case err = <-exited:
		case <-time.After(grace):
		}
	}
	syscall.Kill(-pid, syscall.SIGKILL)
	cmd.Wait()
	if err != nil || cmd.ProcessState == nil {
		return -1
	}
	ws := cmd.ProcessState.Sys().(syscall.WaitStatus)
	if ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return ws.ExitStatus()
}

func (p *process) finish(code int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.status.State, p.status.ExitCode = "closed", code
	if p.status.Seq != 0 {
		p.status.Seq++
		p.events <- Event{Seq: p.status.Seq, Kind: "exited", SessionID: p.status.SessionID}
	}
	close(p.events)
	close(p.done)
}
func (p *process) Cancel() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch p.status.State {
	case "new":
		p.status.State = "closed"
		close(p.events)
		close(p.done)
	case "starting", "running":
		p.status.State = "stopping"
		p.cancel()
	}
	return nil
}
func (p *process) Close() error { p.Cancel(); <-p.done; return nil }

// ExecMessages decodes structured exec output from a timestamped journal.
func ExecMessages(text string) []Event {
	var messages []Event
	for line := range strings.SplitSeq(text, "\n") {
		_, raw, ok := strings.Cut(line, "[stdout] ")
		if !ok {
			continue
		}
		var frame struct {
			Type string
			Item struct{ Type, Text string }
		}
		if json.Unmarshal([]byte(raw), &frame) == nil && frame.Type == "item.completed" && frame.Item.Type == "agent_message" && frame.Item.Text != "" {
			messages = append(messages, Event{Kind: "message", Text: frame.Item.Text})
		}
	}
	return messages
}
