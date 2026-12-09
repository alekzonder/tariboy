package loop

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/agentapi"
	"github.com/alekzonder/tariboy/internal/mail"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/store/storetest"
)

// taskLetterRunner is a proxy-test runner with a mailbox, a fake
// iteration.prepare that answers answer, and the hooks of the iteration task:
// the Goal reads and the message wakes.
type taskLetterRunner struct {
	r     *ShimRunner
	mail  *mail.Mail
	proxy *fakeBinder
	goals []string
	wakes []string
	logs  *bytes.Buffer
}

func newTaskLetterRunner(t *testing.T, answer modproto.IterationPrepareResponse) (*taskLetterRunner, func() string) {
	t.Helper()
	f := &taskLetterRunner{proxy: &fakeBinder{base: "http://127.0.0.1:5555"}, logs: &bytes.Buffer{}}
	r, ag, l, as := newRunnerForProxyTest(t, f.proxy)
	// A done iteration closes the notices it showed.
	if err := as.SetIterationDone("alice-1", true); err != nil {
		t.Fatal(err)
	}
	f.r, f.mail = r, newTestMail(storetest.Open(t), ag.Name)
	r.cfg.Mail = f.mail
	r.cfg.Logger = slog.New(slog.NewTextHandler(f.logs, nil))
	r.cfg.PrepareIteration = func(context.Context, modproto.IterationPrepareRequest) (modproto.IterationPrepareResponse, bool, error) {
		return answer, true, nil
	}
	r.cfg.GoalRead = func(_, _, key string, _ time.Time) { f.goals = append(f.goals, key) }
	r.cfg.WakeMessages = func(agent string) { f.wakes = append(f.wakes, agent) }
	run := func() string {
		t.Helper()
		if _, err := r.Run(context.Background(), ag, "message", "alice-1", ""); err != nil {
			t.Fatal(err)
		}
		body, err := os.ReadFile(l.PromptPath("alice-1"))
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	return f, run
}

func (f *taskLetterRunner) send(t *testing.T, l mail.Letter) mail.Letter {
	t.Helper()
	l.From, l.To = "user:customer", "agent:alice"
	out, err := f.mail.Send(l)
	if err != nil {
		t.Fatal(err)
	}
	return out[0]
}

func (f *taskLetterRunner) letter(t *testing.T, id string) mail.Letter {
	t.Helper()
	letters, err := inboxOf(f.mail, "alice")
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range letters {
		if l.ID == id {
			return l
		}
	}
	return mail.Letter{ID: id}
}

// focusOn is the answer of a focus on key in mode with its letters only and
// the lease labels task/epic.
func focusOn(key, mode, task, epic string) modproto.IterationPrepareResponse {
	return modproto.IterationPrepareResponse{
		Focus: modproto.IterationFocus{Key: key, Mode: mode}, LettersByFocus: true,
		Labels: modproto.IterationLabels{TaskID: task, EpicID: epic},
	}
}

// TestRunServesOnlyTheGoalLettersAndWakesForTheRest: the focus DEV-5das has
// a letter, and a task.assigned letter about DEV-nvvs is in the inbox too.
// The iteration shows only the focus letter and spends on DEV-5das; the
// DEV-nvvs letter stays untouched, and a message wake runs it next.
func TestRunServesOnlyTheGoalLettersAndWakesForTheRest(t *testing.T) {
	t.Parallel()
	f, run := newTaskLetterRunner(t, focusOn("DEV-5das", "flexible", "DEV-5das", "DEV-5das"))
	f.send(t, mail.Letter{Kind: "task.goal", Body: "work the goal", Data: map[string]any{"task_key": "DEV-5das"}})
	other := f.send(t, mail.Letter{Kind: "task.assigned", Body: "another task", Data: map[string]any{"task_key": "DEV-nvvs"}})

	prompt := run()
	if !strings.Contains(prompt, "work the goal") || strings.Contains(prompt, "another task") {
		t.Fatalf("prompt letters:\n%s", prompt)
	}
	if got := f.letter(t, other.ID); !got.Open() || got.Attempts != 0 {
		t.Fatalf("the letter of another task was touched: %+v", got)
	}
	if len(f.proxy.updates) != 1 || f.proxy.updates[0].task != "DEV-5das" {
		t.Fatalf("proxy attribution = %+v; want DEV-5das", f.proxy.updates)
	}
	if strings.Join(f.goals, ",") != "DEV-5das" {
		t.Fatalf("goal reads = %v; want DEV-5das", f.goals)
	}
	if strings.Join(f.wakes, ",") != "alice" {
		t.Fatalf("wakes = %v; want one for alice", f.wakes)
	}
}

// TestRunWritesThePromptHintOfALetterKind: the runner writes the hint its
// PromptHint gives under a letter, and none without the function.
func TestRunWritesThePromptHintOfALetterKind(t *testing.T) {
	t.Parallel()
	const hint = "\n  answer: ttasks comment DEV-9 \"<answer>\"\n  which db?"
	for _, withHint := range []bool{true, false} {
		f, run := newTaskLetterRunner(t, modproto.IterationPrepareResponse{Focus: modproto.IterationFocus{Mode: modproto.ModeRequest}})
		if withHint {
			f.r.cfg.PromptHint = taskPromptHint(t)
		}
		f.send(t, mail.Letter{Kind: "task.question", Body: "which db?", NeedsReply: true, Data: map[string]any{"task_key": "DEV-9"}})
		prompt := run()
		if got := strings.Contains(prompt, hint); got != withHint {
			t.Fatalf("with hint %v: prompt has the hint %v:\n%s", withHint, got, prompt)
		}
	}
}

// TestRunKeepsTheFocusFirstWhileItsRequestIsOpen: a request iteration about
// DEV-p6z4, whose task.question stays open after the iteration (requests
// close only by a reply). Its task would come first again, so no wake
// follows for the letter of another task, which stays untouched.
func TestRunKeepsTheFocusFirstWhileItsRequestIsOpen(t *testing.T) {
	t.Parallel()
	f, run := newTaskLetterRunner(t, focusOn("DEV-p6z4", modproto.ModeRequest, "DEV-p6z4", "DEV-root"))
	f.send(t, mail.Letter{Kind: "task.question", Body: "answer me", NeedsReply: true, Data: map[string]any{"task_key": "DEV-p6z4"}})
	other := f.send(t, mail.Letter{Kind: "task.assigned", Body: "another task", Data: map[string]any{"task_key": "DEV-2"}})

	prompt := run()
	if !strings.Contains(prompt, "answer me") || strings.Contains(prompt, "another task") {
		t.Fatalf("prompt letters:\n%s", prompt)
	}
	if len(f.proxy.updates) != 1 || f.proxy.updates[0].task != "DEV-p6z4" || f.proxy.updates[0].epic != "DEV-root" {
		t.Fatalf("proxy attribution = %+v; want DEV-p6z4/DEV-root", f.proxy.updates)
	}
	if strings.Join(f.goals, ",") != "DEV-p6z4" {
		t.Fatalf("goal reads = %v; want DEV-p6z4", f.goals)
	}
	if got := f.letter(t, other.ID); got.Attempts != 0 {
		t.Fatalf("the letter of another task was touched: %+v", got)
	}
	if len(f.wakes) != 0 {
		t.Fatalf("wakes = %v; the open request keeps its task first", f.wakes)
	}
}

// TestToolsInstantHoldsALetterOfAnotherTask: the instant take of an iteration
// that works DEV-1 delivers the DEV-1 letter and holds the DEV-2 letter.
func TestToolsInstantHoldsALetterOfAnotherTask(t *testing.T) {
	m, as := instantManager(t)
	mb := mail.New(storetest.Open(t), nil, agentStoreDirectory{as: as})
	mb.SetInstantRuntime(m)
	m.cfg.Mail = mb
	m.noteIterationGoal("run", "run-1", "DEV-1", time.Now())
	own, err := mb.Send(mail.Letter{From: "user:customer", To: "agent:run", Body: "own", Instant: true, Data: map[string]any{"task_key": "DEV-1"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mb.Send(mail.Letter{From: "user:customer", To: "agent:run", Body: "other", Instant: true, Data: map[string]any{"task_key": "DEV-2"}}); err != nil {
		t.Fatal(err)
	}
	f := toolsFacade{agent: "run", cfg: &m.cfg, iterations: fixedIteration("run-1"), goals: m}
	var d agentapi.Deps
	f.mailDeps(&d)
	res, err := d.MailAction("instant", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.(mail.MailInstantResult); len(got.IDs) != 1 || got.IDs[0] != own[0].ID {
		t.Fatalf("take = %+v; want only the DEV-1 letter", got)
	}
}

// unreachableErr is an error of a core that is not listening, as the module
// SDK reports it.
type unreachableErr struct{}

func (unreachableErr) Error() string         { return "core unreachable" }
func (unreachableErr) CoreUnreachable() bool { return true }
