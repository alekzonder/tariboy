package tasks

import (
	"context"
	"regexp"
	"strings"
	"testing"
)

var randomKeyRE = regexp.MustCompile(`^KEYS-[23456789abcdefghjkmnpqrstuvwxyz]{4}$`)

// randomKeyPattern matches a random key in any queue.
var randomKeyPattern = regexp.MustCompile(`^[A-Z][A-Z0-9]*-[23456789abcdefghjkmnpqrstuvwxyz]{4}$`)

func TestCreateTaskGeneratesRandomLowercaseKeys(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	ctx := context.Background()
	actor := CustomerActor("customer")
	if _, err := svc.CreateQueue(ctx, actor, CreateQueueInput{Prefix: "KEYS", Name: "Keys"}); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for i := 0; i < 25; i++ {
		task, err := svc.CreateTask(ctx, actor, CreateTaskInput{Queue: "KEYS", Title: "t"})
		if err != nil {
			t.Fatal(err)
		}
		if !randomKeyRE.MatchString(task.Key) {
			t.Fatalf("key %q is not a random short key", task.Key)
		}
		if seen[task.Key] {
			t.Fatalf("duplicate key %q", task.Key)
		}
		seen[task.Key] = true
	}
}

func TestGetTaskAcceptsAnyKeyCasing(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	ctx := context.Background()
	actor := CustomerActor("customer")
	if _, err := svc.CreateQueue(ctx, actor, CreateQueueInput{Prefix: "KEYS", Name: "Keys"}); err != nil {
		t.Fatal(err)
	}
	task, err := svc.CreateTask(ctx, actor, CreateTaskInput{Queue: "KEYS", Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	spellings := []string{
		task.Key,
		strings.ToUpper(task.Key),
		strings.ToLower(task.Key),
		" " + task.Key + " ",
	}
	for _, spelling := range spellings {
		detail, err := svc.GetTask(ctx, actor, spelling)
		if err != nil {
			t.Fatalf("get %q: %v", spelling, err)
		}
		if detail.Task.Key != task.Key {
			t.Fatalf("get %q returned %q", spelling, detail.Task.Key)
		}
	}
}

func TestGetTaskResolvesAlias(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	ctx := t.Context()
	actor := CustomerActor("customer")
	if _, err := svc.CreateQueue(ctx, actor, CreateQueueInput{Prefix: "KEYS", Name: "Keys"}); err != nil {
		t.Fatal(err)
	}
	task, err := svc.CreateTask(ctx, actor, CreateTaskInput{Queue: "KEYS", Title: "Alias"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.db.Exec(`INSERT INTO task_key_aliases(old_key, task_id, created_at) VALUES ('KEYS-17', ?, 'now')`, task.ID); err != nil {
		t.Fatal(err)
	}
	detail, err := svc.GetTask(ctx, actor, "keys-17")
	if err != nil || detail.Task.Key != task.Key {
		t.Fatalf("alias lookup = %+v, %v, want %q", detail.Task, err, task.Key)
	}
}
