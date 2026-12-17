package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"

	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func main() {
	var registry rpckit.Registry
	if err := rpckit.Register(&registry, "messages.ping", func(context.Context, struct{}) (string, error) {
		return "pong", nil
	}); err != nil {
		log.Fatal(err)
	}
	if err := rpckit.Register(&registry, moduleproto.EventMethod, greet); err != nil {
		log.Fatal(err)
	}
	if err := moduleproto.Serve(context.Background(), "echo", "1.0", &registry); err != nil {
		log.Fatal(err)
	}
}

func greet(ctx context.Context, event moduleproto.Event) (moduleproto.Ack, error) {
	return deliver(ctx, rpckit.PeerFromContext(ctx), event)
}

func deliver(ctx context.Context, client moduleproto.Client, event moduleproto.Event) (moduleproto.Ack, error) {
	if event.ID == "" {
		return moduleproto.Ack{}, errors.New("missing event ID")
	}
	ack := moduleproto.Ack{ID: event.ID}
	if event.Reset {
		return ack, nil
	}
	var agent struct {
		Name string `json:"name"`
	}
	if event.Name != "core.agent.created" || json.Unmarshal(event.Data, &agent) != nil || agent.Name == "" {
		return moduleproto.Ack{}, errors.New("invalid agent event")
	}
	err := client.Call(ctx, "core.mail.send", map[string]any{
		"to":   []string{"agent:" + agent.Name},
		"text": "Hello, " + agent.Name + "!",
		"key":  event.ID,
	}, nil)
	// A recipient removed before replay cannot receive this greeting.
	var rpcErr *rpckit.Error
	if err != nil && !(errors.As(err, &rpcErr) && rpcErr.Code == moduleproto.MailboxUnavailable) {
		return moduleproto.Ack{}, err
	}
	return ack, nil
}
