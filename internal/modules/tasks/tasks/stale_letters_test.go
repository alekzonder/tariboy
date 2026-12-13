package tasks

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/mail"
	"github.com/alekzonder/tariboy/internal/modproto"
	basestore "github.com/alekzonder/tariboy/internal/store"
)

// staleMail sends letters to agent:dev-1 at the given minutes after
// stallStart.
type staleMail struct {
	t   *testing.T
	m   *mail.Mail
	now time.Time
}

func newStaleMail(t *testing.T, svc *Service) *staleMail {
	f := &staleMail{t: t}
	f.m = mail.New(&basestore.Store{DB: svc.db}, func() time.Time { return f.now }, questionDirectory{})
	return f
}

func (f *staleMail) send(minutes int, kind, key string) mail.Letter {
	f.t.Helper()
	return f.sendTo(minutes, "agent:dev-1", kind, key)
}

func (f *staleMail) sendTo(minutes int, to, kind, key string) mail.Letter {
	f.t.Helper()
	f.now = at(minutes)
	out, err := f.m.Send(mail.Letter{From: "system:tasks", To: to, Kind: kind, Subject: kind + " " + key,
		Body: kind, NeedsReply: kind == "task.question" || kind == "task.goal", Data: map[string]any{"task_key": key}})
	if err != nil || len(out) != 1 {
		f.t.Fatalf("send %s: %v, %v", kind, out, err)
	}
	return out[0]
}

func (f *staleMail) open(l mail.Letter) bool {
	f.t.Helper()
	got, _, err := f.m.Show(l.To, l.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	return got.AnsweredAt == "" && got.DeadAt == ""
}

func TestIterationEndClosesTheNoticesAboutItsGoal(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"", "approval"} {
		t.Run("status "+status, func(t *testing.T) {
			svc, _, task := requestFixture(t)
			if status != "" {
				task = enter(t, svc, task.Key, status, "ask")
			}
			f := newStaleMail(t, svc)
			assigned := f.send(1, "task.assigned", task.Key)
			goal := f.send(2, "task.goal", task.Key)
			answered := f.send(3, "task.answered", task.Key)
			question := f.send(3, "task.question", task.Key)
			other := f.send(3, "task.assigned", "DEV-999")
			later := f.send(6, "task.assigned", task.Key)

			recordEnd(t, svc, iterationBetween("dev-1", task.Key, 0, 5))

			for _, l := range []mail.Letter{assigned, goal, answered} {
				if f.open(l) {
					t.Fatalf("%s stays open", l.Kind)
				}
			}
			for _, l := range []mail.Letter{question, other, later} {
				if !f.open(l) {
					t.Fatalf("%s %s was closed", l.Kind, l.Subject)
				}
			}
			if n := countRows(t, svc, `SELECT COUNT(*) FROM task_notification_outbox
				WHERE channel = 'agent:dev-1' AND message_type = 'task.assigned' AND published_at = ''
				AND json_extract(data, '$.task_key') = ?`, task.Key); n != 0 {
				t.Fatalf("unpublished task.assigned rows = %d", n)
			}
		})
	}
}

// A harness_error iteration showed its Goal letter but did no work: the end
// closes only that Goal letter, so it does not block the next Goal delivery,
// keeps the other notices for the next iteration, and counts nothing idle.
func TestRecordIterationEndHarnessErrorClosesGoalOnly(t *testing.T) {
	t.Parallel()
	svc, _, task := requestFixture(t)
	f := newStaleMail(t, svc)
	assigned := f.send(1, "task.assigned", task.Key)
	goal := f.send(2, "task.goal", task.Key)
	answered := f.send(3, "task.answered", task.Key)
	later := f.send(6, "task.goal", task.Key)

	end := iterationBetween("dev-1", task.Key, 0, 5)
	end.IterationID = "it-1"
	end.HarnessError = true
	recordEnd(t, svc, end)

	if f.open(goal) {
		t.Fatal("the Goal letter the iteration showed stays open")
	}
	for _, l := range []mail.Letter{assigned, answered, later} {
		if !f.open(l) {
			t.Fatalf("%s at %s was closed", l.Kind, l.CreatedAt)
		}
	}
	var note string
	if err := svc.db.QueryRow(`SELECT close_note FROM mail WHERE id = ?`, goal.ID).Scan(&note); err != nil || note != "iteration-end:it-1" {
		t.Fatalf("close note = %q, %v", note, err)
	}
	if got := visitCounters(t, svc, task); got[0] != 0 {
		t.Fatalf("counters = %v; a harness error is not an idle iteration", got)
	}
}

