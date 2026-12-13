package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/mail"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/plugins"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/store/storetest"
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

// Inspect or fault only a stopped child, under the same SDK lock it uses.
func queueDeliveryDB(t *testing.T, dir string, visit func(*sql.DB)) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cfg := modkit.ServeConfig{Workdir: dir, Socket: filepath.Join(testutil.ShortDir(t), "check.sock")}
	start := func(context.Context, modkit.Env) error {
		defer cancel()
		db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "tasks.db")+"?mode=rw")
		if err != nil {
			return err
		}
		defer db.Close()
		visit(db)
		return nil
	}
	if err := modkit.Serve(ctx, &modkit.Module{Name: "tasks"}, start, cfg); err != nil {
		t.Fatal(err)
	}
}

func queueDeliveryState(t *testing.T, db *sql.DB, titles, marks string, keys int) {
	t.Helper()
	var gotTitles, gotMarks string
	var gotKeys int
	if err := db.QueryRow(`SELECT
		(SELECT group_concat(queue_prefix||':'||title ORDER BY id) FROM tasks),
		(SELECT group_concat(trigger_id||':'||last_applied_seq ORDER BY trigger_id) FROM trigger_delivery),
		(SELECT count(*) FROM task_idempotency WHERE idempotency_key LIKE 'workflow-trigger:%')`).Scan(&gotTitles, &gotMarks, &gotKeys); err != nil {
		t.Error(err)
	} else if gotTitles != titles || gotMarks != marks || gotKeys != keys {
		t.Errorf("tasks=%q marks=%q keys=%d, want %q %q %d", gotTitles, gotMarks, gotKeys, titles, marks, keys)
	}
}

