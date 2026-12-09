package daemon

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/tasks"
	"github.com/alekzonder/tariboy/internal/testutil"
)

// boundCore is the core a bound lateCore passes its calls to.
type boundCore struct {
	modkit.Core
	sent []modproto.MailSendRequest
}

func (c *boundCore) SendMail(_ context.Context, req modproto.MailSendRequest) (modproto.MailSendResponse, error) {
	c.sent = append(c.sent, req)
	return modproto.MailSendResponse{Letters: []modproto.Letter{{ID: "m-1"}}}, nil
}

func (c *boundCore) CloseMail(context.Context, modproto.MailCloseRequest) (int, error) { return 2, nil }

func (c *boundCore) Letters(context.Context, modproto.MailLettersQuery) ([]modproto.Letter, error) {
	return []modproto.Letter{{ID: "m-1"}}, nil
}

// Before bind every call fails with ErrCoreNotReady, which callers treat as
// an unreachable core; after bind the calls reach the bound core.
func TestLateCoreBeforeAndAfterBind(t *testing.T) {
	t.Parallel()
	var late lateCore
	var _ tasks.Mailroom = &late
	ctx := context.Background()
	_, sendErr := late.SendMail(ctx, modproto.MailSendRequest{To: "agent:a"})
	_, closeErr := late.CloseMail(ctx, modproto.MailCloseRequest{IDs: []string{"m-1"}})
	_, readErr := late.Letters(ctx, modproto.MailLettersQuery{To: "agent:a"})
	for _, err := range []error{sendErr, closeErr, readErr} {
		if !errors.Is(err, modkit.ErrCoreNotReady) || !modkit.IsUnreachable(err) {
			t.Fatalf("call before bind = %v, want ErrCoreNotReady", err)
		}
	}
	core := &boundCore{}
	late.bind(core)
	res, err := late.SendMail(ctx, modproto.MailSendRequest{To: "agent:a"})
	if err != nil || len(res.Letters) != 1 || len(core.sent) != 1 {
		t.Fatalf("send after bind = %+v, %v (sent %v)", res, err, core.sent)
	}
	if n, err := late.CloseMail(ctx, modproto.MailCloseRequest{IDs: []string{"m-1"}}); n != 2 || err != nil {
		t.Fatalf("close after bind = %d, %v", n, err)
	}
	if letters, err := late.Letters(ctx, modproto.MailLettersQuery{To: "agent:a"}); len(letters) != 1 || err != nil {
		t.Fatalf("letters after bind = %v, %v", letters, err)
	}
}

// assignedLetter is one task.assigned letter as the mail table stores it,
// with the outbox row that sent it.
type assignedLetter struct {
	id, sender, key, outboxID string
}

// assignedLetters reads the task.assigned letters to agent:worker joined with
// the outbox rows whose published_message names them.
func assignedLetters(t *testing.T, db string) []assignedLetter {
	t.Helper()
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rows, err := st.DB.Query(`SELECT m.id, m.sender, COALESCE(m.idempotency_key, ''), COALESCE(o.notification_id, '')
		FROM mail m LEFT JOIN task_notification_outbox o ON o.published_message = m.id
		WHERE m.kind = 'task.assigned' AND m.recipient = 'agent:worker' ORDER BY m.seq`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []assignedLetter
	for rows.Next() {
		var l assignedLetter
		if err := rows.Scan(&l.id, &l.sender, &l.key, &l.outboxID); err != nil {
			t.Fatal(err)
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestTaskNotificationSentThroughTheModuleAPI: the publisher of the embedded
// tasks module sends a notification through the module API as the customer
// who caused it, under the outbox id. A notification waiting in the outbox
// when the daemon starts arrives promptly, although the workers start before
// the module API listens.
func TestTaskNotificationSentThroughTheModuleAPI(t *testing.T) {
	t.Parallel()
	base := newModuleBase(t)
	d := startModuleDaemon(t, base, "", Options{})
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
			letters = assignedLetters(t, d.p.DB())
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
	svc := tasks.NewService(st.DB, tasks.DefaultCustomerLogin, time.Now)
	if _, err := svc.CreateTask(context.Background(), tasks.CustomerActor(tasks.DefaultCustomerLogin),
		tasks.CreateTaskInput{Queue: "TN", Title: "second", Assignee: "worker"}); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	d = startModuleDaemon(t, base, "", Options{})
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