func TestCloseStaleTaskLettersClosesNoticesForWorkThatIsNotTheAgents(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		setup func(t *testing.T, svc *Service, task Task)
		stale bool
		// keepsAnswer: the answer goes to an agent that no longer works the task.
		keepsAnswer bool
	}{
		{"a pool status the agent holds", func(*testing.T, *Service, Task) {}, false, false},
		{"a customer status", func(t *testing.T, svc *Service, task Task) { enter(t, svc, task.Key, "approval", "ask") }, true, false},
		{"a script status", func(t *testing.T, svc *Service, task Task) {
			if _, err := svc.db.Exec(`UPDATE tasks SET workflow_owner_kind = 'script' WHERE id = ?`, task.ID); err != nil {
				t.Fatal(err)
			}
		}, true, false},
		{"a paused task", func(t *testing.T, svc *Service, task Task) { pause(t, svc, task.Key, PauseScriptFailures, "") }, true, false},
		{"another assignee", func(t *testing.T, svc *Service, task Task) {
			if _, err := svc.ReassignWorkflow(context.Background(), CustomerActor("customer"), task.Key, "dev-2"); err != nil {
				t.Fatal(err)
			}
		}, true, true},
		{"done", func(t *testing.T, svc *Service, task Task) { forceStatus(t, svc, task, StatusDone) }, true, false},
		{"cancelled", func(t *testing.T, svc *Service, task Task) { forceStatus(t, svc, task, StatusCancelled) }, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, _, task := requestFixture(t)
			f := newStaleMail(t, svc)
			notices := []mail.Letter{f.send(1, "task.assigned", task.Key), f.send(1, "task.goal", task.Key),
				f.send(1, "task.answered", task.Key)}
			question := f.send(1, "task.question", task.Key)
			unknown := f.send(1, "task.assigned", "DEV-999")
			customerAnswer := f.sendTo(1, "agent:boss", "task.answered", task.Key)
			tc.setup(t, svc, task)

			n, err := svc.CloseStaleTaskLetters(context.Background(), "dev-1")
			if err != nil {
				t.Fatal(err)
			}
			want := 0
			for _, l := range notices {
				stale := tc.stale && !(tc.keepsAnswer && l.Kind == "task.answered")
				if stale {
					want++
				}
				if f.open(l) == stale {
					t.Fatalf("%s open = %v; stale %v", l.Kind, f.open(l), stale)
				}
			}
			if n != want {
				t.Fatalf("closed = %d; want %d", n, want)
			}
			if !f.open(question) || !f.open(unknown) {
				t.Fatal("a question or a letter about an unknown task was closed")
			}
			// The customer agent's answer notice stays open whatever the status.
			if !f.open(customerAnswer) {
				t.Fatal("the answer to an agent that does not work the task was closed")
			}
		})
	}
}

func forceStatus(t *testing.T, svc *Service, task Task, status string) {
	t.Helper()
	if _, err := svc.db.Exec(`UPDATE tasks SET status = ? WHERE id = ?`, status, task.ID); err != nil {
		t.Fatal(err)
	}
}

