package tasks

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// AgentSnapshot is an immutable, pure projection of the agents and groups
// of the core, loaded before any transaction of an operation. Repository
// code reads it but never calls its source: visibility, mentions, pool
// membership and startup orphan cleanup decide from the snapshot alone.
type AgentSnapshot struct {
	agents          map[string]modproto.AgentView
	groups          map[string]bool
	goals           map[string]string
	ownerGeneration *GoalGeneration
	admission       *GoalPass
}

// agentSnapshotSource is the narrow agent read of the core the snapshot
// loads its Agents and Groups from, once per operation that needs them.
type agentSnapshotSource interface {
	Agents(context.Context) ([]modproto.AgentView, error)
	Groups(context.Context) ([]modproto.GroupView, error)
}

// NewAgentSnapshot builds a snapshot from projection slices, copying them
// so later mutation of the inputs cannot move it.
func NewAgentSnapshot(agents []modproto.AgentView, groups []modproto.GroupView) AgentSnapshot {
	s := AgentSnapshot{
		agents: make(map[string]modproto.AgentView, len(agents)),
		groups: make(map[string]bool, len(groups)),
	}
	for _, view := range agents {
		s.agents[view.Name] = view
	}
	for _, group := range groups {
		s.groups[group.Name] = true
	}
	return s
}

// WorkflowPreviewActor is only for GetWorkflow and GetTask during a dry run.
// The validated agent_config supplies just this agent's visibility.
func WorkflowPreviewActor(view modproto.AgentView) Actor {
	actor := AgentActor(view.Name)
	snap := NewAgentSnapshot([]modproto.AgentView{view}, nil)
	actor.snapshot = &snap
	return actor
}

// Exists reports whether name is a registered agent in the snapshot.
func (s AgentSnapshot) Exists(name string) bool {
	_, ok := s.agents[name]
	return ok
}

// Group returns the group of name, or "" when it is unknown or groupless.
func (s AgentSnapshot) Group(name string) string {
	return s.agents[name].Group
}

// View returns a copy of the projection of name.
func (s AgentSnapshot) View(name string) (modproto.AgentView, bool) {
	view, ok := s.agents[name]
	return view, ok
}

// GroupNames returns the stored group names, sorted.
func (s AgentSnapshot) GroupNames() []string {
	out := make([]string, 0, len(s.groups))
	for name := range s.groups {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// names returns the registered agent names, sorted.
func (s AgentSnapshot) names() []string {
	out := make([]string, 0, len(s.agents))
	for name := range s.agents {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// WithCurrentGoals returns a copy with the Goals of task_agent_goals
// overlaid: a row present, an empty key included, overrides the possibly
// stale core projection; a missing row falls back to the AgentView. Only
// workflow availability (Task 6) reads the overlay; ordinary visibility
// never consults Goal state.
func (s AgentSnapshot) WithCurrentGoals(goals map[string]string) AgentSnapshot {
	out := AgentSnapshot{
		agents:          make(map[string]modproto.AgentView, len(s.agents)),
		groups:          make(map[string]bool, len(s.groups)),
		goals:           make(map[string]string, len(goals)),
		ownerGeneration: s.ownerGeneration,
		admission:       s.admission,
	}
	for name, view := range s.agents {
		out.agents[name] = view
	}
	for name := range s.groups {
		out.groups[name] = true
	}
	for name, key := range goals {
		out.goals[name] = key
	}
	return out
}

// CurrentGoal returns the effective current Goal key of name: the overlay
// row when present, else the projection's key.
func (s AgentSnapshot) CurrentGoal(name string) string {
	if key, ok := s.goals[name]; ok {
		return key
	}
	return s.agents[name].CurrentGoalTaskKey
}

// principalExistsSnapshot reports whether principal names a registered
// agent of the snapshot, or the customer.
func principalExistsSnapshot(snap AgentSnapshot, customer, principal string) bool {
	if name, ok := strings.CutPrefix(principal, "agent:"); ok {
		return snap.Exists(name)
	}
	return strings.HasPrefix(principal, "user:") && principal == userPrincipal(customer)
}

// errNoAgentSource is the configuration error snapshot returns when no
// agent source was installed: a wiring omission must never look like an
// empty registry of agents.
var errNoAgentSource = errors.New("tasks: no agent source configured")

// SetAgentSource sets the narrow agent read snapshots load from.
func (c *core) SetAgentSource(src agentSnapshotSource) { c.agentSource = src }

// snapshot loads Agents and Groups once through the agent source. It is
// called before any transaction of the operation that needs it, never
// from repository SQL helpers and never with the writer held.
func (c *core) snapshot(ctx context.Context) (AgentSnapshot, error) {
	if c.agentSource == nil {
		return AgentSnapshot{}, errNoAgentSource
	}
	agents, err := c.agentSource.Agents(ctx)
	if err != nil {
		return AgentSnapshot{}, err
	}
	groups, err := c.agentSource.Groups(ctx)
	if err != nil {
		var ce *modkit.CoreError
		if !errors.As(err, &ce) || ce.Status != http.StatusServiceUnavailable || ce.Code != modproto.CodeModuleUnavailable {
			return AgentSnapshot{}, err
		}
		// Groups can go offline after Agents supplied memberships. Keep only direct access.
		groups = nil
		agents = slices.Clone(agents)
		for i := range agents {
			agents[i].Group = ""
		}
	}
	return NewAgentSnapshot(agents, groups), nil
}

// actor validates actor and, for a non-customer actor, attaches a snapshot
// loaded now, before any transaction. A customer actor keeps full access
// without a fetch. An actor already carrying a snapshot keeps it.
func (c *core) actor(ctx context.Context, actor Actor) (Actor, error) {
	if err := validateActor(actor); err != nil {
		return Actor{}, err
	}
	if actor.IsCustomer || actor.snapshot != nil {
		return actor, nil
	}
	snap, err := c.snapshot(ctx)
	if err != nil {
		return Actor{}, err
	}
	actor.snapshot = &snap
	return actor, nil
}

// actorGroup is the pure snapshotted group of the actor's agent, "" when
// the actor carries no snapshot or no group, matching no task group.
func (a Actor) actorGroup() string {
	if a.snapshot == nil {
		return ""
	}
	name := strings.TrimPrefix(a.Principal, "agent:")
	return a.snapshot.Group(name)
}

// GoalGeneration belongs to the private database and advances on every
// ownership change, independently of configuration and projection revisions.
type GoalGeneration int64
type goalGenerationKey struct{}

func (g *GoalGeneration) Bind(ctx context.Context) context.Context {
	if g == nil {
		return ctx
	}
	return context.WithValue(ctx, goalGenerationKey{}, g)
}

func CapturedGoalGeneration(ctx context.Context) *GoalGeneration {
	g, _ := ctx.Value(goalGenerationKey{}).(*GoalGeneration)
	return g
}

// CaptureGoalGeneration runs once before an operation does remote work.
// Nested operations must not silently refresh a stale generation.
func CaptureGoalGeneration(ctx context.Context, reader *sql.DB) (context.Context, error) {
	if reader == nil {
		return nil, errors.New("missing private Goal reader")
	}
	if CapturedGoalGeneration(ctx) != nil {
		return ctx, nil
	}
	var generation GoalGeneration
	if err := reader.QueryRowContext(ctx, "SELECT generation FROM goal_owner_epoch WHERE singleton=1").Scan(&generation); err != nil {
		return nil, err
	}
	return generation.Bind(ctx), nil
}
