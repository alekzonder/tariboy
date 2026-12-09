package tasks

import (
	"context"
	"testing"

	"github.com/alekzonder/tariboy/internal/mail"
	basestore "github.com/alekzonder/tariboy/internal/store"
)

// enqueueQuestion queues the question notification of asker's mention of
// principal on task, as the service does for a comment that mentions it.
func enqueueQuestion(t *testing.T, svc *Service, task Task, asker, principal, now string) {
	t.Helper()
	ctx := context.Background()
	tx, err := svc.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	seq, err := appendEventTx(ctx, tx, task, "task.comment_added", Actor{Principal: asker}, map[string]any{}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := enqueueNotificationTx(ctx, tx, seq, principal, asker, "task.question", task, "?", now); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// closeQuestions runs closeQuestionLettersTx in a transaction of its own.
func closeQuestions(t *testing.T, svc *Service, task Task, recipient string, askers []string, note string) {
	t.Helper()
	ctx := context.Background()
	tx, err := svc.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := closeQuestionLettersTx(ctx, tx, task, recipient, askers, note, svc.now()); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func intentRequests(t *testing.T, svc *Service) []string {
	t.Helper()
	rows, err := svc.db.Query(`SELECT request FROM task_mail_close_outbox ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var r string
		if err := rows.Scan(&r); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

// questionTask is a task DEV-… of a service whose mail goes to m.
func questionTask(t *testing.T) (*Service, *mail.Mail, Task) {
	t.Helper()
	svc := newTestService(t)
	m := mail.New(&basestore.Store{DB: svc.db}, svc.clock, questionDirectory{})
	svc.SetMailroom(&mailRoom{m: m})
	ctx := context.Background()
	customer := CustomerActor("customer")
	if _, err := svc.CreateQueue(ctx, customer, CreateQueueInput{Prefix: "DEV", Name: "Development"}); err != nil {
		t.Fatal(err)
	}
	task, err := svc.CreateTask(ctx, customer, CreateTaskInput{Queue: "DEV", Title: "ask", Assignee: "requester"})
	if err != nil {
		t.Fatal(err)
	}
	return svc, m, task
}

// Without askers, or with askers that have no question about the task, no
// intent is written: an empty author list in a mail/close request would
// match every author.
func TestCloseQuestionLettersWithoutQuestionsWritesNoIntent(t *testing.T) {
	t.Parallel()
	svc, m, task := questionTask(t)
	enqueueQuestion(t, svc, task, "agent:requester", "user:customer", svc.now())
	deliverQuestions(t, svc.db, m, task.Key, "")
	for _, askers := range [][]string{nil, {}, {""}, {"agent:other"}} {
		closeQuestions(t, svc, task, "user:customer", askers, "task-comment:1")
		if got := intentRequests(t, svc); len(got) != 0 {
			t.Fatalf("askers %q wrote intents %v; want none", askers, got)
		}
	}
	closeQuestions(t, svc, Task{Key: "DEV-NONE"}, "user:customer", []string{"agent:requester"}, "task-comment:1")
	if got := intentRequests(t, svc); len(got) != 0 {
		t.Fatalf("a task without questions wrote intents %v; want none", got)
	}
}

// The intents name letters exactly: the delivered question by its letter id,
// the question not sent yet by its notification id, which the letter a pass
// may still send carries in its data.
func TestCloseQuestionLettersNamesTheLetters(t *testing.T) {
	t.Parallel()
	svc, m, task := questionTask(t)
	enqueueQuestion(t, svc, task, "agent:requester", "user:customer", svc.now())
	delivered := deliverQuestions(t, svc.db, m, task.Key, "")
	enqueueQuestion(t, svc, task, "agent:requester", "user:customer", svc.now())
	var pending string
	if err := svc.db.QueryRow(`SELECT notification_id FROM task_notification_outbox WHERE published_at = ''
		AND message_type = 'task.question'`).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	closeQuestions(t, svc, task, "user:customer", []string{"agent:requester"}, "task-comment:7")
	want := []string{
		`{"ids":["` + delivered[0].ID + `"],"kinds":["task.question"],"to":"user:customer","note":"task-comment:7"}`,
		`{"kinds":["task.question"],"to":"user:customer","data":{"notification_id":"` + pending + `","task_key":"` + task.Key + `"},"note":"task-comment:7"}`,
	}
	if got := intentRequests(t, svc); len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("intents =\n%v\nwant\n%v", got, want)
	}
	var lastError string
	if err := svc.db.QueryRow(`SELECT last_error FROM task_notification_outbox WHERE notification_id = ?`, pending).
		Scan(&lastError); err != nil || lastError != "answered before delivery" {
		t.Fatalf("pending row last_error = %q, %v", lastError, err)
	}
	if n := flushCloses(t, svc); n != 2 {
		t.Fatalf("flush ran %d; want 2", n)
	}
	if got, _, _ := m.Show("user:customer", delivered[0].ID); got.Open() || got.CloseNote != "task-comment:7" {
		t.Fatalf("delivered question = %+v", got)
	}
}

// A published row keeps the channel it was sent to after a customer login
// rename, while the letter's recipient follows the rename: the row is not
// filtered by channel, and the core closes the letter only when its recipient
// is the one the close names.
func TestCloseQuestionLettersAfterARename(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		recipient string
		closed    bool
	}{
		"the letter's recipient": {"user:customer", true},
		"another recipient":      {"user:someone", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, m, task := questionTask(t)
			enqueueQuestion(t, svc, task, "agent:requester", "user:customer", svc.now())
			letter := deliverQuestions(t, svc.db, m, task.Key, "")[0]
			if _, err := svc.db.Exec(`UPDATE task_notification_outbox SET channel = 'user:old-login'`); err != nil {
				t.Fatal(err)
			}
			closeQuestions(t, svc, task, c.recipient, []string{"agent:requester"}, "task-comment:3")
			flushCloses(t, svc)
			got, _, err := m.Show("user:customer", letter.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Open() == c.closed {
				t.Fatalf("letter open = %v closing for %s; want closed %v", got.Open(), c.recipient, c.closed)
			}
		})
	}
}