// A letter about the old key of a task is decided by the task the alias
// names.
func TestCloseStaleTaskLettersFollowsAnAlias(t *testing.T) {
	t.Parallel()
	svc, _, task := requestFixture(t)
	if _, err := svc.db.Exec(`INSERT INTO task_key_aliases(old_key, task_id, created_at) VALUES ('OLD-1', ?, '')`, task.ID); err != nil {
		t.Fatal(err)
	}
	f := newStaleMail(t, svc)
	viaAlias := f.send(1, "task.assigned", "OLD-1")
	if n, err := svc.CloseStaleTaskLetters(context.Background(), "dev-1"); err != nil || n != 0 {
		t.Fatalf("closed = %d, %v while the agent holds the task; want 0", n, err)
	}
	if !f.open(viaAlias) {
		t.Fatal("the letter about the agent's own task was closed")
	}
	forceStatus(t, svc, task, StatusDone)
	if n, err := svc.CloseStaleTaskLetters(context.Background(), "dev-1"); err != nil || n != 1 {
		t.Fatalf("closed = %d, %v once the task is done; want 1", n, err)
	}
	var note string
	if err := svc.db.QueryRow(`SELECT close_note FROM mail WHERE id = ?`, viaAlias.ID).Scan(&note); err != nil || note != "task-not-assigned-work" {
		t.Fatalf("close note = %q, %v", note, err)
	}
}

// A task.answered closes only for the assignee: an answer to an agent that
// does not work the task stays open even when the task is not its work.
func TestCloseStaleTaskLettersKeepsAnAnswerForAnotherAssignee(t *testing.T) {
	t.Parallel()
	svc, _, task := requestFixture(t)
	if _, err := svc.ReassignWorkflow(context.Background(), CustomerActor("customer"), task.Key, "dev-2"); err != nil {
		t.Fatal(err)
	}
	f := newStaleMail(t, svc)
	answered := f.send(1, "task.answered", task.Key)
	assigned := f.send(1, "task.assigned", task.Key)
	if n, err := svc.CloseStaleTaskLetters(context.Background(), "dev-1"); err != nil || n != 1 {
		t.Fatalf("closed = %d, %v; want the task.assigned only", n, err)
	}
	if !f.open(answered) || f.open(assigned) {
		t.Fatalf("answered open %v, assigned open %v; want true, false", f.open(answered), f.open(assigned))
	}
}

// With no stale letter, no close call is made; a core that cannot be reached
// is an error the loop logs.
func TestCloseStaleTaskLettersCallsNothingWithoutStaleLetters(t *testing.T) {
	t.Parallel()
	svc, _, task := requestFixture(t)
	room := withMailRoom(svc)
	f := newStaleMail(t, svc)
	f.send(1, "task.assigned", task.Key)
	if n, err := svc.CloseStaleTaskLetters(context.Background(), "dev-1"); err != nil || n != 0 || room.closes != 0 {
		t.Fatalf("closed = %d, %v, close calls %d; want 0, nil, 0", n, err, room.closes)
	}
	svc.SetMailroom(nil)
	if _, err := svc.CloseStaleTaskLetters(context.Background(), "dev-1"); !MailUnreachable(err) {
		t.Fatalf("err = %v; want an unreachable core", err)
	}
}

