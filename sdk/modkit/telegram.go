package modkit

import (
	"context"
	"time"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// TelegramCommand preserves the bot's 20-second timeout and 4 MiB reply limit.
func (c *Client) TelegramCommand(ctx context.Context, req modproto.TelegramCommand, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	resp, err := c.postNoRedirect(ctx, "telegram/command", req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return decodeBoundedReply(ctx, resp, out, 4<<20)
}
