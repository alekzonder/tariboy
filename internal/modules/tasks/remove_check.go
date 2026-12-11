package tasksmodule

import (
	"context"

	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/tasks"
)

// PoolLister lists the queue pools holding one agent: *tasks.Service.
type PoolLister interface {
	PoolMemberships(ctx context.Context, agent string) ([]tasks.PoolMembership, error)
}

// RemovalChecker answers agent.remove.check from the tasks pool memberships:
// an agent in no pool may be removed; a pool member is refused with the
// message the core's pool check produced before the check moved here.
type RemovalChecker struct {
	Pools PoolLister
}

// Check refuses the removal of a pool member and allows any other agent.
func (c *RemovalChecker) Check(ctx context.Context, req modproto.AgentRemoveCheckRequest) (modproto.AgentRemoveCheckResponse, error) {
	pools, err := c.Pools.PoolMemberships(ctx, req.Agent)
	if err != nil {
		return modproto.AgentRemoveCheckResponse{}, err
	}
	if len(pools) == 0 {
		return modproto.AgentRemoveCheckResponse{Allow: true}, nil
	}
	return modproto.AgentRemoveCheckResponse{Allow: false,
		Message: tasks.PoolMembershipMessage(req.Agent, pools)}, nil
}