// When the direct close at the end of an iteration fails, the same close is
// kept as an intent, the error is returned, and the next flush closes the
// letters.
func TestIterationEndCloseFallsBackToAnIntent(t *testing.T) {
	t.Parallel()
	svc, _, task := requestFixture(t)
	room := withMailRoom(svc)
	f := newStaleMail(t, svc)
	assigned := f.send(1, "task.assigned", task.Key)
	goal := f.send(2, "task.goal", task.Key)
	later := f.send(6, "task.goal", task.Key)
	room.fail = true
	before := visitCounters(t, svc, task)[0]
	end := iterationBetween("dev-1", task.Key, 0, 5)
	end.IterationID = "it-1"
	if err := svc.RecordIterationEnd(context.Background(), end); err == nil {
		t.Fatal("RecordIterationEnd hid the failed close")
	}
	// The failed close does not stop the stall accounting: the idle
	// iteration still counts.
	if got := visitCounters(t, svc, task)[0]; got != before+1 {
		t.Fatalf("idle iterations after a failed close = %d; want %d", got, before+1)
	}
	if !f.open(goal) || !f.open(assigned) {
		t.Fatal("a letter was closed by a failed call")
	}
	if n := countRows(t, svc, `SELECT COUNT(*) FROM task_mail_close_outbox`); n != 1 {
		t.Fatalf("intents = %d; want 1", n)
	}
	room.fail = false
	if n := flushCloses(t, svc); n != 1 {
		t.Fatalf("flush ran %d; want 1", n)
	}
	for _, l := range []mail.Letter{assigned, goal} {
		var note string
		if err := svc.db.QueryRow(`SELECT close_note FROM mail WHERE id = ?`, l.ID).Scan(&note); err != nil || note != "iteration-end:it-1" {
			t.Fatalf("%s close note = %q, %v", l.Kind, note, err)
		}
	}
	if !f.open(later) {
		t.Fatal("a Goal letter created after the iteration was closed")
	}
}

// lettersRoom answers Letters with letters and records the close calls.
type lettersRoom struct {
	mu      sync.Mutex
	letters func(call int, q modproto.MailLettersQuery) ([]modproto.Letter, error)
	reads   int
	closes  []modproto.MailCloseRequest
}

func (r *lettersRoom) SendMail(context.Context, modproto.MailSendRequest) (modproto.MailSendResponse, error) {
	return modproto.MailSendResponse{}, fmt.Errorf("no send")
}

func (r *lettersRoom) CloseMail(_ context.Context, req modproto.MailCloseRequest) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closes = append(r.closes, req)
	return len(req.IDs), nil
}

func (r *lettersRoom) SetMailAddresses(context.Context, []string) error { return nil }

func (r *lettersRoom) AddMailAddress(context.Context, string) error { return nil }

func (r *lettersRoom) MailPosition(context.Context) (int64, error) { return 0, nil }

func (r *lettersRoom) Letters(_ context.Context, q modproto.MailLettersQuery) ([]modproto.Letter, error) {
	r.mu.Lock()
	r.reads++
	call := r.reads
	r.mu.Unlock()
	return r.letters(call, q)
}

func (r *lettersRoom) readCalls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.reads
}

// Only an unreachable core before the first successful read gets retries,
// for up to mailStartWait. A refusal always returns immediately.
func TestCloseStaleTaskLettersWaitsForTheCoreOnlyAtStart(t *testing.T) {
	t.Parallel()
	svc, _, _ := requestFixture(t)
	svc.mailStartWait = 2 * time.Second
	down := 3
	room := &lettersRoom{letters: func(call int, _ modproto.MailLettersQuery) ([]modproto.Letter, error) {
		if call <= down {
			return nil, errNoMailroom
		}
		return nil, nil
	}}
	svc.SetMailroom(room)
	if _, err := svc.CloseStaleTaskLetters(context.Background(), "dev-1"); err != nil {
		t.Fatalf("a core that starts listening within the wait: %v", err)
	}
	if got := room.readCalls(); got != down+1 {
		t.Fatalf("reads = %d; want %d", got, down+1)
	}
	// It has answered once: an unreachable core now fails the first read.
	down = 1 << 30
	before := room.readCalls()
	if _, err := svc.CloseStaleTaskLetters(context.Background(), "dev-1"); !MailUnreachable(err) {
		t.Fatalf("err = %v; want unreachable", err)
	}
	if got := room.readCalls() - before; got != 1 {
		t.Fatalf("reads after the core answered once = %d; want 1", got)
	}

	// A core that never answers is waited for at most mailStartWait.
	fresh, _, _ := requestFixture(t)
	fresh.mailStartWait = 300 * time.Millisecond
	never := &lettersRoom{letters: func(int, modproto.MailLettersQuery) ([]modproto.Letter, error) { return nil, errNoMailroom }}
	fresh.SetMailroom(never)
	if _, err := fresh.CloseStaleTaskLetters(context.Background(), "dev-1"); !MailUnreachable(err) {
		t.Fatalf("err = %v; want unreachable after the wait", err)
	}
	if got := never.readCalls(); got < 2 || got > 4 {
		t.Fatalf("reads within a 300ms wait = %d; want 2 to 4", got)
	}
	// A refusal of the core is no reason to wait.
	refused, _, _ := requestFixture(t)
	refusing := &lettersRoom{letters: func(int, modproto.MailLettersQuery) ([]modproto.Letter, error) { return nil, answerError("no") }}
	refused.SetMailroom(refusing)
	if _, err := refused.CloseStaleTaskLetters(context.Background(), "dev-1"); err == nil || MailUnreachable(err) {
		t.Fatalf("err = %v; want the refusal", err)
	}
	if got := refusing.readCalls(); got != 1 {
		t.Fatalf("reads of a refusing core = %d; want 1", got)
	}
}

