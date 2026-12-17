package tasks

import (
	"context"
	"fmt"
	"strings"
)

// PoolMembership names one task queue agent pool an agent belongs to.
type PoolMembership struct {
	Queue string
	Pool  string
}

// PoolMemberships lists the task queue agent pools that hold the agent,
// ordered by queue and pool. Private checks serialize with membership changes
// but remain local and read-only, even when reference repair is pending.
func (s *TaskService) PoolMemberships(ctx context.Context, name string) ([]PoolMembership, error) {
	if s.poolRefs != nil {
		if err := s.poolRefs.lock(ctx); err != nil {
			return nil, err
		}
		defer s.poolRefs.unlock()
	}
	rows, err := s.reader().QueryContext(ctx, `SELECT p.queue_prefix, p.name
		FROM task_agent_pool_members m JOIN task_agent_pools p ON p.id = m.pool_id
		WHERE m.agent = ? ORDER BY p.queue_prefix, p.name`, name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PoolMembership
	for rows.Next() {
		var pm PoolMembership
		if err := rows.Scan(&pm.Queue, &pm.Pool); err != nil {
			return nil, err
		}
		out = append(out, pm)
	}
	return out, rows.Err()
}

// PoolMembershipMessage is the refusal text for an agent that still belongs
// to the given pools, in their order.
func PoolMembershipMessage(agent string, pools []PoolMembership) string {
	names := make([]string, len(pools))
	for i, p := range pools {
		names[i] = fmt.Sprintf("agent pool %s in queue %s", p.Pool, p.Queue)
	}
	return fmt.Sprintf("agent %s is a member of %s; remove it from the pool in the queue settings, then delete the agent",
		agent, strings.Join(names, ", "))
}
