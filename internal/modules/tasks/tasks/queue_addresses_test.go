package tasks

import (
	"context"
	"slices"
	"testing"
)

// tasksAddresses lists the mail addresses the module tasks holds, sorted.
func tasksAddresses(t *testing.T, svc *Service) []string {
	t.Helper()
	rows, err := coreOf(svc).DB.Query(`SELECT address FROM mail_addresses WHERE module = 'tasks' ORDER BY address`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			t.Fatal(err)
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestCreateQueueRegistersItsAddress: a queue the customer creates, and the
// default queue, are addresses of the module tasks once the command returns.
func TestCreateQueueRegistersItsAddress(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	ctx := context.Background()
	if _, err := svc.CreateQueue(ctx, CustomerActor("customer"), CreateQueueInput{Prefix: "OPS", Name: "Ops"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.EnsureDefaultQueue(ctx); err != nil {
		t.Fatal(err)
	}
	if got, want := tasksAddresses(t, svc), []string{"queue:OPS", "queue:TASK"}; !slices.Equal(got, want) {
		t.Fatalf("addresses = %v; want %v", got, want)
	}
	if svc.queueAddressesStale.Load() {
		t.Fatal("a registration that succeeded left the addresses stale")
	}
}

// TestFailedAddressCallIsRepairedByTheNextPass: a queue whose address the
// core did not take is still created; the next pass of the notification
// worker (RepairQueueAddresses) registers every queue; a pass with nothing to
// repair calls the core no more.
func TestFailedAddressCallIsRepairedByTheNextPass(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	room := withMailRoom(svc)
	ctx := context.Background()
	if _, err := svc.CreateQueue(ctx, CustomerActor("customer"), CreateQueueInput{Prefix: "OPS", Name: "Ops"}); err != nil {
		t.Fatal(err)
	}
	room.setAddressesDown(true)
	if _, err := svc.CreateQueue(ctx, CustomerActor("customer"), CreateQueueInput{Prefix: "DEV", Name: "Dev"}); err != nil {
		t.Fatalf("create with the core down = %v; want the queue created", err)
	}
	if err := svc.EnsureDefaultQueue(ctx); err != nil {
		t.Fatal(err)
	}
	if got := tasksAddresses(t, svc); !slices.Equal(got, []string{"queue:OPS"}) {
		t.Fatalf("addresses with the core down = %v", got)
	}
	// A pass while the core is still down fails and keeps the repair due.
	if err := svc.RepairQueueAddresses(ctx); !MailUnreachable(err) {
		t.Fatalf("repair with the core down = %v; want unreachable", err)
	}
	room.setAddressesDown(false)
	if err := svc.RepairQueueAddresses(ctx); err != nil {
		t.Fatal(err)
	}
	if got, want := tasksAddresses(t, svc), []string{"queue:DEV", "queue:OPS", "queue:TASK"}; !slices.Equal(got, want) {
		t.Fatalf("addresses after the repair = %v; want %v", got, want)
	}
	calls := room.addressCallCount()
	if err := svc.RepairQueueAddresses(ctx); err != nil {
		t.Fatal(err)
	}
	if n := room.addressCallCount(); n != calls {
		t.Fatalf("a pass with nothing to repair made %d address calls", n-calls)
	}
}

// TestSyncQueueAddressesRegistersEveryQueue: the start-up sync registers
// every queue, also one whose row exists without its address.
func TestSyncQueueAddressesRegistersEveryQueue(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	ctx := context.Background()
	if _, err := svc.db.Exec(`INSERT INTO task_queues(prefix, name, created_at, updated_at) VALUES ('RAW', 'Raw', 'x', 'x')`); err != nil {
		t.Fatal(err)
	}
	if err := svc.SyncQueueAddresses(ctx); err != nil {
		t.Fatal(err)
	}
	if got := tasksAddresses(t, svc); !slices.Equal(got, []string{"queue:RAW"}) {
		t.Fatalf("addresses = %v", got)
	}
}