// A full oldest page is followed by the newest page: a stale notice among
// the newest is closed although more than one page of notices is open.
func TestCloseStaleTaskLettersReadsTheNewestPageToo(t *testing.T) {
	t.Parallel()
	svc, actor, task := requestFixture(t)
	elsewhere, err := svc.CreateTask(context.Background(), actor, CreateTaskInput{Queue: "TASK", Title: "other", Assignee: "agent:dev-2"})
	if err != nil {
		t.Fatal(err)
	}
	notice := func(id, key string) modproto.Letter {
		return modproto.Letter{ID: id, To: "agent:dev-1", Kind: "task.goal", Data: map[string]any{"task_key": key}}
	}
	var queries []modproto.MailLettersQuery
	room := &lettersRoom{letters: func(_ int, q modproto.MailLettersQuery) ([]modproto.Letter, error) {
		queries = append(queries, q)
		if !q.Newest {
			page := make([]modproto.Letter, 0, staleLettersLimit)
			for i := range staleLettersLimit {
				page = append(page, notice(fmt.Sprintf("old-%d", i), task.Key))
			}
			return page, nil
		}
		return []modproto.Letter{notice("old-499", task.Key), notice("new-1", elsewhere.Key)}, nil
	}}
	svc.SetMailroom(room)
	n, err := svc.CloseStaleTaskLetters(context.Background(), "dev-1")
	if err != nil || n != 1 {
		t.Fatalf("closed = %d, %v; want 1", n, err)
	}
	if len(queries) != 2 || queries[0].Newest || !queries[1].Newest || queries[1].Limit != staleLettersLimit {
		t.Fatalf("queries = %+v; want the oldest page, then the newest", queries)
	}
	if len(room.closes) != 1 || !reflect.DeepEqual(room.closes[0].IDs, []string{"new-1"}) {
		t.Fatalf("closes = %+v; want new-1", room.closes)
	}
}

// candidatesOf is what a caller of CloseStaleAmong passes for letters it
// already has: the id, the kind and the task key of each.
func candidatesOf(letters ...mail.Letter) []StaleCandidate {
	out := make([]StaleCandidate, 0, len(letters))
	for _, l := range letters {
		key, _ := l.Data["task_key"].(string)
		out = append(out, StaleCandidate{ID: l.ID, Kind: l.Kind, TaskKey: key})
	}
	return out
}

// closeNote is the close note of letter id.
func closeNote(t *testing.T, svc *Service, id string) string {
	t.Helper()
	var note string
	if err := svc.db.QueryRow(`SELECT close_note FROM mail WHERE id = ?`, id).Scan(&note); err != nil {
		t.Fatal(err)
	}
	return note
}

