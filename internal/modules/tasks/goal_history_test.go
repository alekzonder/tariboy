package tasksmodule

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

func TestGoalTransitionShape(t *testing.T) {
	t.Parallel()
	event := func() modproto.Event {
		return modproto.Event{Type: modproto.EventAgentConfigChanged, Seq: 1<<53 + 1, Agent: "a", Data: map[string]any{"field": "goal_enabled", "enabled": false, "goal_config_revision": json.Number("9007199254740993")}}
	}
	if got, err := goalTransition(event()); err != nil || got != (modproto.AgentConfigChanged{Field: "goal_enabled", GoalConfigRevision: 1<<53 + 1}) {
		t.Fatalf("change = %+v, %v", got, err)
	}
	reject := func(e modproto.Event) {
		t.Helper()
		if _, err := goalTransition(e); err == nil {
			t.Errorf("accepted %#v", e)
		}
	}
	for _, key := range []string{"field", "enabled", "goal_config_revision"} {
		e := event()
		delete(e.Data, key)
		reject(e)
		e.Data[key] = nil
		reject(e)
	}
	for _, n := range []any{json.Number("-1"), json.Number("0"), json.Number("1.0"), json.Number("1e2"), json.Number("9223372036854775808"), "1", false, float64(1 << 53)} {
		e := event()
		e.Data["goal_config_revision"] = n
		reject(e)
	}
	e := event()
	e.Type = modproto.EventAgentChanged
	reject(e)
	e = event()
	e.Seq = 0
	reject(e)
	e = event()
	e.Agent = ""
	reject(e)
	e = event()
	e.Data["enabled"] = "false"
	reject(e)
	e = event()
	e.Data["field"] = "enabled"
	reject(e)
	e = event()
	e.Data["task_key"] = "TASK-1"
	reject(e)
}

func TestGoalRetentionStart(t *testing.T) {
	t.Parallel()
	failure := func(n int64) error {
		return fmt.Errorf("events: %w", &modkit.CoreError{Status: 410, Code: modproto.CodeCursorExpired, FirstSeq: n})
	}
	if got, err := retentionStart(4, failure(1<<53+1)); err != nil || got != 1<<53 {
		t.Fatalf("resume = %d, %v", got, err)
	}
	for _, after := range []int64{4, 5, 100} {
		if got, err := retentionStart(after, failure(5)); got != after || !errors.Is(err, errIncompatibleGoalPair) {
			t.Errorf("after %d = %d, %v", after, got, err)
		}
	}
	for _, cause := range []error{nil, errors.New("fail"), failure(0), failure(-1), &modkit.CoreError{Status: 410, Code: "invalid", FirstSeq: 11}, &modkit.CoreError{Status: 500, Code: modproto.CodeCursorExpired, FirstSeq: 11}} {
		if got, err := retentionStart(4, cause); got != 4 || err == nil || errors.Is(err, errIncompatibleGoalPair) {
			t.Errorf("cause %v = %d, %v", cause, got, err)
		}
	}
}
