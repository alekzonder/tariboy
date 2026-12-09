package tasks

import (
	"context"
	"errors"
	"time"

	"github.com/alekzonder/tariboy/internal/modproto"
)

// Mailroom is the mail service of the core as Tasks uses it. modkit.Core
// satisfies it. The address calls register the queues (queue:<prefix>) as
// addresses of the module; MailPosition is the highest letter seq the core
// has written.
type Mailroom interface {
	SendMail(ctx context.Context, req modproto.MailSendRequest) (modproto.MailSendResponse, error)
	CloseMail(ctx context.Context, req modproto.MailCloseRequest) (int, error)
	Letters(ctx context.Context, q modproto.MailLettersQuery) ([]modproto.Letter, error)
	SetMailAddresses(ctx context.Context, addresses []string) error
	AddMailAddress(ctx context.Context, address string) error
	MailPosition(ctx context.Context) (int64, error)
}

// What the service knows about an error of a Mailroom call it learns by
// behaviour, not by type, so internal/tasks does not import the module SDK:
// modkit's errors implement these methods.
type (
	// unreachableError is an error of a call that may not have reached the
	// core; CoreUnreachable is true when it did not.
	unreachableError interface{ CoreUnreachable() bool }
	// coreAnswerError is an answer of the core; CoreMessage is its message.
	coreAnswerError interface{ CoreMessage() string }
)

// MailUnreachable reports whether a Mailroom call failed with err without
// reaching the core: the core is not listening yet, or is down. A call the
// caller cancelled is not unreachable.
func MailUnreachable(err error) bool {
	var u unreachableError
	return errors.As(err, &u) && u.CoreUnreachable() && !errors.Is(err, context.Canceled)
}

// mailErrorText is the message of an answer of the core, or the error.
func mailErrorText(err error) string {
	var a coreAnswerError
	if errors.As(err, &a) && a.CoreMessage() != "" {
		return a.CoreMessage()
	}
	return err.Error()
}

// errNoMailroom is the error of every call of a service with no Mailroom
// set: a core not ready yet.
var errNoMailroom error = noMailroomError{}

type noMailroomError struct{}

func (noMailroomError) Error() string         { return "core is not ready: no mailroom set" }
func (noMailroomError) CoreUnreachable() bool { return true }

// MailCallTimeout bounds one call to the Mailroom, as the module API client
// bounds a call: a worker on a ticker never waits longer on a hung core.
const MailCallTimeout = 30 * time.Second

// EagerCloseTimeout bounds the by-id closes a command runs right after its
// commit, all of them together: the command waits for them before it
// returns, and the notification worker runs whatever they leave.
const EagerCloseTimeout = 5 * time.Second

// eagerCloseTimeout is EagerCloseTimeout; a test shortens it.
var eagerCloseTimeout = EagerCloseTimeout

// MailContext is ctx bounded by MailCallTimeout, for one Mailroom call.
func MailContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, MailCallTimeout)
}