// CloseStaleAmong applies the rule of CloseStaleTaskLetters to the letters it
// is given: the cases of
// TestCloseStaleTaskLettersClosesNoticesForWorkThatIsNotTheAgents.
func TestCloseStaleAmongClosesNoticesForWorkThatIsNotTheAgents(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		setup       func(t *testing.T, svc *Service, task Task)
		stale       bool
		keepsAnswer bool
	}{
		{"a pool status the agent holds", func(*testing.T, *Service, Task) {}, false, false},
		{"a customer status", func(t *testing.T, svc *Service, task Task) { enter(t, svc, task.Key, "approval", "ask") }, true, false},
		{"a script status", func(t *testing.T, svc *Service, task Task) {
			if _, err := svc.db.Exec(`UPDATE tasks SET workflow_owner_kind = 'script' WHERE id = ?`, task.ID); err != nil {
				t.Fatal(err)
			}
		}, true, false},
		{"a paused task", func(t *testing.T, svc *Service, task Task) { pause(t, svc, task.Key, PauseScriptFailures, "") }, true, false},
		{"another assignee", func(t *testing.T, svc *Service, task Task) {
			if _, err := svc.ReassignWorkflow(context.Background(), CustomerActor("customer"), task.Key, "dev-2"); err != nil {
				t.Fatal(err)
			}
		}, true, true},
		{"done", func(t *testing.T, svc *Service, task Task) { forceStatus(t, svc, task, StatusDone) }, true, false},
		{"cancelled", func(t *testing.T, svc *Service, task Task) { forceStatus(t, svc, task, StatusCancelled) }, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc, _, task := requestFixture(t)
			f := newStaleMail(t, svc)
			notices := []mail.Letter{f.send(1, "task.assigned", task.Key), f.send(1, "task.goal", task.Key),
				f.send(1, "task.answered", task.Key)}
			question := f.send(1, "task.question", task.Key)
			unknown := f.send(1, "task.assigned", "DEV-999")
			tc.setup(t, svc, task)

			letters := append(slices.Clone(notices), question, unknown)
			ids, err := svc.CloseStaleAmong(context.Background(), "dev-1", candidatesOf(letters...))
			if err != nil {
				t.Fatal(err)
			}
			var want []string
			for _, l := range notices {
				if tc.stale && !(tc.keepsAnswer && l.Kind == "task.answered") {
					want = append(want, l.ID)
				}
			}
			slices.Sort(ids)
			slices.Sort(want)
			if !slices.Equal(ids, want) {
				t.Fatalf("closed = %v; want %v", ids, want)
			}
			for _, l := range notices {
				if closed := slices.Contains(want, l.ID); f.open(l) == closed {
					t.Fatalf("%s open = %v; closed %v", l.Kind, f.open(l), closed)
				}
			}
			for _, id := range want {
				if note := closeNote(t, svc, id); note != "task-not-assigned-work" {
					t.Fatalf("close note of %s = %q", id, note)
				}
			}
			if !f.open(question) || !f.open(unknown) {
				t.Fatal("a question or a letter about an unknown task was closed")
			}
		})
	}
}

// A letter about the old key of a task is decided by the task the alias
// names; an answer to an agent that does not work the task stays open.
func TestCloseStaleAmongFollowsAnAliasAndKeepsAnAnswerForAnotherAssignee(t *testing.T) {
	t.Parallel()
	svc, _, task := requestFixture(t)
	if _, err := svc.db.Exec(`INSERT INTO task_key_aliases(old_key, task_id, created_at) VALUES ('OLD-1', ?, '')`, task.ID); err != nil {
		t.Fatal(err)
	}
	f := newStaleMail(t, svc)
	viaAlias := f.send(1, "task.assigned", "OLD-1")
	if ids, err := svc.CloseStaleAmong(context.Background(), "dev-1", candidatesOf(viaAlias)); err != nil || len(ids) != 0 {
		t.Fatalf("closed = %v, %v while the agent holds the task; want none", ids, err)
	}
	if _, err := svc.ReassignWorkflow(context.Background(), CustomerActor("customer"), task.Key, "dev-2"); err != nil {
		t.Fatal(err)
	}
	answered := f.send(1, "task.answered", task.Key)
	ids, err := svc.CloseStaleAmong(context.Background(), "dev-1", candidatesOf(viaAlias, answered))
	if err != nil || !slices.Equal(ids, []string{viaAlias.ID}) {
		t.Fatalf("closed = %v, %v; want only %s", ids, err, viaAlias.ID)
	}
	if !f.open(answered) || f.open(viaAlias) {
		t.Fatalf("answered open %v, alias open %v; want true, false", f.open(answered), f.open(viaAlias))
	}
	if note := closeNote(t, svc, viaAlias.ID); note != "task-not-assigned-work" {
		t.Fatalf("close note = %q", note)
	}
}

