package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"time"

	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func main() {
	var registry rpckit.Registry
	contract, err := registerServices(&registry)
	if err != nil {
		log.Fatal(err)
	}
	if len(os.Args) == 2 && os.Args[1] == "--api-contract" {
		if err := json.NewEncoder(os.Stdout).Encode(contract); err != nil {
			log.Fatal(err)
		}
		return
	}
	if err := contract.Register(&registry); err != nil {
		log.Fatal(err)
	}
	if err := moduleproto.RegisterOperations(&registry); err != nil {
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

type countParams struct {
	Steps   int `json:"steps"`
	DelayMS int `json:"delay_ms,omitempty"`
}
type countResult struct {
	Count int `json:"count"`
}

func count(ctx context.Context, p countParams) (countResult, error) {
	if p.Steps < 1 || p.Steps > 10000 || p.DelayMS < 0 || p.DelayMS > 60000 {
		return countResult{}, errors.New("invalid step count or delay")
	}
	for i := 1; i <= p.Steps; i++ {
		if p.DelayMS > 0 {
			select {
			case <-ctx.Done():
				return countResult{}, ctx.Err()
			case <-time.After(time.Duration(p.DelayMS) * time.Millisecond):
			}
		}
		if err := moduleproto.Report(ctx, "count", int64(i), int64(p.Steps)); err != nil {
			return countResult{}, err
		}
	}
	return countResult{Count: p.Steps}, nil
}
