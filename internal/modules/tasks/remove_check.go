package tasksmodule

import (
	"context"
	"errors"

	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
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
// Without a pool source it answers an error -- never a panic and never an
// allow: the host maps a hook error to 503 module_unavailable, so removal
// stays fail-closed.
func (c *RemovalChecker) Check(ctx context.Context, req modproto.AgentRemoveCheckRequest) (modproto.AgentRemoveCheckResponse, error) {
	if c == nil || c.Pools == nil {
		return modproto.AgentRemoveCheckResponse{}, errors.New("agent removal check has no pool source")
	}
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
