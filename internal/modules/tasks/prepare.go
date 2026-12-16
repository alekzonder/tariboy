package tasksmodule

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// GoalSource reads an agent's Goal from one core AgentView snapshot:
// *GoalStore. It never reads the agents table itself.
type GoalSource interface {
	// Current reconciles the agent's Goal, commits the result and returns
	// the Goal task.
	Current(context.Context, modproto.AgentView, time.Time) (tasks.Task, bool, error)
	// Candidate reports whether the agent may work key as a Goal now; it
	// writes nothing.
	Candidate(context.Context, modproto.AgentView, string, time.Time) (tasks.Task, bool, error)
	// Preview is Current without the commit, a write or an enqueue.
	Preview(context.Context, modproto.AgentView, time.Time) (tasks.Task, bool, error)
}

// PrepareTasks is the task service a Preparer reads tasks and closes stale
// letters through: *tasks.Service.
type PrepareTasks interface {
	GetTask(context.Context, tasks.Actor, string) (tasks.TaskDetail, error)
	GetWorkflow(context.Context, tasks.Actor, string) (tasks.WorkflowView, error)
	CustomerLogin() string
	CloseStaleAmong(ctx context.Context, agent string, letters []tasks.StaleCandidate) ([]string, error)
	CloseStaleTaskLetters(ctx context.Context, agent string) (int, error)
}

// Preparer answers iteration.prepare: what an iteration of an agent works
// on, the labels of its AI lease and the Goal and mode texts of its prompt;
// and mail.tidy: the close of the agent's stale task notices. It makes, in
// the same order, the decisions that moved from the loop in this change: the
// Goal read, the task choice from the open letters, the lease labels and the
// slot texts.
//
// Before it answers mail.tidy or a preparation, it applies the iteration
// events pending in the core's log (Drain), so the end of the agent's
// previous iteration is applied before the core reads its letters.
//
// The only writes of a preparation are the applied events, the reconcile
// Goals.Current commits and the close of stale letters through the core,
// made after that commit; a dry run writes nothing and calls no core.
type Preparer struct {
	Goals    GoalSource
	Tasks    PrepareTasks
	Workflow InstructionFiles // the workflow image store; may be nil
	// Drain applies the pending iteration events (IterationEvents.Drain);
	// nil drains nothing. Each call gets its own deadline, drainTimeout.
	Drain func(context.Context) error
	Log   *slog.Logger // nil means slog.Default()

	// drainTimeout, a test-only seam, replaces drainTimeout when set.
	drainTimeout time.Duration
}

// drainTimeout bounds each drain of a mail.tidy or a preparation: half of
// the mail.tidy limit. The reader applies one event at a time under its
// lock, and the Goal reconcile of an end may hold it for a while; past this
// deadline the answer goes on without the drain. What the drain started to
// apply goes on in the background (IterationEvents.Drain), and the next
// drains wait for it within their own deadline.
const drainTimeout = 5 * time.Second

// prepared is what a preparation decided: the Goal, the focus key, whether
// the letters were chosen by it, and whether the iteration is a request
// iteration about a letter task that is no Goal of the agent.
type prepared struct {
	goal           tasks.Task
	hasGoal        bool
	key            string
	lettersByFocus bool
	letterTaskOnly bool
}

// Prepare answers iteration.prepare for req.Agent.
func (p *Preparer) Prepare(ctx context.Context, req modproto.IterationPrepareRequest) (modproto.IterationPrepareResponse, error) {
	store, _ := p.Goals.(*GoalStore)
	ctx, err := store.captureOwner(ctx)
	if err != nil {
		return modproto.IterationPrepareResponse{}, err
	}
	if !req.DryRun {
		p.drain(ctx)
	}
	in, err := p.readGoal(ctx, req)
	if err != nil {
		return modproto.IterationPrepareResponse{}, err
	}
	var labels modproto.IterationLabels
	if !req.DryRun {
		if err := p.chooseTask(ctx, req, &in); err != nil {
			return modproto.IterationPrepareResponse{}, err
		}
		if labels, err = p.labels(ctx, req.Agent, in); err != nil {
			return modproto.IterationPrepareResponse{}, err
		}
	}
	mode := iterationModeFor(in.goal, in.hasGoal)
	out := modproto.IterationPrepareResponse{
		Focus:          modproto.IterationFocus{Key: in.key, Mode: mode},
		LettersByFocus: in.lettersByFocus,
		Labels:         labels,
		Slots: map[string]string{
			modproto.SlotMode: iterationModeText[mode],
			modproto.SlotGoal: goalSlot(p.goalText(ctx, req, in)),
		},
	}
	// Letter cleanup, attribution and prompt construction can outlive a replacement.
	if err := store.recheckOwner(ctx, req.AgentConfig); err != nil {
		return modproto.IterationPrepareResponse{}, err
	}
	return out, nil
}

