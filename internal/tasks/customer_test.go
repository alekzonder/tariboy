package tasks

import (
	"context"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/store/storetest"
)

// Discovery is the temporary bootstrap seam: distinct tasks.customer values
// plus the account principal, excluding the current principal, sorted.
func TestDiscoverCustomerPrincipals(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	svc := NewService(st.DB, "customer", time.Now)
	svc.SetAgentSource(storetest.AgentSource(st.Reader()))
	ctx := context.Background()
	customer := CustomerActor("customer")
	if _, err := svc.CreateQueue(ctx, customer, CreateQueueInput{Prefix: "OLD", Name: "Old"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ key, cust string }{
		{"OLD-1", "user:zzz"}, {"OLD-2", "user:aaa"}, {"OLD-3", "user:customer"}, {"OLD-4", "user:aaa"},
	} {
		task, err := svc.CreateTask(ctx, customer, CreateTaskInput{Queue: "OLD", Title: tc.key})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.DB.Exec(`UPDATE tasks SET customer = ? WHERE task_key = ?`, tc.cust, task.Key); err != nil {
			t.Fatal(err)
		}
	}
	got, err := DiscoverCustomerPrincipals(ctx, st.DB, "user:customer", "user:oldacct")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"user:aaa", "user:oldacct", "user:zzz"}
	if len(got) != len(want) {
		t.Fatalf("discovered = %v; want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("discovered = %v; want %v", got, want)
		}
	}
	// The account principal equal to the current one adds nothing.
	got, err = DiscoverCustomerPrincipals(ctx, st.DB, "user:customer", "user:customer")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "user:aaa" || got[1] != "user:zzz" {
		t.Fatalf("discovered with current account = %v; want [user:aaa user:zzz]", got)
	}
}

