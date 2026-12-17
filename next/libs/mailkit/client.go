package mailkit

import "context"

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