// A letter of a kind outside the stale notices is never closed, whatever its
// task; without a stale letter no close call is made.
func TestCloseStaleAmongKeepsOtherKindsAndCallsNothingWithoutStaleLetters(t *testing.T) {
	t.Parallel()
	svc, _, task := requestFixture(t)
	room := withMailRoom(svc)
	f := newStaleMail(t, svc)
	others := []mail.Letter{f.send(1, "task.question", task.Key), f.send(1, "task.triage", task.Key)}
	forceStatus(t, svc, task, StatusDone)
	candidates := append(candidatesOf(others...), StaleCandidate{ID: "plain", Kind: "", TaskKey: task.Key})
	ids, err := svc.CloseStaleAmong(context.Background(), "dev-1", candidates)
	if err != nil || len(ids) != 0 || room.closes != 0 {
		t.Fatalf("closed = %v, %v, close calls %d; want none", ids, err, room.closes)
	}
	for _, l := range others {
		if !f.open(l) {
			t.Fatalf("a %q letter was closed", l.Kind)
		}
	}
}

// A close that fails returns no ids and the error: a refusal of the core is
// not an unreachable core, a core that does not listen is.
func TestCloseStaleAmongReturnsNoIDsWhenTheCloseFails(t *testing.T) {
	t.Parallel()
	svc, _, task := requestFixture(t)
	room := withMailRoom(svc)
	f := newStaleMail(t, svc)
	notice := f.send(1, "task.assigned", task.Key)
	forceStatus(t, svc, task, StatusDone)

	room.fail = true
	ids, err := svc.CloseStaleAmong(context.Background(), "dev-1", candidatesOf(notice))
	if err == nil || ids != nil || MailUnreachable(err) {
		t.Fatalf("closed = %v, %v; want no ids and a refusal", ids, err)
	}
	svc.SetMailroom(nil)
	ids, err = svc.CloseStaleAmong(context.Background(), "dev-1", candidatesOf(notice))
	if ids != nil || !MailUnreachable(err) {
		t.Fatalf("closed = %v, %v; want no ids and an unreachable core", ids, err)
	}
	if !f.open(notice) {
		t.Fatal("the notice was closed")
	}
}

// heldRoom is a mailRoom whose close fails the test when it arrives while the
// service holds the single write connection: the handler of the module API
// would need the same connection (the probe of sumLedger).
type heldRoom struct {
	*mailRoom
	t  testing.TB
	db *sql.DB
}

func (r heldRoom) CloseMail(ctx context.Context, req modproto.MailCloseRequest) (int, error) {
	probe, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	var one int
	if err := r.db.QueryRowContext(probe, `SELECT 1`).Scan(&one); err != nil {
		r.t.Errorf("CloseMail was called while the database was held: %v", err)
		return 0, err
	}
	return r.mailRoom.CloseMail(ctx, req)
}

