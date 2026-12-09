package daemon

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/mail"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/plugins"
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

// moduleMailRows is what the daemon's database holds for module: its
// addresses and whether it has a delivery cursor.
func moduleMailRows(t *testing.T, db, module string) (addresses []string, cursor bool) {
	t.Helper()
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rows, err := st.DB.Query(`SELECT address FROM mail_addresses WHERE module = ? ORDER BY address`, module)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			t.Fatal(err)
		}
		addresses = append(addresses, a)
	}
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM mail_address_cursors WHERE module = ?`, module).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return addresses, n > 0
}

// seedModuleMail gives the gone module ghost (no record) the address
// ghost:in, its cursor and an undelivered letter, and the disabled installed
// module parked the address parked:in and its cursor. It returns the id of
// the letter to ghost.
func seedModuleMail(t *testing.T, db string) string {
	t.Helper()
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := plugins.NewStore(st, time.Now).Upsert(plugins.Record{Name: "parked", Version: "1.0.0",
		ProtocolVersion: 2, Exec: "run.sh", Enabled: false, State: "stopped"}); err != nil {
		t.Fatal(err)
	}
	m := mail.New(st, time.Now, nil)
	for module, address := range map[string]string{"ghost": "ghost:in", "parked": "parked:in"} {
		if err := m.SetAddresses(module, []string{address}); err != nil {
			t.Fatal(err)
		}
	}
	letters, err := m.Send(mail.Letter{From: "system:tariboyd", To: "ghost:in", Subject: "s", Body: "for ghost"})
	if err != nil || len(letters) != 1 {
		t.Fatalf("send to ghost:in = %v, %v", letters, err)
	}
	return letters[0].ID
}

// TestStartDropsMailAddressesOfAModuleThatIsGone: at start the daemon drops
// the addresses and the cursor of a module that has no record and is not
// embedded (a removal whose mail step failed), and marks its undelivered
// letters dead; the addresses of the embedded tasks module and of a disabled
// installed module stay. It does so with modules off too.
func TestStartDropsMailAddressesOfAModuleThatIsGone(t *testing.T) {
	t.Parallel()
	for _, modules := range []string{"", "off"} {
		t.Run("modules="+modules, func(t *testing.T) {
			t.Parallel()
			base := newModuleBase(t)
			p := paths.New(base)
			letter := seedModuleMail(t, p.DB())
			d := startModuleDaemon(t, base, "", Options{Modules: modules})
			d.stop()
			if addresses, cursor := moduleMailRows(t, p.DB(), "ghost"); len(addresses) != 0 || cursor {
				t.Errorf("ghost after start: addresses %v, cursor %v; want none", addresses, cursor)
			}
			if addresses, cursor := moduleMailRows(t, p.DB(), "parked"); !reflect.DeepEqual(addresses, []string{"parked:in"}) || !cursor {
				t.Errorf("parked after start: addresses %v, cursor %v; want parked:in and a cursor", addresses, cursor)
			}
			if addresses, cursor := moduleMailRows(t, p.DB(), "tasks"); !slices.Contains(addresses, "queue:TASK") || !cursor {
				t.Errorf("tasks after start: addresses %v, cursor %v; want queue:TASK and a cursor", addresses, cursor)
			}
			st, err := store.Open(p.DB())
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			var reason string
			if err := st.DB.QueryRow(`SELECT COALESCE(dead_reason, '') FROM mail WHERE id = ?`, letter).Scan(&reason); err != nil || reason != mail.DeadModuleRemoved {
				t.Errorf("the letter to ghost: dead reason %q, %v; want %s", reason, err, mail.DeadModuleRemoved)
			}
		})
	}
}
