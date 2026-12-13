package tasksmodule

import (
	"errors"
	"fmt"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

func goalTransition(e modproto.Event) (modproto.AgentConfigChanged, error) {
	change, valid := modkit.GoalConfigChange(e.Data)
	if !valid || e.Type != modproto.EventAgentConfigChanged || e.Seq <= 0 || !modproto.ValidAgentName(e.Agent) {
		return modproto.AgentConfigChanged{}, fmt.Errorf("malformed Goal transition at sequence %d", e.Seq)
	}
	return change, nil
}

var errIncompatibleGoalPair = errors.New("incompatible Goal event cursor and core database")

// Only a confirmed gap permits moving forward. Rewinding an ahead cursor
// would count previously handled iteration ends a second time.
func retentionStart(after int64, err error) (int64, error) {
	var ce *modkit.CoreError
	if !modkit.IsCursorExpired(err) || !errors.As(err, &ce) || ce.FirstSeq <= 0 || after < 0 {
		return after, errors.New("unconfirmed event retention boundary")
	}
	if after >= ce.FirstSeq-1 {
		return after, errIncompatibleGoalPair
	}
	return ce.FirstSeq - 1, nil
}
