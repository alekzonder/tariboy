package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/alekzonder/tariboy/sdk/modkit"
	"github.com/alekzonder/tariboy/sdk/protocol"
)

var gates, version string

type dropReceipt struct {
	modkit.Core
	seq int64
}

func (d *dropReceipt) PublishEvent(ctx context.Context, req protocol.PublishEventRequest) (protocol.PublishEventResponse, error) {
	core := d.Core.(modkit.EventPublisher)
	if d.seq == 0 {
		foreign := req
		foreign.Type = "module.mirror.added"
		_, err := core.PublishEvent(ctx, foreign)
		var denied *protocol.ServiceError
		if !errors.As(err, &denied) || denied.Status != 403 {
			return protocol.PublishEventResponse{}, errors.New("expected foreign event denial")
		}
	}
	r, err := core.PublishEvent(ctx, req)
	if err != nil {
		return r, err
	}
	if d.seq == 0 {
		d.seq = r.Seq
		return protocol.PublishEventResponse{}, errors.New("lost acknowledgement")
	}
	if d.seq == r.Seq {
		err = os.WriteFile(filepath.Join(gates, "retried"), nil, 0600)
	}
	return r, err
}

func main() {
	m, start := counter()
	m.Version = version
	if version == "1.2.0" {
		m.Services[0].Public = false
	}
	snapshot := m.Services[0].Handler
	m.Services[0].Handler = func(ctx context.Context, body json.RawMessage) (any, error) {
		for {
			if _, err := os.Stat(filepath.Join(gates, "block")); os.IsNotExist(err) {
				return snapshot(ctx, body)
			}
			if err := os.WriteFile(filepath.Join(gates, "accepted"), nil, 0600); err != nil {
				return nil, err
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	modkit.Main(m, func(ctx context.Context, env modkit.Env) error {
		env.Core = &dropReceipt{Core: env.Core}
		err := start(ctx, env)
		if err == nil {
			err = os.WriteFile(filepath.Join(gates, "stopping"), nil, 0600)
		}
		return err
	})
}
