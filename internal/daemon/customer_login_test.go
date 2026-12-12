package daemon

import (
	"context"
	"maps"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/store/storetest"
)

// The customer login must be the same fixed value on every server instead of
// whatever $USER the daemon happens to run as, and adopting it must carry the
// customer's mail over in the core transaction and log one customer.renamed
// event per previous principal for the Tasks follower to apply, rather than
// orphaning the existing tasks.
func TestResolveCustomerLoginFixesLoginAndReconcilesExistingState(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	st := storetest.OpenAt(t, filepath.Join(base, "tariboyd.db"))
	service := tasks.NewService(st.DB, "olduser", time.Now)
	service.SetAgentSource(storetest.AgentSource(st.Reader()))
	actor := tasks.CustomerActor("olduser")
	ctx := context.Background()
	if _, err := service.CreateQueue(ctx, actor, tasks.CreateQueueInput{Prefix: "OLD", Name: "Old"}); err != nil {
		t.Fatal(err)
	}
	task, err := service.CreateTask(ctx, actor, tasks.CreateTaskInput{Queue: "OLD", Title: "carried over"})
	if err != nil {
		t.Fatal(err)
	}

	// Discovery before the core transaction finds the old task customer and
	// the account principal, in deterministic order; the transaction writes
	// one customer.renamed event per previous principal and touches no task
	// table.
	wantPrevious, err := tasks.DiscoverCustomerPrincipals(ctx, st.DB,
		"user:"+tasks.DefaultCustomerLogin, "user:"+accountCustomerLogin())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(wantPrevious, "user:olduser") {
		t.Fatalf("discovered %v; want user:olduser among them", wantPrevious)
	}
	login, err := resolveCustomerLogin(st)
	if err != nil {
		t.Fatal(err)
	}
	if login != tasks.DefaultCustomerLogin {
		t.Fatalf("login = %q, want %q", login, tasks.DefaultCustomerLogin)
	}

	var customer string
	if err := st.DB.QueryRow(`SELECT customer FROM tasks WHERE task_key = ?`, task.Key).Scan(&customer); err != nil {
		t.Fatal(err)
	}
	if customer != "user:olduser" {
		t.Fatalf("task customer = %q; want unchanged user:olduser (the Tasks follower applies the event)", customer)
	}
	rows, err := st.DB.Query(`SELECT json_extract(data, '$.previous'), json_extract(data, '$.current')
		FROM module_events WHERE type = ? ORDER BY seq`, modproto.EventCustomerRenamed)
	if err != nil {
		t.Fatal(err)
	}
	var previous []string
	for rows.Next() {
		var prev, curr string
		if err := rows.Scan(&prev, &curr); err != nil {
			t.Fatal(err)
		}
		if curr != "user:"+tasks.DefaultCustomerLogin {
			t.Fatalf("event current = %q; want the full new principal", curr)
		}
		previous = append(previous, prev)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	if !slices.Equal(previous, wantPrevious) {
		t.Fatalf("rename events previous = %v; want discovered %v in order", previous, wantPrevious)
	}

	// The persisted value is authoritative afterwards: a second resolve neither
	// changes the login nor writes another event.
	again, err := resolveCustomerLogin(st)
	if err != nil || again != tasks.DefaultCustomerLogin {
		t.Fatalf("second resolve = %q, %v", again, err)
	}
	var events int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM module_events WHERE type = ?`,
		modproto.EventCustomerRenamed).Scan(&events); err != nil {
		t.Fatal(err)
	}
	if events != len(wantPrevious) {
		t.Fatalf("rename events after the second resolve = %d; want %d", events, len(wantPrevious))
	}
	if err := st.ConfigSet(customerLoginKey, "shared"); err != nil {
		t.Fatal(err)
	}
	configured, err := resolveCustomerLogin(st)
	if err != nil || configured != "shared" {
		t.Fatalf("configured resolve = %q, %v", configured, err)
	}
}

// TestAdoptCustomerRewritesMail: adopting the customer login rewrites the
// letters to and from the old principal in the core transaction, so the
// customer's mailbox and unread counts follow the new principal; the
// notifications not sent yet keep the old channel until the follower applies.
func TestAdoptCustomerRewritesMail(t *testing.T) {
	t.Parallel()
	st := storetest.OpenAt(t, filepath.Join(t.TempDir(), "tariboyd.db"))
	service := tasks.NewService(st.DB, "olduser", time.Now)
	service.SetAgentSource(storetest.AgentSource(st.Reader()))
	ctx := context.Background()
	if _, err := service.CreateQueue(ctx, tasks.CustomerActor("olduser"), tasks.CreateQueueInput{Prefix: "OLD", Name: "Old"}); err != nil {
		t.Fatal(err)
	}
	task, err := service.CreateTask(ctx, tasks.CustomerActor("olduser"), tasks.CreateTaskInput{Queue: "OLD", Title: "t", Assignee: "worker"})
	if err != nil {
		t.Fatal(err)
	}
	// An unsent question notification to the old customer.
	if _, err := service.AddComment(ctx, tasks.AgentActor("worker"), task.Key, tasks.AddCommentInput{Body: "@user:olduser ?"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO mail(id, sender, recipient, created_at) VALUES
		('m-in', 'agent:worker', 'user:olduser', 'x'), ('m-out', 'user:olduser', 'agent:worker', 'x'),
		('m-other', 'agent:worker', 'agent:other', 'x')`); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveCustomerLogin(st); err != nil {
		t.Fatal(err)
	}
	want := "user:" + tasks.DefaultCustomerLogin
	for id, query := range map[string]string{
		"m-in":  `SELECT recipient FROM mail WHERE id = 'm-in'`,
		"m-out": `SELECT sender FROM mail WHERE id = 'm-out'`,
	} {
		var got string
		if err := st.DB.QueryRow(query).Scan(&got); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if got != want {
			t.Errorf("%s names %q; want %q", id, got, want)
		}
	}
	// The core transaction does not rewrite task tables: the unsent question
	// still names the old principal until the Tasks follower applies the
	// rename event.
	var channel string
	if err := st.DB.QueryRow(`SELECT channel FROM task_notification_outbox
		WHERE message_type = 'task.question' AND published_at = ''`).Scan(&channel); err != nil {
		t.Fatal(err)
	}
	if channel != "user:olduser" {
		t.Fatalf("unsent question channel = %q; want unchanged user:olduser", channel)
	}
	var other string
	if err := st.DB.QueryRow(`SELECT recipient FROM mail WHERE id = 'm-other'`).Scan(&other); err != nil || other != "agent:other" {
		t.Fatalf("an unrelated letter changed: %q, %v", other, err)
	}
}

