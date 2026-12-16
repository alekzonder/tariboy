package main

import (
	"bytes"
	"context"
	"errors"
	"log"
	"path/filepath"
	"strings"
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

type failingPublisher struct {
	attempts int
	cancel   context.CancelFunc
}

func (p *failingPublisher) PublishEvent(context.Context, protocol.PublishEventRequest) (protocol.PublishEventResponse, error) {
	p.attempts++
	if p.attempts == 3 {
		p.cancel()
	}
	return protocol.PublishEventResponse{}, errors.New("private detail")
}

func TestPublicationWarning(t *testing.T) {
	db, err := modkit.OpenDB(filepath.Join(t.TempDir(), "counter.db"), migrations, ".")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("UPDATE counter SET total=1"); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&out)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	core := &failingPublisher{cancel: cancel}
	publish(ctx, db, core)
	if core.attempts != 3 || strings.Count(out.String(), "publication blocked") != 1 || strings.Contains(out.String(), "private") {
		t.Fatalf("attempts=%d diagnostics=%q", core.attempts, out.String())
	}
}
