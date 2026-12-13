package tasksmodule

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
)

// goalRoute is the agent tool route of a Goal selection in the middle of an
// iteration, served for the image capability goalCapability.
const (
	goalRoute      = "/tools/goal/set"
	goalCapability = "goal"
)

// The answers of the route that are not task errors: the status, code and
// message of the core's handler, which served the route before this module.
var (
	errNoIteration = modkit.Error{Status: http.StatusConflict, Code: "no_iteration",
		Msg: "no iteration is currently running"}
	errMissingKey = modkit.Error{Status: http.StatusBadRequest, Code: "missing_key", Msg: "key is required"}
	// errLeaseTaken is the answer when the iteration's lease carries other
	// labels or the iteration has no live lease (or more than one).
	errLeaseTaken = modkit.Error{Status: http.StatusBadRequest, Code: "goal_failed",
		Msg: "current iteration already has a goal or no live proxy lease"}
)

// goalSelectionStore checks and stores an agent's Goal (GoalStore).
type goalSelectionStore interface {
	// Check validates the selection Set would make and writes nothing.
	Check(context.Context, modproto.AgentView, string, time.Time) (tasks.Task, error)
	// Set selects an active task assigned to agent as its sticky Goal.
	Set(context.Context, modproto.AgentView, string, time.Time) (tasks.Task, error)
}

// goalAgentReader is the narrow single-agent core reader of GoalSetter.
type goalAgentReader interface {
	Agent(context.Context, string) (modproto.AgentView, error)
}

// GoalSetter selects a task as the Goal of an agent in the middle of its
// iteration (POST /tools/goal/set): it checks the selection by reads, sets
// the iteration's focus in the core (the lease labels and the focus key, each
// only when empty), then stores the Goal; when the store fails it takes back
// what the focus call set. No core call runs inside the Goal transaction.
type GoalSetter struct {
	// Tasks reads the task as the agent and its ancestors as the customer.
	Tasks nativeTaskReader
	Goals goalSelectionStore
	// Agents loads the one core AgentView snapshot Check and Set share.
	Agents goalAgentReader
	// Focus is POST iterations/focus of the core (modkit.Client).
	Focus func(context.Context, modproto.IterationFocusRequest) (modproto.IterationFocusResponse, error)
	// Now is the clock of the checks; nil means time.Now.
	Now func() time.Time
	// Log gets the Warn of a partial attribution and of a take-back that
	// failed; nil means slog.Default().
	Log *slog.Logger
}

// GoalSetResult is the answer of the route. EpicID is blank when the agent
// may not see the root of the task tree.
type GoalSetResult struct {
	EpicID  string `json:"epic_id"`
	TaskID  string `json:"task_id"`
	Updated int    `json:"updated"`
}

// Select selects key as the Goal of agent during iteration.
func (g *GoalSetter) Select(ctx context.Context, agent, iteration, key string) (GoalSetResult, error) {
	store, _ := g.Goals.(*GoalStore)
	ctx, err := store.captureOwner(ctx)
	if err != nil {
		return GoalSetResult{}, err
	}
	attribution, err := resolveNativeTaskAttribution(ctx, g.Tasks, agent, key)
	if err != nil {
		return GoalSetResult{}, err
	}
	log := g.log()
	attribution.warnPartial(log, agent)
	taskID := attribution.TaskID
	if g.Agents == nil {
		return GoalSetResult{}, fmt.Errorf("goal selection for %s: no agent reader configured", agent)
	}
	// One loaded snapshot serves Check, the focus call and Set: reloading
	// between them could mix two Goal generations in one selection.
	view, err := g.Agents.Agent(ctx, agent)
	if err != nil {
		return GoalSetResult{}, err
	}
	if view.Name != agent {
		return GoalSetResult{}, errGoalOwnerChanged
	}
	if _, err := g.Goals.Check(ctx, view, taskID, g.now()); err != nil {
		return GoalSetResult{}, err
	}
	if err := store.gate().Check(ctx); err != nil {
		return GoalSetResult{}, err
	}
	focus, err := g.Focus(ctx, modproto.IterationFocusRequest{
		Agent: agent, Iteration: iteration, Key: taskID,
		Labels: modproto.IterationLabels{TaskID: taskID, EpicID: attribution.EpicID},
	})
	if err != nil {
		return GoalSetResult{}, err
	}
	if focus.Leases != 1 {
		g.takeBack(ctx, agent, iteration, taskID, focus.Set)
		return GoalSetResult{}, errLeaseTaken
	}
	if _, err := g.Goals.Set(ctx, view, taskID, g.now()); err != nil {
		g.takeBack(ctx, agent, iteration, taskID, focus.Set)
		return GoalSetResult{}, err
	}
	out := GoalSetResult{TaskID: taskID, Updated: focus.Leases}
	if attribution.EpicVisible {
		out.EpicID = attribution.EpicID
	}
	return out, nil
}

// takeBack clears the parts of the focus a refused selection set. A clear
// that fails is logged: the rest of the iteration's spending is then
// attributed to the task the agent tried to select.
func (g *GoalSetter) takeBack(ctx context.Context, agent, iteration, taskID string, set modproto.IterationFocusParts) {
	if !set.Key && !set.Labels {
		return
	}
	if _, err := g.Focus(ctx, modproto.IterationFocusRequest{Agent: agent, Iteration: iteration, Clear: &set}); err != nil {
		g.log().Warn("take back the focus of a failed goal selection",
			"agent", agent, "iteration", iteration, "task", taskID, "err", err)
	}
}

func (g *GoalSetter) now() time.Time {
	if g.Now == nil {
		return time.Now().UTC()
	}
	return g.Now()
}

func (g *GoalSetter) log() *slog.Logger {
	if g.Log == nil {
		return slog.Default()
	}
	return g.Log
}

// serveGoalSet serves POST /tools/goal/set of an agent's tools socket. The
// gateway has checked the goal capability. The checks run in the order of
// the core's handler: the body and its key, then the running iteration.
func (m *Module) serveGoalSet(w http.ResponseWriter, r *http.Request) {
	_, _, agent, iteration := modkit.Identity(r)
	if agent == "" {
		modkit.WriteError(w, errNoAgent)
		return
	}
	if m.cfg.GoalSet == nil {
		modkit.WriteError(w, errUnavailable)
		return
	}
	var body struct {
		Key string `json:"key"`
	}
	if !decodeJSONBody(w, r, maxToolBody, &body) {
		return
	}
	key := strings.TrimSpace(body.Key)
	if key == "" {
		modkit.WriteError(w, errMissingKey)
		return
	}
	if iteration == "" {
		modkit.WriteError(w, errNoIteration)
		return
	}
	// A caller that goes away must not stop a selection between the focus
	// call and the Goal transaction.
	result, err := m.cfg.GoalSet.Select(context.WithoutCancel(r.Context()), agent, iteration, key)
	if err != nil {
		modkit.WriteError(w, m.answer("agent "+agent+" "+r.Method+" "+goalRoute, err))
		return
	}
	modkit.WriteOK(w, result)
}
