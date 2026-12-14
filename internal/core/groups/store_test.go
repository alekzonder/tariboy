package groups

import (
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/store/storetest"
)

func newGroupStore(t *testing.T) *Store {
	t.Helper()
	s := storetest.Open(t)
	return NewStore(s, func() time.Time { return time.Date(2026, 7, 5, 9, 0, 0, 0, time.UTC) })
}

func TestGroupStoreCRUD(t *testing.T) {
	s := newGroupStore(t)
	if err := s.Upsert(Group{Name: "research", Lead: "scout"}); err != nil {
		t.Fatal(err)
	}
	// Idempotent upsert refreshes without duplicating.
	if err := s.Upsert(Group{Name: "research", Lead: "scout"}); err != nil {
		t.Fatal(err)
	}
	g, ok, err := s.Get("research")
	if err != nil || !ok || g.Lead != "scout" || g.CreatedAt == "" {
		t.Fatalf("get = %+v ok=%v err=%v", g, ok, err)
	}
	if err := s.SetLead("research", "writer"); err != nil {
		t.Fatal(err)
	}
	g2, _, _ := s.Get("research")
	if g2.Lead != "writer" {
		t.Fatalf("lead not changed: %+v", g2)
	}
	if err := s.Upsert(Group{Name: "ops"}); err != nil {
		t.Fatal(err)
	}
	list, err := s.List()
	if err != nil || len(list) != 2 || list[0].Name != "ops" || list[1].Name != "research" {
		t.Fatalf("list = %+v err=%v", list, err)
	}
	if err := s.Delete("ops"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.Get("ops"); ok {
		t.Fatal("delete did not remove")
	}
}

func TestGroupStoreRejectsBadName(t *testing.T) {
	s := newGroupStore(t)
	if err := s.Upsert(Group{Name: "../evil"}); err == nil {
		t.Fatal("traversing name must be rejected")
	}
}

func TestGroupsReadPool(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	s := NewStore(st, time.Now)
	if err := s.Upsert(Group{Name: "team"}); err != nil {
		t.Fatal(err)
	}
	tx, err := st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE groups SET lead = 'uncommitted' WHERE name = 'team'`); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.List()
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		_ = tx.Rollback()
		<-done
		t.Fatal("List waited for the writer connection")
	}
}
