package loop

import (
	"errors"
	"fmt"
	"regexp"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// requestModeText is the text of the request mode when no module answers.
const requestModeText = "No goal task is selected: work from the one-shot instruction or the messages."

// noGoalText is the Goal section when no module fills it.
const noGoalText = "No goal selected for this iteration."

// ErrIterationModeNotSet rejects a prompt built without a mode, so a caller
// that forgets the mode fails instead of telling the agent a wrong one.
var ErrIterationModeNotSet = errors.New("iteration mode is not set")

// ErrIterationModeInvalid rejects a mode name that is not a short lower-case
// name (modeName): the core writes the name into the prompt, so a name the
// module got wrong fails the preparation instead of reaching the agent.
var ErrIterationModeInvalid = errors.New("iteration mode name is invalid")

// modeName is the form of a mode name.
var modeName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// CheckIterationMode checks the mode name of an answer of iteration.prepare:
// ErrIterationModeNotSet for an empty name, ErrIterationModeInvalid with the
// name quoted for a name that is not of the form modeName. A well-formed name
// the core does not know is accepted.
func CheckIterationMode(mode string) error {
	switch {
	case mode == "":
		return ErrIterationModeNotSet
	case !modeName.MatchString(mode):
		return fmt.Errorf("%w: %q does not match %s", ErrIterationModeInvalid, mode, modeName)
	}
	return nil
}

// formatIterationMode is the mode line of the prompt: the mode's name and
// its text. The mode is a name the module of iteration.prepare gives, with
// the text the prompt writes after it. The core knows one mode, the request
// iteration without a focus (modproto.ModeRequest), and its text: the request
// mode without a text gets the core's own text. Any other name is written as
// the module names it.
func formatIterationMode(mode, text string) (string, error) {
	if err := CheckIterationMode(mode); err != nil {
		return "", err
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
