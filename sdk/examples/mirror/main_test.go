package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/sdk/modkit"
	"github.com/alekzonder/tariboy/sdk/protocol"
)

type replay struct {
	modkit.Core
	cancel context.CancelFunc
}

func (r replay) Events(_ context.Context, after int64, _ []string, _ time.Duration) ([]protocol.Event, error) {
	if after == 0 {
		return []protocol.Event{{Seq: 1, Type: added, Version: 1, ID: "1"}, {Seq: 2, Type: added, Version: 1, ID: "1"}}, nil
	}
	r.cancel()
	return nil, context.Canceled
}

func TestDuplicateAdvancesOnlyCursor(t *testing.T) {
	db, err := modkit.OpenDB(filepath.Join(t.TempDir(), "mirror.db"), migrations, ".")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := follow(ctx, db, replay{cancel: cancel}, nil); err != nil {
		t.Fatal(err)
	}
	var total, cursor int64
	if err := db.QueryRow("SELECT total,cursor FROM mirror").Scan(&total, &cursor); err != nil || total != 1 || cursor != 2 {
		t.Fatalf("total=%d cursor=%d err=%v", total, cursor, err)
	}
}
