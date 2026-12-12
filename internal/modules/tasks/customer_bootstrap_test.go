package tasksmodule

import (
	"testing"

	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/store/storetest"
)

func TestPendingCustomerWaits(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := storetest.Open(t)
	svc := tasks.NewService(st.DB, "customer", nil)
	svc.SetAgentSource(storetest.AgentSource(st.Reader()))
	customer := tasks.CustomerActor("customer")
	if _, err := svc.CreateQueue(ctx, customer, tasks.CreateQueueInput{Prefix: "OLD", Name: "Old"}); err != nil {
		t.Fatal(err)
	}
	task, err := svc.CreateTask(ctx, customer, tasks.CreateTaskInput{Queue: "OLD", Title: "question"})
	if err != nil {
		t.Fatal(err)
	}
	comment, err := svc.AddComment(ctx, customer, task.Key, tasks.AddCommentInput{Body: "question"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO task_waiting_for(task_id, expected_principal, requesting_principal,
		requesting_comment_id, requested_at, resolved_at) VALUES
		(?1, 'user:unrelated', 'agent:asker', ?2, 'x', ''),
		(?1, 'user:resolved', 'agent:asker', ?2, 'x', 'y'),
		(?1, 'user:matching', 'agent:asker', ?2, 'x', '')`, task.ID, comment.Comment.ID); err != nil {
		t.Fatal(err)
	}
	previous := map[string]bool{"user:absent": true, "user:resolved": true}
	if pending, err := pendingCustomerWaits(ctx, st.DB, previous); err != nil || pending {
		t.Fatalf("no matching open wait = %v, %v", pending, err)
	}
	previous["user:matching"] = true
	if pending, err := pendingCustomerWaits(ctx, st.DB, previous); err != nil || !pending {
		t.Fatalf("one matching open wait = %v, %v", pending, err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if pending, err := pendingCustomerWaits(ctx, st.DB, nil); err != nil || pending {
		t.Fatalf("empty set on closed DB = %v, %v", pending, err)
	}
	if _, err := pendingCustomerWaits(ctx, st.DB, previous); err == nil {
		t.Fatal("expected query error on closed DB")
	}
}
