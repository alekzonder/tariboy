package loop

import (
	"context"
	"errors"
	"log/slog"
	"slices"

	"github.com/alekzonder/tariboy/internal/mail"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/plugins"
	"github.com/alekzonder/tariboy/internal/tasks"
)

// maxPrepareLetters bounds the open letters iteration.prepare gets: the
// mailbox has no upper bound of its own (messages_max_queue may be unset),
// and the module reads every letter it gets in one statement. The first
// letters in render order are the ones an iteration renders.
const maxPrepareLetters = 500

// onlyMailUnreachable reports whether err is an unreachable core and nothing
// else: every error a join holds, at any depth, is unreachable.
func onlyMailUnreachable(err error) bool {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		errs := joined.Unwrap()
		for _, e := range errs {
			if !onlyMailUnreachable(e) {
				return false
			}
		}
		return len(errs) > 0
	}
	return tasks.MailUnreachable(err)
}

// askPrepare asks iteration.prepare what the iteration works on and stores
// the answer in in. Without a hook or a provider in keeps the request
// iteration readPrepareInputs set. The call is bounded by prepareTimeout as
// well as by the host, so no hook keeps the iteration waiting longer.
func (r *ShimRunner) askPrepare(ctx context.Context, agentName, iterationID string, in *prepareInputs) error {
	if r.cfg.PrepareIteration == nil {
		return nil
	}
	req := modproto.IterationPrepareRequest{Agent: agentName, Iteration: iterationID, At: r.cfg.Clock().UTC()}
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
	if resp.Focus.Mode == "" {
		return ErrIterationModeNotSet
	}
	in.focus, in.labels, in.slots = resp.Focus, resp.Labels, resp.Slots
	// Letters the core could not read are all rendered, whatever the answer.
	in.lettersByFocus = resp.LettersByFocus && req.LettersKnown
	if r.cfg.GoalRead != nil {
		r.cfg.GoalRead(agentName, iterationID, in.focus.Key, req.At)
	}
	return nil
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
	return modproto.IterationLetter{ID: l.ID, Kind: l.Kind, From: l.From, Data: l.Data}
}

// tidyMail asks mail.tidy to close the agent's letters that are no work of
// it now, before the peek counts them. A failure is logged and the letters
// are counted as they are: at Debug when the provider is not running, which
// is reported elsewhere, at Warn otherwise.
func (m *Manager) tidyMail(agentName string) {
	if m.cfg.TidyMail == nil {
		return
	}
	if _, err := m.cfg.TidyMail(context.Background(), agentName); err != nil {
		level := slog.LevelWarn
		if errors.Is(err, plugins.ErrNotRunning) {
			level = slog.LevelDebug
		}
		m.cfg.Log.Log(context.Background(), level, "tidy mail", "agent", agentName, "err", err)
	}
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
