package daemon

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/mail"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/testutil"
)

// sendToQueue sends a letter from the customer to queue:<prefix> with the
// operator mail command and returns it as stored.
func (d *moduleDaemon) sendToQueue(t *testing.T, prefix, subject string) mail.Letter {
	t.Helper()
	raw, err := d.cl.Call("POST", "/api/mail", map[string]any{"to": "queue:" + prefix, "subject": subject, "text": "details"})
	if err != nil {
		t.Fatalf("send to queue:%s: %v", prefix, err)
	}
	var res mail.MailSendResult
	if err := json.Unmarshal(raw, &res); err != nil || len(res.Letters) != 1 {
		t.Fatalf("send to queue:%s = %s, %v", prefix, raw, err)
	}
	return res.Letters[0]
}

// tasksTitled counts the tasks of queue whose title is title, read from the
// daemon's database.
func tasksTitled(t *testing.T, db, queue, title string) int {
	t.Helper()
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM tasks WHERE queue_prefix = ? AND title = ?`, queue, title).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// tasksCursor is the delivery cursor of the module tasks, -1 without one.
func tasksCursor(t *testing.T, db string) int64 {
	t.Helper()
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var seq int64 = -1
	_ = st.DB.QueryRow(`SELECT delivered_seq FROM mail_address_cursors WHERE module = 'tasks'`).Scan(&seq)
	return seq
}

// TestQueueLetterCreatesATaskThroughDelivery: a letter the operator sends to
// a queue with a trigger is stored closed and becomes a task, through the
// core's delivery to the tasks module. After a restart a second letter makes
// a second task and the first is not applied again.
func TestQueueLetterCreatesATaskThroughDelivery(t *testing.T) {
	t.Parallel()
	base := newModuleBase(t)
	d := startModuleDaemon(t, base, "", Options{})
	if _, err := d.cl.Call("POST", "/api/task-queues", map[string]any{"prefix": "IN", "name": "Inbound"}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.cl.Call("POST", "/api/task-queues/IN/workflow-triggers",
		map[string]any{"pattern": "user:*", "action": "create_task"}); err != nil {
		t.Fatal(err)
	}
	first := d.sendToQueue(t, "IN", "first incident")
	if first.AnsweredAt == "" {
		t.Fatalf("the queue letter is stored open: %+v", first)
	}
	if !testutil.WaitFor(10*time.Second, func() bool { return tasksTitled(t, d.p.DB(), "IN", "first incident") == 1 }) {
		t.Fatal("the queue letter made no task")
	}
	// The module received it: the core's cursor for tasks is past it, so a
	// restart does not deliver it again.
	if !testutil.WaitFor(10*time.Second, func() bool { return tasksCursor(t, d.p.DB()) >= first.Seq }) {
		t.Fatalf("tasks cursor = %d; want at least %d", tasksCursor(t, d.p.DB()), first.Seq)
	}
	d.stop()

	d = startModuleDaemon(t, base, "", Options{})
	d.sendToQueue(t, "IN", "second incident")
	if !testutil.WaitFor(10*time.Second, func() bool { return tasksTitled(t, d.p.DB(), "IN", "second incident") == 1 }) {
		t.Fatal("the queue letter after the restart made no task")
	}
	if n := tasksTitled(t, d.p.DB(), "IN", "first incident"); n != 1 {
		t.Fatalf("tasks of the first letter after the restart = %d; want 1", n)
	}
}

// TestNewQueueIsAddressableAtOnce: a letter to a queue created a moment
// earlier is accepted, and so is a letter to the default queue of a daemon
// that just started on a new base.
func TestNewQueueIsAddressableAtOnce(t *testing.T) {
	t.Parallel()
	d := startModuleDaemon(t, newModuleBase(t), "", Options{})
	d.sendToQueue(t, "TASK", "to the default queue")
	if _, err := d.cl.Call("POST", "/api/task-queues", map[string]any{"prefix": "NEW", "name": "New"}); err != nil {
		t.Fatal(err)
	}
	d.sendToQueue(t, "NEW", "to the new queue")
	_, err := d.cl.Call("POST", "/api/mail", map[string]any{"to": "queue:NOPE", "text": "x"})
	if err == nil || !strings.Contains(err.Error(), "unknown_recipient") {
		t.Fatalf("send to a queue that does not exist = %v; want unknown_recipient", err)
	}
}
