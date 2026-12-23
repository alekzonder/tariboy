package mail

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/alekzonder/tariboy/next/core/internal/agent"
	"github.com/alekzonder/tariboy/next/core/internal/storage"
)

func TestCheckMailbox(t *testing.T) {
	ctx := t.Context()
	s, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := agent.Open(s.DB); err != nil {
		t.Fatal(err)
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := agent.Insert(ctx, tx, agent.Agent{Config: agent.Config{Name: "bob"}}); err != nil {
		t.Fatal(err)
	}
	for _, address := range []string{Operator, "agent:bob"} {
		if err := Check(ctx, tx, address); err != nil {
			t.Fatal(address, err)
		}
	}
	if err := agent.Remove(ctx, tx, "bob"); err != nil {
		t.Fatal(err)
	}
	for _, address := range []string{"agent:bob", "agent:absent", "operator:other", "bob", ""} {
		if err := Check(ctx, tx, address); !errors.Is(err, ErrUnknown) {
			t.Fatal(address, err)
		}
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	// Never report a broken lookup as an unknown recipient.
	for _, address := range []string{"agent:bob", "module:sample"} {
		if err := Check(ctx, tx, address); !errors.Is(err, sql.ErrTxDone) {
			t.Fatal(address, err)
		}
	}
}
