package mailkit

import (
	"context"
	"errors"
)

// Caller is implemented by the host's authenticated RPC client.
type Caller interface {
	Call(ctx context.Context, method string, params, result any) error
}

type Client struct{ RPC Caller }

func (c Client) Send(ctx context.Context, p SendParams) ([]Letter, error) {
	var out []Letter
	err := c.RPC.Call(ctx, "core.mail.send", p, &out)
	return out, err
}

func (c Client) Reply(ctx context.Context, p ReplyParams) (Letter, error) {
	var out Letter
	err := c.RPC.Call(ctx, "core.mail.reply", p, &out)
	return out, err
}

func (c Client) List(ctx context.Context, p ListParams) ([]Letter, error) {
	var out []Letter
	err := c.RPC.Call(ctx, "core.mail.list", p, &out)
	return out, err
}

func (c Client) Read(ctx context.Context, id int64) (Letter, error) {
	var out Letter
	err := c.RPC.Call(ctx, "core.mail.read", ReadParams{ID: id}, &out)
	return out, err
}

type CurrentParams struct {
	After int64 `json:"after,omitempty"`
}

func (c Client) Current(ctx context.Context) ([]Letter, error) {
	letters := []Letter{}
	var p CurrentParams
	for {
		var page []Letter
		if err := c.RPC.Call(ctx, "core.mail.current", p, &page); err != nil {
			return nil, err
		}
		if len(page) == 0 {
			return letters, nil
		}
		for i := range page {
			if page[i].ID <= p.After {
				return nil, errors.New("core.mail.current returned non-increasing letter IDs")
			}
			p.After = page[i].ID
		}
		letters = append(letters, page...)
	}
}

func (c Client) Ack(ctx context.Context, id int64) (Letter, error) {
	var out Letter
	err := c.RPC.Call(ctx, "core.mail.ack", ReadParams{ID: id}, &out)
	return out, err
}
