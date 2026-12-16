// Command mirror follows the counter and can also query it directly.
package main

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"path/filepath"
	"strconv"

	"github.com/alekzonder/tariboy/sdk/modkit"
	"github.com/alekzonder/tariboy/sdk/protocol"
)

//go:embed state.sql
var migrations embed.FS

const added = "module.counter.added"

type SnapshotRequest struct{}
type MirrorSnapshot struct {
	Count int64 `json:"count"`
}

func main() {
	ready := make(chan struct{})
	var db *sql.DB
	var client *modkit.Client
	live := func(ctx context.Context) (MirrorSnapshot, error) {
		<-ready
		var s MirrorSnapshot
		err := client.CallService(ctx, "counter", "counter.snapshot", SnapshotRequest{}, &s)
		var ce *protocol.ServiceError
		if errors.As(err, &ce) {
			return s, modkit.Error{Status: ce.Status, Code: ce.Code, Msg: ce.Msg}
		}
		return s, err
	}
	read := modkit.WithResult[MirrorSnapshot](modkit.Command{
		Command: protocol.Command{Path: "mirror.read", Summary: "Read the local count", HTTP: &protocol.HTTPRoute{Method: "GET", Path: "/api/mirror"}},
		Handler: func(ctx context.Context, _ modkit.Request) (any, error) {
			<-ready
			if db == nil {
				return nil, modkit.ErrCoreNotReady
			}
			var s MirrorSnapshot
			err := db.QueryRowContext(ctx, "SELECT total FROM mirror").Scan(&s.Count)
			return s, err
		},
	})
	query := modkit.WithResult[MirrorSnapshot](modkit.Command{
		Command: protocol.Command{Path: "mirror.live", Summary: "Query the counter service", HTTP: &protocol.HTTPRoute{Method: "GET", Path: "/api/mirror/live"}},
		Handler: func(ctx context.Context, _ modkit.Request) (any, error) { return live(ctx) },
	})
	m := &modkit.Module{Name: "mirror", Version: "1.0.0", Commands: []modkit.Command{read, query},
		Manifest: func() protocol.Manifest {
			return protocol.Manifest{Exec: "mirror", API: protocol.API{Groups: []protocol.Group{{Path: "mirror", Summary: "Follow a counter"}}},
				Requires: protocol.Requires{Modules: map[string]string{"counter": ">=1.0.0"}},
				Events:   []string{added}, Permissions: []string{"events.read", "events.subscribe:" + added, "services.call:counter:counter.snapshot"},
			}
		},
	}
	modkit.Main(m, func(ctx context.Context, env modkit.Env) error {
		var err error
		client = env.Core.(*modkit.Client)
		db, err = modkit.OpenDB(filepath.Join(env.Workdir, "mirror.db"), migrations, ".")
		close(ready)
		if err != nil {
			return err
		}
		// Main exits after draining HTTP handlers that still need the database.
		return follow(ctx, db, client, live)
	})
}

func follow(ctx context.Context, db *sql.DB, core modkit.Core, live func(context.Context) (MirrorSnapshot, error)) error {
	var total, cursor int64
	load := func() (int64, error) {
		err := db.QueryRowContext(ctx, "SELECT total,cursor FROM mirror").Scan(&total, &cursor)
		return cursor, err
	}
	handle := func(e protocol.Event) error {
		id, err := strconv.ParseInt(e.ID, 10, 64)
		if err != nil || id <= 0 || e.Version != 1 {
			return errors.New("invalid increment")
		}
		// Consecutive IDs make the count the highest applied ID, even after a snapshot.
		total = max(total, id)
		return nil
	}
	save := func(seq int64) error {
		_, err := db.ExecContext(ctx, "UPDATE mirror SET total=?,cursor=?", total, seq)
		return err
	}
	expired := func() error {
		s, err := live(ctx)
		if err == nil {
			total = s.Count
		}
		return err
	}
	return modkit.FollowEvents(ctx, core, []string{added}, load, handle, save, expired)
}