func TestPendingCustomerRenames(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	svc := tasks.NewService(st.DB, "customer", time.Now)
	if _, err := st.DB.Exec(`INSERT INTO module_events(seq, type, ts, data) VALUES
		(1, 'customer.renamed', '', '{"previous":"user:earlier"}'),
		(2, 'customer.renamed', '', '{"previous":"user:applied"}'),
		(3, 'customer.renamed', '', '{"previous":"user:first"}'),
		(4, 'customer.renamed', '', '{"previous":"user:broken"'),
		(5, 'customer.renamed', '', '{"previous":""}'),
		(6, 'agent.changed', '', '{"previous":"user:other"}'),
		(7, 'customer.renamed', '', '{"previous":"user:first"}'),
		(8, 'customer.renamed', '', '{"previous":"user:last"}')`); err != nil {
		t.Fatal(err)
	}
	if err := svc.SaveEventCursor("customer", 2); err != nil {
		t.Fatal(err)
	}
	cursor, err := svc.EventCursor("customer")
	if err != nil {
		t.Fatal(err)
	}
	got, err := pendingCustomerRenames(st.DB, cursor)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]bool{"user:first": true, "user:last": true}; !maps.Equal(got, want) {
		t.Fatalf("pending renames = %v, want %v", got, want)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	conn, err := st.DB.Conn(ctx)
	if err != nil {
		t.Fatalf("reacquire writer: %v", err)
	}
	conn.Close()
}
