package service

import (
	"context"
	"database/sql"
	"errors"
	"testing"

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
	ctx := t.Context()
	s, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	b, err := events.Open(s.DB, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	var calls []moduleproto.Event
	var reg rpckit.Registry
	err = rpckit.Register(&reg, moduleproto.EventMethod, func(_ context.Context, e moduleproto.Event) (moduleproto.Ack, error) {
		calls = append(calls, e)
		if len(calls) == 1 {
			return moduleproto.Ack{}, errors.New("retry")
		}
		return moduleproto.Ack{ID: e.ID}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	current := true
	sub := Subscription{Bus: b, Consumer: "module:test", Names: []string{"core.agent.created"}, Current: func() bool { return current }, Client: &reg}
	drain := func() error {
		batch, err := b.Replay(ctx, sub.Consumer)
		if err != nil {
			return err
		}
		return sub.drain(ctx, batch)
	}
	appendEvent := func(name string) {
		if err := s.Update(ctx, func(tx *sql.Tx) error { _, err := b.Append(ctx, tx, name, 1); return err }); err != nil {
			t.Fatal(err)
		}
	}
	if err := drain(); err != nil {
		t.Fatal(err)
	}
	appendEvent("private")
	appendEvent("core.agent.created")
	if drain() == nil {
		t.Fatal("missing failure")
	}
	if err := drain(); err != nil || len(calls) != 2 || calls[0].Name != "core.agent.created" || calls[0].ID != calls[1].ID {
		t.Fatal(calls, err)
	}
	for range 3 {
		appendEvent("private")
	}
	if err := drain(); err != nil || len(calls) != 3 || !calls[2].Reset {
		t.Fatal(calls, err)
	}
	appendEvent("core.agent.created")
	current = false
	if drain() == nil || len(calls) != 3 {
		t.Fatal("delivered after revoke")
	}
	current = true
	if err := drain(); err != nil || len(calls) != 4 || calls[3].Reset {
		t.Fatal(calls, err)
	}
}
