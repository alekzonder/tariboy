package tasksmodule

import (
	"context"
	"sync"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

// lateCore is the module's core client for workers that are built before the
// module has its token. bind sets it once; until then every call fails with
// modkit.ErrCoreNotReady, which the workers treat as an unreachable core.
type lateCore struct {
	mu   sync.Mutex
	core modkit.Core
}

// bind makes the calls reach core.
func (c *lateCore) bind(core modkit.Core) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.core = core
}

func (c *lateCore) get() (modkit.Core, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.core == nil {
		return nil, modkit.ErrCoreNotReady
	}
	return c.core, nil
}

// SendMail implements tasks.Mailroom.
func (c *lateCore) SendMail(ctx context.Context, req modproto.MailSendRequest) (modproto.MailSendResponse, error) {
	core, err := c.get()
	if err != nil {
		return modproto.MailSendResponse{}, err
	}
	return core.SendMail(ctx, req)
}

// CloseMail implements tasks.Mailroom.
func (c *lateCore) CloseMail(ctx context.Context, req modproto.MailCloseRequest) (int, error) {
	core, err := c.get()
	if err != nil {
		return 0, err
	}
	return core.CloseMail(ctx, req)
}

// Letters implements tasks.Mailroom.
func (c *lateCore) Letters(ctx context.Context, q modproto.MailLettersQuery) ([]modproto.Letter, error) {
	core, err := c.get()
	if err != nil {
		return nil, err
	}
	return core.Letters(ctx, q)
}

// SetMailAddresses implements tasks.Mailroom.
func (c *lateCore) SetMailAddresses(ctx context.Context, addresses []string) error {
	core, err := c.get()
	if err != nil {
		return err
	}
	return core.SetMailAddresses(ctx, addresses)
}

// AddMailAddress implements tasks.Mailroom.
func (c *lateCore) AddMailAddress(ctx context.Context, address string) error {
	core, err := c.get()
	if err != nil {
		return err
	}
	return core.AddMailAddress(ctx, address)
}

// MailPosition implements tasks.Mailroom.
func (c *lateCore) MailPosition(ctx context.Context) (int64, error) {
	core, err := c.get()
	if err != nil {
		return 0, err
	}
	return core.MailPosition(ctx)
}

// SetAILimits implements tasks.Ledger.
func (c *lateCore) SetAILimits(ctx context.Context, limits []modproto.AILimit) (int, error) {
	core, err := c.get()
	if err != nil {
		return 0, err
	}
	return core.SetAILimits(ctx, limits)
}

// AIUsageSum implements tasks.Ledger.
func (c *lateCore) AIUsageSum(ctx context.Context, label string, sets []modproto.AIUsageSet) (map[string]float64, error) {
	core, err := c.get()
	if err != nil {
		return nil, err
	}
	return core.AIUsageSum(ctx, label, sets)
}

// Agent implements the narrow agent read of the Goal projection worker and
// of GoalSetter.
func (c *lateCore) Agent(ctx context.Context, name string) (modproto.AgentView, error) {
	core, err := c.get()
	if err != nil {
		return modproto.AgentView{}, err
	}
	return core.Agent(ctx, name)
}

// Agents implements the narrow agent list read of the Goal projection worker.
func (c *lateCore) Agents(ctx context.Context) ([]modproto.AgentView, error) {
	core, err := c.get()
	if err != nil {
		return nil, err
	}
	return core.Agents(ctx)
}

// RecentAgentIterations forwards the recent history projection of the
// Goal reconciler.
func (c *lateCore) RecentAgentIterations(ctx context.Context, name string) ([]modproto.IterationView, error) {
	core, err := c.get()
	if err != nil {
		return nil, err
	}
	return core.RecentAgentIterations(ctx, name)
}

// TerminalAgentIterations forwards the terminal history projection of the
// Goal reconciler.
func (c *lateCore) TerminalAgentIterations(ctx context.Context, name string) ([]modproto.IterationView, error) {
	core, err := c.get()
	if err != nil {
		return nil, err
	}
	return core.TerminalAgentIterations(ctx, name)
}

// ProjectAgentField implements the Goal projection write of the worker.
func (c *lateCore) ProjectAgentField(ctx context.Context, agent, field string, req modproto.AgentFieldProjectionRequest) (modproto.AgentView, error) {
	core, err := c.get()
	if err != nil {
		return modproto.AgentView{}, err
	}
	return core.ProjectAgentField(ctx, agent, field, req)
}

// AIUsageByLabel implements tasks.Ledger.
func (c *lateCore) AIUsageByLabel(ctx context.Context, q modproto.AIUsageQuery) ([]modproto.AIUsageRow, error) {
	core, err := c.get()
	if err != nil {
		return nil, err
	}
	return core.AIUsageByLabel(ctx, q)
}
