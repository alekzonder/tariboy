// Package service checks session access and delivers durable events.
package service

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/events"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func Denied() error {
	return &rpckit.Error{Code: -32003, Message: "access denied or service unavailable"}
}

// Checked ties pending work to this launch and withholds results after revocation.
func Checked(ctx, lifetime context.Context, allowed func(context.Context) bool, invoke func(context.Context) (any, error)) (any, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(lifetime, cancel)
	defer stop()
	if lifetime.Err() != nil || !allowed(ctx) {
		return nil, Denied()
	}
	result, err := invoke(ctx)
	if lifetime.Err() != nil || !allowed(ctx) {
		return nil, Denied()
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return result, err
}

type Subscription struct {
	Bus       *events.Bus
	Consumer  string
	Names     []string
	Current   func() bool
	Available func(string) bool
	Deliver   func(context.Context, moduleproto.Event) error
}

// Start registers the cursor before returning so the first event cannot be lost.
func (s Subscription) Start(ctx context.Context) {
	hints, stop := s.Bus.Subscribe()
	batch, err := s.Bus.Replay(ctx, s.Consumer)
	go func() {
		defer func() { stop() }()
		for ctx.Err() == nil {
			if err == nil {
				err = s.drain(ctx, batch)
			}
			switch {
			case err != nil:
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Second):
				}
			case len(batch) == 0:
				select {
				case <-ctx.Done():
					return
				case _, ok := <-hints:
					if !ok {
						stop()
						hints, stop = s.Bus.Subscribe()
					}
				}
			}
			batch, err = s.Bus.Replay(ctx, s.Consumer)
		}
	}()
}

func (s Subscription) drain(ctx context.Context, batch []events.Event) error {
	for _, e := range batch {
		if !s.Current() {
			return Denied()
		}
		if e.Reset || slices.Contains(s.Names, e.Name) && (s.Available == nil || s.Available(e.Name)) {
			event := moduleproto.Event{ID: strconv.FormatInt(e.ID, 10), Name: e.Name, Data: e.Data, Reset: e.Reset}
			if err := s.Deliver(ctx, event); err != nil {
				return err
			}
			if !s.Current() {
				return Denied()
			}
		}
		if err := s.Bus.Ack(ctx, s.Consumer, e.ID); err != nil {
			return err
		}
	}
	return nil
}
