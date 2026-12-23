package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/next/libs/mailkit"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/alekzonder/tariboy/next/modules/tasks/internal/store"
)

func (s *server) event(ctx context.Context, e moduleproto.Event) (moduleproto.Ack, error) {
	if e.ID == "" {
		return moduleproto.Ack{}, errors.New("missing event ID")
	}
	// Always use the current snapshot, including after a cursor reset or old replay.
	if err := s.reconcile(ctx, rpckit.PeerFromContext(ctx), "observe"); err != nil {
		return moduleproto.Ack{}, err
	}
	s.wake()
	return moduleproto.Ack{ID: e.ID}, nil
}

func (s *server) run(ctx context.Context, client moduleproto.Client) {
	retry := time.NewTicker(10 * time.Second)
	defer retry.Stop()
	action := "sync"
	failed := map[string]bool{}
	for ctx.Err() == nil {
		if err := s.reconcile(ctx, client, action); err != nil && ctx.Err() == nil {
			log.Printf("task reconciliation: %v", err)
		}
		pending, err := s.Pending(ctx)
		if err != nil {
			log.Printf("read task outbox: %v", err)
		}
		for _, d := range pending {
			if ctx.Err() != nil {
				return
			}
			if failed[d.ID] {
				continue
			}
			if err := s.deliver(ctx, client, d); err != nil {
				failed[d.ID] = true
				log.Printf("retry %s %s: %v", d.Kind, d.ID, err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-retry.C:
			action = "sync"
			clear(failed)
		case <-s.changed:
			action = "changed"
		}
	}
}

func (s *server) reconcile(ctx context.Context, client moduleproto.Client, action string) error {
	agents, err := s.Agents(ctx)
	if err != nil {
		return err
	}
	var first error
	for _, a := range agents {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		s.mu.Lock()
		snap, err := snapshot(ctx, client, a.Name)
		if errors.Is(err, store.ErrUnknownAgent) || err == nil && snap.Instance != a.Instance {
			err = s.Remove(ctx, a)
		} else if err == nil {
			_, err = goal(ctx, s.Store, client, snap, action, "", "")
		}
		s.mu.Unlock()
		if err != nil && first == nil {
			first = fmt.Errorf("agent %s: %w", a.Name, err)
		}
	}
	return first
}

func (s *server) deliver(ctx context.Context, client moduleproto.Client, d store.Delivery) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	valid, err := s.Valid(ctx, d)
	if err != nil {
		return err
	}
	switch {
	case !valid:
		// Revoked access or a superseded wait cycle invalidates this pending notice.
	case d.Kind == "event":
		err = client.Call(ctx, "core.event.publish", map[string]any{"name": strings.TrimPrefix(d.Subject, "tasks."), "data": json.RawMessage(d.Text)}, nil)
	default:
		to := "operator:local"
		if d.Name != "" {
			to = "agent:" + d.Name
		}
		mail := mailkit.Client{RPC: client}
		p := mailkit.SendParams{To: []string{to}, IfInstance: d.Instance, Key: d.ID, Notice: true, Subject: d.Subject, Text: d.Text}
		_, err = mail.Send(ctx, p)
		// Retry only after an explicit size rejection, preserving the delivery key.
		if rpcErr, ok := errors.AsType[*rpckit.Error](err); ok && d.Kind == "mention" {
			var limits struct {
				Size int `json:"max_message_size"`
			}
			if json.Unmarshal(rpcErr.Data, &limits) == nil && limits.Size >= 64 {
				p.Subject, p.Text = d.FitMention(limits.Size)
				_, err = mail.Send(ctx, p)
			}
		}
	}
	if err != nil {
		return err
	}
	return s.Ack(ctx, d.ID)
}
