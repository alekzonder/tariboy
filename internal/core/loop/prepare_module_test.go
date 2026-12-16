package loop

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/mail"
	tasksmodule "github.com/alekzonder/tariboy/internal/modules/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/taskstest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// A letter whose data.task_key is the number 12, answered by the tasks
// module's real Preparer: the module chooses the key the core computes for
// the letter ("12"), and the done iteration asks for no wake for other
// tasks. Before the hook the loop chose from mail.OpenTaskKeys, whose key
// for the letter is "12": the focus was "12", wakeForOtherTasks found it
// among the open keys and did not wake. A focus of "" would wake the agent
// after every iteration. (The letter itself is not rendered, as before the
// hook: SQLite compares the integer json_extract gives with the text key.)
func TestPrepareWithTheModuleKeepsANonStringTaskKeyInFocus(t *testing.T) {
	t.Parallel()
	f := newHookFixture(t, 1)
	private := taskstest.Open(t)
	svc := tasks.NewService(private.DB, "customer", func() time.Time { return f.now })
	svc.SetReader(private.Reader())
	p := &tasksmodule.Preparer{Goals: tasksmodule.NewGoalStore(private.DB, private.Reader()), Tasks: svc, Log: f.r.cfg.Logger}
	f.r.cfg.PrepareIteration = func(ctx context.Context, req modproto.IterationPrepareRequest) (modproto.IterationPrepareResponse, bool, error) {
		resp, err := p.Prepare(ctx, req)
		return resp, true, err
	}
	var wakes []string
	f.r.cfg.WakeMessages = func(agentName string) { wakes = append(wakes, agentName) }
	f.send(mail.Letter{Body: "about task twelve", Data: map[string]any{"task_key": 12}})

	prompt := f.run()
	if !strings.Contains(prompt, "Iteration mode: `request`.") || !strings.Contains(prompt, "Letters of this iteration are about task `12`.") {
		t.Fatalf("the iteration is not a request iteration about 12:\n%s", prompt)
	}
	if len(wakes) != 0 {
		t.Fatalf("wakes = %v; the letter about the focus asks for no wake for other tasks", wakes)
	}
}