func TestCloseStaleAmongHoldsNoConnectionDuringTheCall(t *testing.T) {
	t.Parallel()
	svc, _, task := requestFixture(t)
	svc.SetMailroom(heldRoom{mailRoom: newMailRoom(&basestore.Store{DB: svc.db}, svc.clock), t: t, db: svc.db})
	f := newStaleMail(t, svc)
	notice := f.send(1, "task.goal", task.Key)
	forceStatus(t, svc, task, StatusDone)
	ids, err := svc.CloseStaleAmong(context.Background(), "dev-1", candidatesOf(notice))
	if err != nil || !slices.Equal(ids, []string{notice.ID}) {
		t.Fatalf("closed = %v, %v; want %s", ids, err, notice.ID)
	}
}

func TestIterationCloseOnlyIDsAreEager(t *testing.T) {
	t.Parallel()
	svc, _, task := requestFixture(t)
	room := &lettersRoom{}
	svc.SetMailroom(room)
	req, err := IterationClose(iterationEnd("dev-1", task.Key))
	if err != nil {
		t.Fatal(err)
	}
	tx, err := svc.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	id, err := insertMailCloseTx(t.Context(), tx, req, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	runMailClosesNow(t.Context(), svc.db, room, svc.logger(), []int64{id})
	if len(room.closes) != 0 {
		t.Fatalf("eager close: %+v", room.closes)
	}
	ran, err := svc.FlushMailCloses(t.Context())
	if err != nil || ran != 1 || !reflect.DeepEqual(room.closes, []modproto.MailCloseRequest{req}) {
		t.Fatalf("worker ran %d closes: %+v, %v; want %+v", ran, room.closes, err, req)
	}
}

func TestIterationCloseRequiresSequenceAndKnownRecipientToSuppress(t *testing.T) {
	t.Parallel()
	svc, _, task := requestFixture(t)
	room := &lettersRoom{} // CloseMail confirms zero matches
	svc.SetMailroom(room)
	end := iterationEnd("dev-1", task.Key)
	pending := func() int {
		return countRows(t, svc, `SELECT COUNT(*) FROM task_notification_outbox WHERE channel='agent:dev-1'
			AND message_type='task.assigned' AND published_at='' AND json_extract(data,'$.task_key')=?`, task.Key)
	}
	if pending() == 0 {
		t.Fatal("missing unpublished notice")
	}
	for _, incomplete := range []IterationEnd{
		{Agent: end.Agent, GoalTaskKey: task.Key},
		{Agent: end.Agent, FinishedAt: end.FinishedAt},
		{GoalTaskKey: task.Key, FinishedAt: end.FinishedAt},
	} {
		if req, err := IterationClose(incomplete); err != nil || !reflect.DeepEqual(req, modproto.MailCloseRequest{}) {
			t.Fatalf("incomplete end: %+v, %v", req, err)
		}
	}
	for _, seq := range []int64{-1, 0} {
		end.SourceSeq = seq
		if err := svc.RecordIterationEnd(t.Context(), end); err == nil || len(room.closes) != 0 {
			t.Fatalf("unsequenced close: %v, %v", room.closes, err)
		}
	}
	end.SourceSeq = 5
	for _, view := range []*modproto.AgentView{nil, {Name: "other"}, {Name: end.Agent, EventAfter: 5}, {Name: end.Agent, EventAfter: 6}} {
		end.Recipient = view
		recordEnd(t, svc, end)
		if pending() == 0 {
			t.Fatalf("suppressed with recipient %+v", view)
		}
	}
	end.Recipient = &modproto.AgentView{Name: end.Agent, EventAfter: 4}
	recordEnd(t, svc, end)
	if pending() != 0 || len(room.closes) != 5 || visitCounters(t, svc, task)[0] != 1 {
		t.Fatalf("pending=%d, closes=%d, idle=%d", pending(), len(room.closes), visitCounters(t, svc, task)[0])
	}
	for _, req := range room.closes {
		if req.IfRecipient == nil || req.IfRecipient.SourceSeq != 5 {
			t.Fatalf("missing source sequence: %+v", req)
		}
	}
}
