// Command counter publishes one event for each increment.
package main

import (
	"context"
	"database/sql"
	"embed"
	"log"
	"path/filepath"
	"strconv"
	"time"

	"github.com/alekzonder/tariboy/sdk/modkit"
	"github.com/alekzonder/tariboy/sdk/protocol"
)

//go:embed state.sql
var migrations embed.FS

const added = "module.counter.added"

type SnapshotRequest struct{}
type CounterSnapshot struct {
	Count int64 `json:"count"`
}
type CounterStatus struct {
	Count     int64 `json:"count"`
	Published int64 `json:"published"`
}

func counter() (*modkit.Module, func(context.Context, modkit.Env) error) {
	ready := make(chan struct{})
	var db *sql.DB
	start := func(ctx context.Context, env modkit.Env) error {
		var err error
		db, err = modkit.OpenDB(filepath.Join(env.Workdir, "counter.db"), migrations, ".")
		close(ready)
		if err != nil {
			return err
		}
		// Main exits after draining HTTP handlers that still need the database.
		publish(ctx, db, env.Core.(modkit.EventPublisher))
		return nil
	}
	status := func(ctx context.Context) (CounterStatus, error) {
		<-ready
		var s CounterStatus
		if db == nil {
			return s, modkit.ErrCoreNotReady
		}
		err := db.QueryRowContext(ctx, "SELECT total,published FROM counter").Scan(&s.Count, &s.Published)
		return s, err
	}
	service := modkit.ServiceOf("counter.snapshot", "Read the counter", func(ctx context.Context, _ SnapshotRequest) (CounterSnapshot, error) {
		s, err := status(ctx)
		return CounterSnapshot{s.Count}, err
	})
	service.Public = true
	add := modkit.WithResult[CounterSnapshot](modkit.Command{
		Command: protocol.Command{Path: "counter.add", Summary: "Add one", HTTP: &protocol.HTTPRoute{Method: "POST", Path: "/api/counter/add"}},
		Handler: func(ctx context.Context, _ modkit.Request) (any, error) {
			<-ready
			if db == nil {
				return nil, modkit.ErrCoreNotReady
			}
			var s CounterSnapshot
			err := db.QueryRowContext(ctx, "UPDATE counter SET total=total+1 RETURNING total").Scan(&s.Count)
			return s, err
		},
	})
	read := modkit.WithResult[CounterStatus](modkit.Command{
		Command: protocol.Command{Path: "counter.status", Summary: "Read the publication progress", HTTP: &protocol.HTTPRoute{Method: "GET", Path: "/api/counter/status"}},
		Handler: func(ctx context.Context, _ modkit.Request) (any, error) { return status(ctx) },
	})
	return &modkit.Module{Name: "counter", Version: "1.1.0", Commands: []modkit.Command{add, read}, Services: []modkit.Service{service},
		Manifest: func() protocol.Manifest {
			return protocol.Manifest{Exec: "counter", API: protocol.API{Groups: []protocol.Group{{Path: "counter", Summary: "Count increments"}}},
				Permissions: []string{"events.publish:" + added},
				Publishes:   []protocol.EventDeclaration{{Type: added, Version: 1, Schema: map[string]any{"type": "object", "additionalProperties": false}}},
			}
		},
	}, start
}

// Every increment is identical. The outbox is the range (published, total].
func publish(ctx context.Context, db *sql.DB, core modkit.EventPublisher) {
	var nextWarning time.Time
	for ctx.Err() == nil {
		var next int64
		err := db.QueryRowContext(ctx, "SELECT published+1 FROM counter WHERE published<total").Scan(&next)
		if err == nil {
			_, err = core.PublishEvent(ctx, protocol.PublishEventRequest{ID: strconv.FormatInt(next, 10), Type: added, Data: map[string]any{}})
			if err == nil {
				_, err = db.ExecContext(ctx, "UPDATE counter SET published=?", next)
				if err == nil {
					continue
				}
			}
		}
		if err != sql.ErrNoRows && ctx.Err() == nil && time.Now().After(nextWarning) {
			log.Print("counter publication blocked, retrying")
			nextWarning = time.Now().Add(time.Minute)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
}
