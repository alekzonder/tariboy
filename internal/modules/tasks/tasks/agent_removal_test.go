package tasks

import (
	"context"
	"reflect"
	"testing"

	"github.com/alekzonder/tariboy/internal/store/storetest"
)

// PoolMemberships lists the queue pools holding the agent, sorted by queue
// and pool, and nothing when the agent is in no pool.
func TestAgentRemovalPoolMemberships(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	if got, err := svc.PoolMemberships(context.Background(), "dev"); err != nil || len(got) != 0 {
		t.Fatalf("memberships before pools = %+v, %v", got, err)
	}
	for _, stmt := range []string{
		`INSERT INTO agents(name,image_ref) VALUES ('dev','basic:latest'),('other','basic:latest')`,
		`INSERT INTO task_queues(prefix,name,created_at,updated_at) VALUES ('DAO','DAO','t','t'),('DEV','DEV','t','t')`,
		`INSERT INTO task_agent_pools(id,queue_prefix,name,created_at,updated_at) VALUES (1,'DEV','reviewers','t','t'),(2,'DAO','developers','t','t'),(3,'DAO','others','t','t')`,
		`INSERT INTO task_agent_pool_members(pool_id,agent,position) VALUES (1,'dev',0),(2,'dev',0),(3,'other',0)`,
	} {
		if _, err := svc.db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	got, err := svc.PoolMemberships(context.Background(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	want := []PoolMembership{{Queue: "DAO", Pool: "developers"}, {Queue: "DEV", Pool: "reviewers"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("memberships = %+v, want %+v", got, want)
	}
}

// The pool members table keeps ON DELETE RESTRICT to agents: deleting a pool
// member's agent row directly fails while the membership remains.
func TestAgentRemovalPoolMembershipForeignKeyRestricts(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	svc := NewService(st.DB, "customer", nil)
	for _, stmt := range []string{
		`INSERT INTO agents(name,image_ref) VALUES ('dev','basic:latest')`,
		`INSERT INTO task_queues(prefix,name,created_at,updated_at) VALUES ('DAO','DAO','t','t')`,
		`INSERT INTO task_agent_pools(id,queue_prefix,name,created_at,updated_at) VALUES (1,'DAO','developers','t','t')`,
		`INSERT INTO task_agent_pool_members(pool_id,agent,position) VALUES (1,'dev',0)`,
	} {
		if _, err := st.DB.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.DB.Exec(`DELETE FROM agents WHERE name='dev'`); err == nil {
		t.Fatal("delete of a pool member's agent row succeeded, want the FK to restrict it")
	} else {
		t.Logf("restrict error (expected): %v", err)
	}
	if got, err := svc.PoolMemberships(context.Background(), "dev"); err != nil || len(got) != 1 {
		t.Fatalf("memberships after failed delete = %+v, %v; want one", got, err)
	}
}