// seedCustomerRename builds one task carrying the previous principal in
// every field the rename rewrites, plus rows in principal-bearing tables
// the rename must not touch.
func seedCustomerRename(t *testing.T) (*Service, Task, string) {
	t.Helper()
	st := storetest.Open(t)
	svc := NewService(st.DB, "customer", time.Now)
	svc.SetAgentSource(storetest.AgentSource(st.Reader()))
	ctx := context.Background()
	customer := CustomerActor("customer")
	if _, err := svc.CreateQueue(ctx, customer, CreateQueueInput{Prefix: "OLD", Name: "Old"}); err != nil {
		t.Fatal(err)
	}
	task, err := svc.CreateTask(ctx, customer, CreateTaskInput{Queue: "OLD", Title: "t", Assignee: "worker"})
	if err != nil {
		t.Fatal(err)
	}
	prev := "user:olduser"
	if _, err := st.DB.Exec(`UPDATE tasks SET customer = ?, author = ?, assignee = ? WHERE task_key = ?`,
		prev, prev, prev, task.Key); err != nil {
		t.Fatal(err)
	}
	resComment, err := st.DB.Exec(`INSERT INTO task_comments(task_id, author, body, created_at, updated_at)
		VALUES (?, ?, '@user:olduser ?', '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z')`, task.ID, prev)
	if err != nil {
		t.Fatal(err)
	}
	commentID, err := resComment.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO task_waiting_for(task_id, expected_principal, requesting_principal,
		requesting_comment_id, requested_at) VALUES (?, ?, ?, ?, '2026-12-01T00:00:00Z')`,
		task.ID, prev, prev, commentID); err != nil {
		t.Fatal(err)
	}
	res, err := st.DB.Exec(`INSERT INTO task_events(event_id, task_id, queue_prefix, kind, actor, created_at)
		VALUES ('ev-rename', ?, 'OLD', 'comment', ?, '2026-12-01T00:00:00Z')`, task.ID, prev)
	if err != nil {
		t.Fatal(err)
	}
	seq, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct{ id, published string }{
		{"tn-unpub", ""}, {"tn-pub", "2026-12-01T01:00:00Z"},
	} {
		if _, err := st.DB.Exec(`INSERT INTO task_notification_outbox(notification_id, event_sequence, channel,
			message_type, next_attempt_at, published_at) VALUES (?, ?, ?, 'task.question', '2026-12-01T00:00:00Z', ?)`, row.id, seq, prev, row.published); err != nil {
			t.Fatal(err)
		}
	}
	// Principal-bearing rows the rename must leave alone, and an unrelated
	// second task for a relation.
	other, err := svc.CreateTask(ctx, customer, CreateTaskInput{Queue: "OLD", Title: "other"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO task_relations(source_id, target_id, type, created_by, created_at)
		VALUES (?, ?, 'related', ?, '2026-12-01T00:00:00Z')`, task.ID, other.ID, prev); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO task_idempotency(actor, action, idempotency_key, response, created_at)
		VALUES (?, 'test', 'k', '{}', '2026-12-01T00:00:00Z')`, prev); err != nil {
		t.Fatal(err)
	}
	return svc, task, prev
}

func customerField(t *testing.T, svc *Service, query string, args ...any) string {
	t.Helper()
	var got string
	if err := svc.db.QueryRow(query, args...).Scan(&got); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return got
}

// The Tasks apply rewrites exactly the fields the old core adoption rewrote
// for task tables, and a replay changes nothing more.
func TestApplyCustomerRenameUpdatesExactlyTheTaskFields(t *testing.T) {
	t.Parallel()
	svc, task, prev := seedCustomerRename(t)
	ctx := context.Background()
	curr := "user:customer"
	for replay := 0; replay < 2; replay++ {
		if err := svc.ApplyCustomerRename(ctx, prev, curr); err != nil {
			t.Fatal(err)
		}
		checks := map[string]string{
			"task customer": customerField(t, svc, `SELECT customer FROM tasks WHERE task_key = ?`, task.Key),
			"task author":   customerField(t, svc, `SELECT author FROM tasks WHERE task_key = ?`, task.Key),
			"task assignee": customerField(t, svc, `SELECT assignee FROM tasks WHERE task_key = ?`, task.Key),
			"waiting expected": customerField(t, svc,
				`SELECT expected_principal FROM task_waiting_for WHERE task_id = ?`, task.ID),
			"waiting requesting": customerField(t, svc,
				`SELECT requesting_principal FROM task_waiting_for WHERE task_id = ?`, task.ID),
			"comment author": customerField(t, svc,
				`SELECT author FROM task_comments WHERE task_id = ? ORDER BY id LIMIT 1`, task.ID),
			"event actor": customerField(t, svc,
				`SELECT actor FROM task_events WHERE event_id = 'ev-rename'`),
			"unpublished channel": customerField(t, svc,
				`SELECT channel FROM task_notification_outbox WHERE notification_id = 'tn-unpub'`),
		}
		for what, got := range checks {
			if got != curr {
				t.Errorf("replay %d: %s = %q; want %q", replay, what, got, curr)
			}
		}
		untouched := map[string]string{
			"published channel": customerField(t, svc,
				`SELECT channel FROM task_notification_outbox WHERE notification_id = 'tn-pub'`),
			"relation creator": customerField(t, svc,
				`SELECT created_by FROM task_relations WHERE source_id = ?`, task.ID),
			"idempotency actor": customerField(t, svc,
				`SELECT actor FROM task_idempotency WHERE idempotency_key = 'k'`),
		}
		for what, got := range untouched {
			if got != prev {
				t.Errorf("replay %d: %s = %q; want unchanged %q", replay, what, got, prev)
			}
		}
	}
	// A no-op rename changes nothing and is not an error.
	if err := svc.ApplyCustomerRename(ctx, curr, curr); err != nil {
		t.Fatal(err)
	}
	if err := svc.ApplyCustomerRename(ctx, "", curr); err != nil {
		t.Fatal(err)
	}
}

// A resync discovers every previous principal still present in tasks and
// adopts each to the current one; a second resync changes nothing.
func TestCustomerAdoptionResync(t *testing.T) {
	t.Parallel()
	svc, task, prev := seedCustomerRename(t)
	ctx := context.Background()
	if err := svc.ResyncCustomerAdoption(ctx, "user:oldacct"); err != nil {
		t.Fatal(err)
	}
	if got := customerField(t, svc, `SELECT customer FROM tasks WHERE task_key = ?`, task.Key); got != "user:customer" {
		t.Fatalf("task customer after resync = %q; want user:customer", got)
	}
	if got := customerField(t, svc, `SELECT author FROM task_comments WHERE task_id = ? ORDER BY id LIMIT 1`,
		task.ID); got != "user:customer" {
		t.Fatalf("comment author after resync = %q; want user:customer", got)
	}
	if err := svc.ResyncCustomerAdoption(ctx, "user:oldacct"); err != nil {
		t.Fatal(err)
	}
	if got := customerField(t, svc, `SELECT customer FROM tasks WHERE task_key = ?`, task.Key); got != "user:customer" {
		t.Fatalf("task customer after second resync = %q; want user:customer", got)
	}
	_ = prev
}
