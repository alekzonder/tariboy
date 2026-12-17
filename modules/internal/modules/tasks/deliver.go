package tasksmodule

import (
	"context"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// deliver serves POST /deliver: a letter to queue:<prefix>, an address the
// module registered, which the core delivers in seq order. The task service
// applies the queue's triggers to it. An error answers 500 and the core
// delivers the letter again; applying it again creates nothing new.
func (m *Module) deliver(ctx context.Context, l modproto.Letter) error {
	if m.cfg.Letters == nil {
		return errUnavailable
	}
	return m.cfg.Letters.DeliverQueueLetter(ctx, l)
}
