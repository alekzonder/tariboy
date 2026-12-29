package service

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/events"
	"github.com/alekzonder/tariboy/next/core/internal/storage"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestRevocation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	allowed := true
	check := func(context.Context) bool { return allowed }
	result, err := Checked(t.Context(), ctx, check, func(context.Context) (any, error) {
		allowed = false
		return "secret", nil
	})
	if err == nil || result != nil {
		t.Fatal(result, err)
	}
	if _, err := Checked(t.Context(), ctx, check, func(context.Context) (any, error) {
		t.Fatal("invoked without grant")
		return nil, nil
	}); err == nil {
		t.Fatal("denied call succeeded")
	}
	allowed = true
	_, err = Checked(t.Context(), ctx, check, func(run context.Context) (any, error) {
		cancel()
		<-run.Done()
		return "stale", nil
	})
	if err == nil {
		t.Fatal("revoked session still accessible")
	}
}

func TestDelivery(t *testing.T) {
	synctest.Test(t, testDelivery)
}

func testDelivery(t *testing.T) {
	ctx := t.Context()
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	bus, err := events.Open(store.DB, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer bus.Close()
	const name = "core.agent.created"
	send := func(name string) events.Event {
		t.Helper()
		var event events.Event
		if err := store.Update(ctx, func(tx *sql.Tx) error {
			var err error
			event, err = bus.Append(ctx, tx, name, 1)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		bus.Notify(event)
		return event
	}
	var reg rpckit.Registry
	var calls []moduleproto.Event
	resume := make(chan struct{})
	err = rpckit.Register(&reg, moduleproto.EventMethod, func(ctx context.Context, e moduleproto.Event) (moduleproto.Ack, error) {
		calls = append(calls, e)
		switch len(calls) {
		case 1:
			return moduleproto.Ack{}, errors.New("retry")
		case 2:
			select {
			case <-resume:
			case <-ctx.Done():
				return moduleproto.Ack{}, ctx.Err()
			}
		}
		return moduleproto.Ack{ID: e.ID}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	life, cancel := context.WithCancel(ctx)
	defer cancel()
	var revoked atomic.Bool
	sub := Subscription{Bus: bus, Consumer: "module:test", Names: []string{name}, Current: func() bool { return !revoked.Load() }, Deliver: func(ctx context.Context, e moduleproto.Event) error { return moduleproto.Deliver(ctx, &reg, e) }}
	sub.Start(life)
	send("private")
	send(name)
	synctest.Wait()
	time.Sleep(time.Second)
	synctest.Wait()
	if len(calls) != 2 || calls[0].ID != calls[1].ID || calls[0].Name != name {
		t.Fatal("expected redelivery", calls)
	}
	// Exhaust the live hint queue and prune history while the recipient is blocked.
	for range 100 {
		bus.Notify(events.Event{})
	}
	for range 3 {
		send("private")
	}
	close(resume)
	synctest.Wait()
	if len(calls) != 3 || !calls[2].Reset {
		t.Fatal("expected reset", calls)
	}
	revoked.Store(true)
	next := send(name)
	synctest.Wait()
	if len(calls) != 3 {
		t.Fatal("delivered after revoke", calls)
	}
	revoked.Store(false)
	time.Sleep(time.Second)
	synctest.Wait()
	if len(calls) != 4 || calls[3].ID != strconv.FormatInt(next.ID, 10) || calls[3].Reset {
		t.Fatal("failed to resubscribe", calls)
	}
	cancel()
	synctest.Wait()
	send(name)
	synctest.Wait()
	if len(calls) != 4 {
		t.Fatal("delivery after cancellation", calls)
	}
}
