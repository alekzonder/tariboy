package main

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/alekzonder/tariboy/next/modules/tasks/internal/store"
	"github.com/alekzonder/tariboy/next/modules/tasks/internal/taskerr"
)

func actor(c moduleproto.Caller) (store.Actor, error) {
	if c.Kind == "operator" && c.Name == "local" {
		return store.Actor{Operator: true}, nil
	}
	if c.Kind == "agent" && c.Name != "" && c.Instance != "" && c.Iteration != "" {
		return store.Actor{Name: c.Name, Instance: c.Instance}, nil
	}
	return store.Actor{}, store.ErrForbidden
}

func decode(action string, raw json.RawMessage) (store.Input, error) {
	var in store.Input
	for _, b := range manifest.Commands {
		if b.Name != action {
			continue
		}
		if _, err := b.Command.ValidateParams(raw); err != nil {
			return in, taskerr.Invalid(err.Error(), "Run ttasks "+action+" --help for usage.")
		}
		return in, json.Unmarshal(raw, &in)
	}
	return in, errors.New("unknown action")
}

func snapshot(ctx context.Context, client moduleproto.Client, name string) (moduleproto.AgentSnapshot, error) {
	var snap moduleproto.AgentSnapshot
	if name == "" {
		return snap, taskerr.Invalid("agent login required", "Use ttasks goal AGENT as an operator.")
	}
	err := client.Call(ctx, "core.agent.snapshot", map[string]string{"name": name}, &snap)
	if e, ok := errors.AsType[*rpckit.Error](err); ok && e.Code == moduleproto.MailboxUnavailable {
		return snap, store.ErrUnknownAgent
	}
	if err == nil && (snap.Instance == "" || snap.Name != name) {
		err = errors.New("invalid agent snapshot")
	}
	return snap, err
}

func (s *server) invoke(ctx context.Context, action string, call moduleproto.Invocation) (any, error) {
	a, err := actor(call.Caller)
	if err != nil {
		return nil, err
	}
	in, err := decode(action, call.Params)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var result any
	switch action {
	case "goal", "pin", "reset":
		if !a.Operator {
			if action != "goal" || in.Agent != "" && in.Agent != a.Name {
				return nil, store.ErrForbidden
			}
			in.Agent = a.Name
		}
		client := rpckit.PeerFromContext(ctx)
		snap, err := snapshot(ctx, client, in.Agent)
		if err != nil {
			return nil, err
		}
		if !a.Operator && (snap.Instance != a.Instance || !snap.Active || snap.LatestID != call.Caller.Iteration) {
			return nil, store.ErrForbidden
		}
		result, err = s.goal(ctx, client, snap, action, in.Key, call.Caller.Iteration)
		if err != nil {
			return nil, err
		}
	case "show", "list", "queues", "comments":
		return s.Do(ctx, a, action, in)
	default:
		result, err = s.Do(ctx, a, action, in)
		if err == nil {
			s.invalidate()
		}
	}
	if err == nil && action != "goal" {
		s.wake()
	}
	return result, err
}

func (s *server) wake() {
	select {
	case s.changed <- struct{}{}:
	default:
	}
}
