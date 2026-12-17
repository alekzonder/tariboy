package loop

import (
	"context"
	"errors"
	"log/slog"
	"slices"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// maxPrepareLetters bounds the open letters iteration.prepare gets: the
// mailbox has no upper bound of its own (messages_max_queue may be unset),
// and the module reads every letter it gets in one statement. The first
// letters in render order are the ones an iteration renders.
const maxPrepareLetters = 500

// askPrepare asks mail.tidy, then iteration.prepare what the iteration works
// on, and stores the answer in in.
//
// The tidy comes before the open letters are read and before the request's
// moment is taken: the module applies the end of the agent's previous
// iteration there. A letter that end closed is then not sent, one its Goal
// reconcile sent is, and the moment (the iteration's prepared moment) comes
// after both.
//
// Without a hook or a provider, in keeps the request iteration
// readPrepareInputs set. The call is bounded by prepareTimeout, by default
// the same limit the host applies to the hook: the loop keeps its own bound
// so it does not depend on the host's.
func (r *ShimRunner) askPrepare(ctx context.Context, ag agent.Agent, iterationID string, in *prepareInputs) error {
	if r.cfg.PrepareIteration == nil {
		return nil
	}
	agentName := ag.Name
	tidyMail(ctx, r.cfg.TidyMail, r.cfg.Logger, agentName)
	req := modproto.IterationPrepareRequest{Agent: agentName, Iteration: iterationID, At: r.cfg.Clock().UTC(), AgentConfig: ag.ModuleView()}
	req.AgentConfig.Group = in.group.Name
	req.Letters, req.LettersKnown = r.prepareLetters(agentName)
	timeout := r.prepareTimeout
	if timeout <= 0 {
		timeout = modproto.IterationPrepareTimeout
	}
	hookCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	resp, handled, err := r.cfg.PrepareIteration(hookCtx, req)
	if err != nil {
		return err
	}
	if !handled {
		return nil
	}
	if err := CheckIterationMode(resp.Focus.Mode); err != nil {
		return err
	}
	in.focus, in.labels, in.slots = resp.Focus, resp.Labels, resp.Slots
	// Letters the core could not read are all rendered, whatever the answer.
	in.lettersByFocus = resp.LettersByFocus && req.LettersKnown
	if r.cfg.GoalRead != nil {
		r.cfg.GoalRead(agentName, iterationID, in.focus.Key, req.At)
	}
	return nil
}

// tidyMail asks mail.tidy to close the agent's letters that are no work of
// it now. A failure is logged and the caller goes on: at Debug when the
// provider is not running, which is reported elsewhere, at Warn otherwise.
func tidyMail(ctx context.Context, tidy func(context.Context, string) (bool, error), log *slog.Logger, agentName string) {
	if tidy == nil {
		return
	}
	if _, err := tidy(ctx, agentName); err != nil {
		level := slog.LevelWarn
		if errors.Is(err, modulehost.ErrNotRunning) {
			level = slog.LevelDebug
		}
		log.Log(context.Background(), level, "tidy mail", "agent", agentName, "err", err)
	}
}

// prepareLetters is the open letters of agent for iteration.prepare in render
// order, at most maxPrepareLetters, and whether they could be read.
func (r *ShimRunner) prepareLetters(agentName string) ([]modproto.IterationLetter, bool) {
	read := r.openLetters
	if read == nil {
		if r.cfg.Mail == nil {
			return nil, false
		}
		read = r.cfg.Mail.OpenLetters
	}
	open, err := read(agentName)
	if err != nil {
		r.cfg.Logger.Warn("read open letters", "agent", agentName, "err", err)
		return nil, false
	}
	if len(open) > maxPrepareLetters {
		r.cfg.Logger.Debug("open letters cut for iteration.prepare", "agent", agentName,
			"open", len(open), "sent", maxPrepareLetters)
		open = open[:maxPrepareLetters]
	}
	letters := make([]modproto.IterationLetter, 0, len(open))
	for _, l := range open {
		letters = append(letters, iterationLetter(l))
	}
	return letters, true
}

func iterationLetter(l mail.OpenLetter) modproto.IterationLetter {
	return modproto.IterationLetter{ID: l.ID, Kind: l.Kind, From: l.From, FocusKey: l.FocusKey, Data: l.Data}
}

// wakeForOtherTasks asks for the next message iteration when a done iteration
// left open letters only about other tasks. While a letter of its own task is
// open (an unanswered request), that task would come first again, so no wake.
func (r *ShimRunner) wakeForOtherTasks(agentName, taskKey string) {
	if r.cfg.WakeMessages == nil || r.cfg.Mail == nil {
		return
	}
	keys, err := r.cfg.Mail.OpenTaskKeys(agentName)
	if err != nil {
		r.cfg.Logger.Warn("read letter tasks", "agent", agentName, "err", err)
		return
	}
	if len(keys) > 0 && !slices.Contains(keys, taskKey) {
		r.cfg.WakeMessages(agentName)
	}
}
