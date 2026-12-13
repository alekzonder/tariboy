package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
)

// assignedLetter is one task.assigned letter as the mail table stores it,
// with the outbox row that sent it.
type assignedLetter struct {
	id, sender, key, outboxID string
}

// assignedLetters reads the task.assigned letters to agent:worker joined with
// the outbox rows whose published_message names them.
func assignedLetters(t *testing.T, base string) []assignedLetter {
	t.Helper()
	st, err := store.Open(paths.New(base).DB())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rows, err := st.DB.Query(`SELECT m.id, m.sender, COALESCE(m.idempotency_key, '')
		FROM mail m
		WHERE m.kind = 'task.assigned' AND m.recipient = 'agent:worker' ORDER BY m.seq`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []assignedLetter
	for rows.Next() {
		var l assignedLetter
		if err := rows.Scan(&l.id, &l.sender, &l.key); err != nil {
			t.Fatal(err)
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	private := openTasksDB(t, base)
	defer private.Close()
	for i, l := range out {
		if err := private.QueryRow("SELECT COALESCE(MAX(notification_id),'') FROM task_notification_outbox WHERE published_message=?", l.id).Scan(&out[i].outboxID); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// TestTaskNotificationSentThroughTheModuleAPI: the publisher of the supervised
// tasks module sends a notification through the module API as the customer
// who caused it, under the outbox id. A notification waiting in the outbox
// when the daemon starts arrives promptly on the first pass.
func TestTaskNotificationSentThroughTheModuleAPI(t *testing.T) {
	t.Parallel()
	base := newModuleBase(t)
	d := startTasksDaemon(t, base, Options{})
	d.createAgent(t, "worker", "context")
	if _, err := d.cl.Call("POST", "/api/task-queues", map[string]any{"prefix": "TN", "name": "Notify"}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.cl.Call("POST", "/api/tasks", map[string]any{"queue": "TN", "title": "first", "assignee": "worker"}); err != nil {
		t.Fatal(err)
	}
	// The letter is written before the publisher records it on the outbox
	// row: wait for both.
	waitAssigned := func(n int) []assignedLetter {
		t.Helper()
		var letters []assignedLetter
		if !testutil.WaitFor(10*time.Second, func() bool {
			letters = assignedLetters(t, d.base)
			recorded := 0
			for _, l := range letters {
				if l.outboxID != "" {
					recorded++
				}
			}
			return recorded >= n
		}) {
			t.Fatalf("task.assigned letters = %+v, want %d", letters, n)
		}
		return letters
	}
	waitAssigned(1)
	d.stop()

	// A notification enqueued while the daemon is down.
	st, err := store.Open(d.p.DB())
	if err != nil {
		t.Fatal(err)
	}
	svc := tasks.NewService(openTasksDB(t, base), tasks.DefaultCustomerLogin, time.Now)
	svc.SetAgentSource(storetest.AgentSource(st.Reader()))
	if _, err := svc.CreateTask(context.Background(), tasks.CustomerActor(tasks.DefaultCustomerLogin),
		tasks.CreateTaskInput{Queue: "TN", Title: "second", Assignee: "worker"}); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	d = startTasksDaemon(t, base, Options{})
	letters := waitAssigned(2)
	if len(letters) != 2 {
		t.Fatalf("task.assigned letters = %+v, want exactly 2", letters)
	}
	for _, l := range letters {
		if l.sender != "user:"+tasks.DefaultCustomerLogin || l.outboxID == "" || l.key != l.outboxID {
			t.Fatalf("letter %+v: want sent as user:%s under its outbox id", l, tasks.DefaultCustomerLogin)
		}
	}
}

// TestAnswerOnTheTaskClosesTheLetterWhenItReturns: an agent asks the
// customer on a task, the question arrives as a letter, and the customer's
// answer on the task has closed that letter through the module API when the
// answer returns, with no pass of the notification worker.
func TestAnswerOnTheTaskClosesTheLetterWhenItReturns(t *testing.T) {
	t.Parallel()
	base := testutil.ShortDir(t)
	storetest.Seed(t, paths.New(base).DB())
	buildBasicImage(t, paths.New(base).ImagesDir(), "tasks")
	d := startTasksDaemon(t, base, Options{})
	d.createAgent(t, "worker", "context,tasks")
	if _, err := d.cl.Call("POST", "/api/agents/worker/start", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := d.cl.Call("POST", "/api/task-queues", map[string]any{"prefix": "TQ", "name": "Questions"}); err != nil {
		t.Fatal(err)
	}
	raw, err := d.cl.Call("POST", "/api/tasks", map[string]any{"queue": "TQ", "title": "ask", "assignee": "worker"})
	if err != nil {
		t.Fatal(err)
	}
	var task tasks.Task
	if err := json.Unmarshal(raw, &task); err != nil || task.Key == "" {
		t.Fatalf("created task = %s, %v", raw, err)
	}
	st, err := store.Open(d.p.DB())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	private := openTasksDB(t, base)
	ask := fmt.Sprintf(`{"key":%q,"body":"Which database, @user:customer?","idempotency_key":"ask-1"}`, task.Key)
	if status, body := unixCall(t, toolsSocket(d.p, "worker"), "POST", "/tools/tasks/comment", ask); status != 200 {
		t.Fatalf("ask = %d %s", status, body)
	}
	var question string
	if !testutil.WaitFor(10*time.Second, func() bool {
		return private.QueryRow(`SELECT published_message FROM task_notification_outbox
			WHERE message_type = 'task.question' AND published_message <> ''`).Scan(&question) == nil
	}) {
		t.Fatal("the question was not delivered")
	}
	raw, err = d.cl.Call("POST", "/api/tasks/"+task.Key+"/comments", map[string]any{"body": "Postgres"})
	if err != nil {
		t.Fatal(err)
	}
	var answer tasks.CommentResult
	if err := json.Unmarshal(raw, &answer); err != nil || answer.Comment.ID == 0 {
		t.Fatalf("answer = %s, %v", raw, err)
	}
	want := fmt.Sprintf("task-comment:%d", answer.Comment.ID)
	var note, answeredAt string
	if err := st.DB.QueryRow(`SELECT close_note, answered_at FROM mail WHERE id = ?`, question).Scan(&note, &answeredAt); err != nil {
		t.Fatal(err)
	}
	if answeredAt == "" || note != want {
		t.Fatalf("question letter %s when the answer returned: answered_at %q, close note %q; want closed with %q",
			question, answeredAt, note, want)
	}
}
