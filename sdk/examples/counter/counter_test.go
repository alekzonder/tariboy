package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/sdk/modkit"
	"github.com/alekzonder/tariboy/sdk/protocol"
)

type receipt struct {
	cancel context.CancelFunc
	id     string
}

func (r *receipt) PublishEvent(_ context.Context, req protocol.PublishEventRequest) (protocol.PublishEventResponse, error) {
	r.id = req.ID
	r.cancel()
	return protocol.PublishEventResponse{}, context.Canceled
}

func TestOutboxResumesWithSameID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "counter.db")
	for i := range 2 {
		db, err := modkit.OpenDB(path, migrations, ".")
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if _, err := db.Exec("UPDATE counter SET total=3,published=1"); err != nil {
				t.Fatal(err)
			}
		}
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		core := &receipt{cancel: cancel}
		publish(ctx, db, core)
		cancel()
		if err := db.Close(); err != nil || core.id != "2" {
			t.Fatalf("id=%q err=%v", core.id, err)
		}
	}
}
