package tasks

import (
	"context"
	"time"

	"github.com/alekzonder/tariboy/internal/modproto"
)

// Mailroom is the mail service of the core as Tasks uses it. modkit.Core
// satisfies it.
type Mailroom interface {
	SendMail(ctx context.Context, req modproto.MailSendRequest) (modproto.MailSendResponse, error)
	CloseMail(ctx context.Context, req modproto.MailCloseRequest) (int, error)
	Letters(ctx context.Context, q modproto.MailLettersQuery) ([]modproto.Letter, error)
}

// MailCallTimeout bounds one call to the Mailroom, as the module API client
// bounds a call: a worker on a ticker never waits longer on a hung core.
const MailCallTimeout = 30 * time.Second

// MailContext is ctx bounded by MailCallTimeout, for one Mailroom call.
func MailContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, MailCallTimeout)
}