// Sequential because the supervised child inherits the isolated test environment.
func TestQueueDeliveryRestart(t *testing.T) {
	dir := tasksModuleBinaries(t)
	o := supervisedOptions(t, dir)
	p := paths.New(o.BaseDir)
	work := filepath.Join(p.PluginsDir(), "tasks", "workdir")
	logPath := filepath.Join(work, "deliver.log")
	storetest.Seed(t, p.DB())
	start := func() *moduleDaemon { return startModuleDaemon(t, p.Base, dir, o) }
	d := start()
	post := func(route string, params map[string]any) {
		t.Helper()
		if _, err := d.cl.Call("POST", "/api/"+route, params); err != nil {
			t.Fatal(err)
		}
	}
	waitAnswer(t, d.p.Socket(), "GET", "/api/task-queues", 200, "TASK")
	first := d.sendToQueue(t, "TASK", "prior")
	if first.Seq <= 0 || !testutil.WaitFor(5*time.Second, func() bool { return tasksCursor(t, p.DB()) == first.Seq }) {
		t.Fatal("prior nonmatch not acknowledged")
	}
	for _, prefix := range []string{"ALT", "SKIP"} {
		post("task-queues", map[string]any{"prefix": prefix, "name": prefix})
	}
	trigger := func(prefix string) {
		post("task-queues/"+prefix+"/workflow-triggers", map[string]any{"pattern": "user:*", "action": "create_task"})
	}
	trigger("TASK")
	trigger("TASK")
	trigger("ALT")
	post("plugins/tasks/disable", nil)
	a := d.sendToQueue(t, "TASK", "A")
	b := d.sendToQueue(t, "ALT", "B")
	d.stop()

	// The second trigger fails after the first commits. Age the successful
	// command key and all three letters so maintenance has real work to do.
	queueDeliveryDB(t, work, func(db *sql.DB) {
		if _, err := db.Exec(`CREATE TRIGGER reject_second BEFORE INSERT ON trigger_delivery WHEN NEW.trigger_id=2
			BEGIN SELECT RAISE(FAIL,'second trigger'); END;
			CREATE TRIGGER expire_first AFTER INSERT ON task_idempotency
			BEGIN UPDATE task_idempotency SET created_at='2001-01-01T00:00:00.000000000Z' WHERE rowid=NEW.rowid; END`); err != nil {
			t.Error(err)
		}
	})
	if err := os.WriteFile(logPath, nil, 0600); err != nil {
		t.Fatal(err)
	}
	core := func(query string, args ...any) {
		t.Helper()
		st, err := store.Open(p.DB())
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		if _, err := st.DB.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	core("UPDATE mail SET created_at='2001-01-01T00:00:00.000000000Z' WHERE seq IN (?,?,?)", first.Seq, a.Seq, b.Seq)
	timers := make(chan chan time.Time, 8)
	o.addressAfter = func(interval time.Duration) <-chan time.Time {
		if interval != 5*time.Second {
			t.Errorf("fallback = %v", interval)
		}
		timer := make(chan time.Time, 1)
		select {
		case timers <- timer:
		default:
			t.Error("unexpected extra delivery pass")
		}
		return timer
	}
	idle := func() chan time.Time {
		t.Helper()
		select {
		case timer := <-timers:
			return timer
		case <-time.After(10 * time.Second):
			t.Fatal("delivery did not reach fallback")
			return nil
		}
	}
	// The sibling records every POST, including one whose reply we lose.
	var history []string
	check := func(cursor int64, more ...string) int {
		t.Helper()
		history = append(history, more...)
		raw, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		var pid int
		for line := range strings.Lines(string(raw)) {
			var seq int64
			var status int
			if _, err := fmt.Sscan(line, &pid, &seq, &status); err != nil {
				t.Fatal(err)
			}
			got = append(got, fmt.Sprintf("%d:%d", seq, status))
		}
		if pos := tasksCursor(t, p.DB()); pos != cursor || !slices.Equal(got, history) {
			t.Fatalf("cursor=%d deliveries=%v, want %d %v", pos, got, cursor, history)
		}
		return pid
	}
	ok := func(l mail.Letter) string { return fmt.Sprintf("%d:200", l.Seq) }
	d = start()
	post("plugins/tasks/enable", nil)
	idle()
	check(first.Seq, fmt.Sprintf("%d:500", a.Seq))
	trigger("TASK") // Activation after A prevents the new trigger from processing the retry.
	res := runMaintenance(t, d.p.Socket())
	if res.Error != "" || res.Deleted["task_idempotency"] != 1 || res.Deleted["mail"] != 1 {
		t.Fatalf("maintenance: %+v", res)
	}
	d.stop()
	queueDeliveryDB(t, work, func(db *sql.DB) {
		queueDeliveryState(t, db, "TASK:A", fmt.Sprintf("1:%d", a.Seq), 0)
		if _, err := db.Exec("DROP TRIGGER reject_second; DROP TRIGGER expire_first"); err != nil {
			t.Error(err)
		}
	})

	// A lost response must not even attempt the cursor write. A complete
	// response on the next pass reaches it, but the write itself fails.
	core(`CREATE TABLE test_marks(seq INTEGER);
	CREATE TRIGGER reject_cursor BEFORE UPDATE ON mail_address_cursors WHEN NEW.module='tasks'
	BEGIN INSERT INTO test_marks VALUES(NEW.delivered_seq); SELECT RAISE(FAIL,'cursor'); END`)
	interrupt := filepath.Join(work, "interrupt")
	if err := os.WriteFile(interrupt, nil, 0600); err != nil {
		t.Fatal(err)
	}
	d = start()
	retry := idle()
	check(first.Seq, ok(a))
	if err := os.Remove(interrupt); err != nil {
		t.Fatal(err)
	}
	retry <- time.Now()
	stale := idle()
	pid := check(first.Seq, ok(a))
	child, err := os.FindProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Kill(); err != nil {
		t.Fatal(err)
	}
	d.stop()
	queueDeliveryDB(t, work, func(db *sql.DB) {
		queueDeliveryState(t, db, "TASK:A,TASK:A", fmt.Sprintf("1:%d,2:%d", a.Seq, a.Seq), 1)
	})
	st, err := store.Open(p.DB())
	if err != nil {
		t.Fatal(err)
	}
	var attempted string
	err = st.DB.QueryRow("SELECT group_concat(seq) FROM test_marks").Scan(&attempted)
	st.Close()
	if err != nil || attempted != fmt.Sprint(a.Seq) {
		t.Fatalf("attempted cursor writes = %q, %v, want only %d", attempted, err, a.Seq)
	}
	core(`DROP TRIGGER reject_cursor;
		DELETE FROM test_marks;
		CREATE TRIGGER record_cursor AFTER UPDATE ON mail_address_cursors WHEN NEW.module='tasks'
		BEGIN INSERT INTO test_marks VALUES(NEW.delivered_seq); END;
		INSERT INTO mail_addresses VALUES('queue:UNLISTED','tasks','now');
		CREATE TRIGGER reject_registration BEFORE DELETE ON mail_addresses WHEN OLD.address='queue:UNLISTED'
		BEGIN SELECT RAISE(FAIL,'registration'); END`)
	d = start()
	waitAnswer(t, d.p.Socket(), "GET", "/api/task-queues", 503, "module_unavailable")
	stale <- time.Now()
	skip := d.sendToQueue(t, "SKIP", "nonmatch")
	select {
	case <-timers:
		t.Fatal("delivery loop running before registration succeeded")
	default:
	}
	check(first.Seq)
	core("DROP TRIGGER reject_registration")
	idle()
	if next := check(skip.Seq, ok(a), ok(b), ok(skip)); next == pid {
		t.Fatal("delivery still using crashed child")
	}
	later := d.sendToQueue(t, "TASK", "later")
	idle()
	check(later.Seq, ok(later))
	if err := plugins.NewClient(filepath.Join(p.PluginsDir(), "tasks", "plugin.sock")).Deliver(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	d.stop()
	check(later.Seq, ok(a))
	queueDeliveryDB(t, work, func(db *sql.DB) {
		queueDeliveryState(t, db, "TASK:A,TASK:A,ALT:B,TASK:later,TASK:later,TASK:later",
			fmt.Sprintf("1:%d,2:%d,3:%d,4:%d", later.Seq, later.Seq, b.Seq, later.Seq), 5)
	})
	st, err = store.Open(p.DB())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	want := fmt.Sprintf("%d,%d,%d,%d", a.Seq, b.Seq, skip.Seq, later.Seq)
	if err := st.DB.QueryRow("SELECT group_concat(seq ORDER BY rowid) FROM test_marks").Scan(&attempted); err != nil || attempted != want {
		t.Fatalf("committed cursor writes = %q, %v, want %q", attempted, err, want)
	}
	var n int
	if err := st.DB.QueryRow(`SELECT count(*) FROM mail WHERE seq IN (?,?,?,?) AND attempts=0 AND dead_at=''`,
		a.Seq, b.Seq, skip.Seq, later.Seq).Scan(&n); err != nil || n != 4 {
		t.Fatalf("letters without attempts or death = %d, %v", n, err)
	}
}