// Tidy answers mail.tidy: it applies the pending iteration events, then
// closes the agent's stale task notices and reports how many it closed. A
// failed close is logged as the stale close of a preparation is
// (logStaleClose). An unreachable core counts as nothing closed. Tidy
// returns any other error.
func (p *Preparer) Tidy(ctx context.Context, req modproto.MailTidyRequest) (modproto.MailTidyResponse, error) {
	store, _ := p.Goals.(*GoalStore)
	gate := store.gate()
	ctx, err := gate.Admit(ctx)
	if err != nil {
		return modproto.MailTidyResponse{}, err
	}
	p.drain(ctx)
	if err := gate.Check(ctx); err != nil {
		return modproto.MailTidyResponse{}, err
	}
	n, err := p.Tasks.CloseStaleTaskLetters(ctx, req.Agent)
	if err != nil {
		p.logStaleClose(req.Agent, err)
		if tasks.MailUnreachable(err) {
			return modproto.MailTidyResponse{}, nil
		}
		return modproto.MailTidyResponse{}, err
	}
	return modproto.MailTidyResponse{Closed: n}, gate.Check(ctx)
}

// drain applies the pending iteration events within its own deadline. A
// failed drain logs at Debug if the core is unreachable or the reader
// has no worker lifetime yet, and at Warn otherwise, including timeouts.
// Preparation continues in either case.
func (p *Preparer) drain(ctx context.Context) {
	if p.Drain == nil {
		return
	}
	timeout := drainTimeout
	if p.drainTimeout > 0 {
		timeout = p.drainTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := p.Drain(ctx); err != nil {
		level := slog.LevelWarn
		if tasks.MailUnreachable(err) && !errors.Is(err, context.DeadlineExceeded) {
			level = slog.LevelDebug
		}
		p.log().Log(context.Background(), level, "drain iteration events", "err", err)
	}
}

func (p *Preparer) log() *slog.Logger {
	if p.Log == nil {
		return slog.Default()
	}
	return p.Log
}

// agentViewFor returns the snapshot carried by req. It is a read of
// req.Agent only when its Name is non-empty and matches: a snapshot of
// another agent, or an empty one a malformed caller substituted, is not a
// read of this agent at all and fails closed as no row.
func agentViewFor(req modproto.IterationPrepareRequest) (modproto.AgentView, bool) {
	view := req.AgentConfig
	return view, view.Name != "" && view.Name == req.Agent
}

// readGoal reads the agent's Goal: reconciled and committed, or in a dry run
// previewed without a write. It is the focus until the letters choose another.
func (p *Preparer) readGoal(ctx context.Context, req modproto.IterationPrepareRequest) (prepared, error) {
	view, ok := agentViewFor(req)
	if !ok {
		return prepared{}, fmt.Errorf("read current agent goal: %w", sql.ErrNoRows)
	}
	var goal tasks.Task
	var err error
	if req.DryRun {
		goal, ok, err = p.Goals.Preview(ctx, view, req.At)
	} else {
		goal, ok, err = p.Goals.Current(ctx, view, req.At)
	}
	if err != nil {
		return prepared{}, fmt.Errorf("read current agent goal: %w", err)
	}
	in := prepared{goal: goal, hasGoal: ok}
	if ok {
		in.key = goal.Key
	}
	return in, nil
}

// chooseTask sets the focus from the agent's open letters: a task the agent
// may work as a Goal is shown as one; another task makes a request iteration
// about that task. Stale notices are closed first and do not count. When the
// core could not read the letters, the Goal stays and every letter is
// rendered.
func (p *Preparer) chooseTask(ctx context.Context, req modproto.IterationPrepareRequest, in *prepared) error {
	if !req.LettersKnown {
		// The stale notices are closed whether or not the core could read
		// the letters, so the module reads them itself here.
		if _, err := p.Tasks.CloseStaleTaskLetters(ctx, req.Agent); err != nil {
			p.logStaleClose(req.Agent, err)
		}
		return nil
	}
	in.lettersByFocus = true
	key := chooseIterationTask(in.key, in.hasGoal, p.letterKeys(ctx, req.Agent, req.Letters))
	if key == in.key {
		return nil
	}
	in.key, in.goal, in.hasGoal = key, tasks.Task{}, false
	if key == "" {
		return nil
	}
	view, viewOK := agentViewFor(req)
	if !viewOK {
		p.log().Warn("read letter task as a goal", "agent", req.Agent, "task", key, "err", sql.ErrNoRows)
		in.goal, in.hasGoal = tasks.Task{}, false
		in.letterTaskOnly = true
		return nil
	}
	task, ok, err := p.Goals.Candidate(ctx, view, key, req.At)
	if err != nil {
		if tasks.CapturedGoalGeneration(ctx) != nil {
			return err
		}
		p.log().Warn("read letter task as a goal", "agent", req.Agent, "task", key, "err", err)
	}
	in.goal, in.hasGoal = task, ok && err == nil
	in.letterTaskOnly = !in.hasGoal
	return nil
}

// letterKeys closes the stale notices among letters through the core and
// returns the focus key of every other letter, in order ("" for a letter
// about no task). The key is the one the core computed: the core selects an
// iteration's letters by it, so the choice and the selection agree whatever
// data.task_key holds. When the close fails, every letter stays.
func (p *Preparer) letterKeys(ctx context.Context, agent string, letters []modproto.IterationLetter) []string {
	candidates := make([]tasks.StaleCandidate, 0, len(letters))
	for _, l := range letters {
		if l.FocusKey != "" {
			candidates = append(candidates, tasks.StaleCandidate{ID: l.ID, Kind: l.Kind, TaskKey: l.FocusKey})
		}
	}
	closed, err := p.Tasks.CloseStaleAmong(ctx, agent, candidates)
	if err != nil {
		p.logStaleClose(agent, err)
	}
	keys := make([]string, 0, len(letters))
	for _, l := range letters {
		if slices.Contains(closed, l.ID) {
			continue
		}
		keys = append(keys, l.FocusKey)
	}
	return keys
}

// chooseIterationTask picks the one task an iteration works from the agent's
// Goal and the tasks of its open letters, in render order ("" is a letter
// about no task): the Goal while it has letters or no letter is open,
// otherwise the task of the first letter.
func chooseIterationTask(goal string, hasGoal bool, keys []string) string {
	if len(keys) == 0 || (hasGoal && slices.Contains(keys, goal)) {
		return goal
	}
	return keys[0]
}

// logStaleClose logs an unreachable core at Debug and other errors at Warn.
// The next preparation repeats the check.
func (p *Preparer) logStaleClose(agent string, err error) {
	level := slog.LevelWarn
	if tasks.MailUnreachable(err) {
		level = slog.LevelDebug
	}
	p.log().Log(context.Background(), level, "close stale task letters", "agent", agent, "err", err)
}

// labels are the labels of the iteration's AI lease: the Goal and the root
// of its task tree, or those of the letter task, or none.
func (p *Preparer) labels(ctx context.Context, agent string, in prepared) (modproto.IterationLabels, error) {
	switch {
	case in.hasGoal:
		if in.goal.ParentKey == "" {
			return modproto.IterationLabels{TaskID: in.goal.Key, EpicID: in.goal.Key}, nil
		}
		attribution, err := resolveNativeTaskAttribution(ctx, p.Tasks, agent, in.goal.Key)
		if err != nil {
			return modproto.IterationLabels{}, fmt.Errorf("resolve current agent goal attribution: %w", err)
		}
		attribution.warnPartial(p.log(), agent)
		return modproto.IterationLabels{TaskID: attribution.TaskID, EpicID: attribution.EpicID}, nil
	case in.letterTaskOnly:
		// The agent knows the key from its letter; the root key is shown to
		// it only by the usual EpicVisible rule, never here.
		attribution, err := resolveLetterTaskAttribution(ctx, p.Tasks, agent, in.key)
		switch {
		case errors.Is(err, errLetterTaskUnreadable):
			p.log().Warn("letter task attribution unavailable, iteration runs unattributed",
				"agent", agent, "task", in.key, "err", err)
			return modproto.IterationLabels{}, nil
		case err != nil:
			return modproto.IterationLabels{}, fmt.Errorf("resolve letter task attribution: %w", err)
		}
		attribution.warnPartial(p.log(), agent)
		return modproto.IterationLabels{TaskID: attribution.TaskID, EpicID: attribution.EpicID}, nil
	}
	return modproto.IterationLabels{}, nil
}

// goalText is the Goal block of the iteration: the Goal's, the letter
// task's, or none.
func (p *Preparer) goalText(ctx context.Context, req modproto.IterationPrepareRequest, in prepared) string {
	switch {
	case in.hasGoal:
		actor := tasks.AgentActor(req.Agent)
		if req.DryRun && in.goal.WorkflowDigest != "" {
			actor = tasks.WorkflowPreviewActor(req.AgentConfig)
		}
		src := taskWorkflowGoals{Tasks: p.Tasks, Images: p.Workflow, Log: p.log()}
		return runtimeGoal(ctx, src, in.goal, actor, p.log())
	case in.letterTaskOnly:
		return letterTaskGoal(in.key)
	}
	return ""
}
