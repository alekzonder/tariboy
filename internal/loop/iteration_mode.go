package loop

import (
	"errors"

	"github.com/alekzonder/tariboy/internal/modproto"
)

// The mode of an iteration is a name the module of iteration.prepare gives,
// with the text the prompt writes after it. The core knows one mode, the
// request iteration without a focus (modproto.ModeRequest), and its text; any
// other name is written as the module names it.

// requestModeText is the text of the request mode when no module answers.
const requestModeText = "No goal task is selected: work from the one-shot instruction or the messages."

// noGoalText is the Goal section when no module fills it.
const noGoalText = "No goal selected for this iteration."

// ErrIterationModeNotSet rejects a prompt built without a mode, so a caller
// that forgets the mode fails instead of telling the agent a wrong one.
var ErrIterationModeNotSet = errors.New("iteration mode is not set")

// formatIterationMode is the mode line of the prompt: the mode's name and
// its text. The request mode without a text gets the core's own text.
func formatIterationMode(mode, text string) (string, error) {
	if mode == "" {
		return "", ErrIterationModeNotSet
	}
	if text == "" && mode == modproto.ModeRequest {
		text = requestModeText
	}
	line := "Iteration mode: `" + mode + "`."
	if text != "" {
		line += " " + text
	}
	return line, nil
}
