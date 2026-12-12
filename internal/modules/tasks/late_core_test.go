package tasksmodule

import (
	"context"
	"errors"
	"testing"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
)

// boundCore is the core a bound lateCore passes its calls to.
type boundCore struct {
	modkit.Core
	sent []modproto.MailSendRequest
}

func (c *boundCore) SendMail(_ context.Context, req modproto.MailSendRequest) (modproto.MailSendResponse, error) {
	c.sent = append(c.sent, req)
	return modproto.MailSendResponse{Letters: []modproto.Letter{{ID: "m-1"}}}, nil
}

func (c *boundCore) CloseMail(context.Context, modproto.MailCloseRequest) (int, error) { return 2, nil }

func (c *boundCore) Letters(context.Context, modproto.MailLettersQuery) ([]modproto.Letter, error) {
	return []modproto.Letter{{ID: "m-1"}}, nil
}

// Before bind every call fails with ErrCoreNotReady, which callers treat as
// an unreachable core; after bind the calls reach the bound core.
func TestLateCoreBeforeAndAfterBind(t *testing.T) {
	t.Parallel()
	var late lateCore
	var _ tasks.Mailroom = &late
	ctx := context.Background()
	_, sendErr := late.SendMail(ctx, modproto.MailSendRequest{To: "agent:a"})
	_, closeErr := late.CloseMail(ctx, modproto.MailCloseRequest{IDs: []string{"m-1"}})
	_, readErr := late.Letters(ctx, modproto.MailLettersQuery{To: "agent:a"})
	setErr := late.SetMailAddresses(ctx, []string{"queue:A"})
	addErr := late.AddMailAddress(ctx, "queue:A")
	_, positionErr := late.MailPosition(ctx)
	for _, err := range []error{sendErr, closeErr, readErr, setErr, addErr, positionErr} {
		if !errors.Is(err, modkit.ErrCoreNotReady) || !modkit.IsUnreachable(err) {
			t.Fatalf("call before bind = %v, want ErrCoreNotReady", err)
		}
	}
	core := &boundCore{}
	late.bind(core)
	res, err := late.SendMail(ctx, modproto.MailSendRequest{To: "agent:a"})
	if err != nil || len(res.Letters) != 1 || len(core.sent) != 1 {
		t.Fatalf("send after bind = %+v, %v (sent %v)", res, err, core.sent)
	}
	if n, err := late.CloseMail(ctx, modproto.MailCloseRequest{IDs: []string{"m-1"}}); n != 2 || err != nil {
		t.Fatalf("close after bind = %d, %v", n, err)
	}
	if letters, err := late.Letters(ctx, modproto.MailLettersQuery{To: "agent:a"}); len(letters) != 1 || err != nil {
		t.Fatalf("letters after bind = %v, %v", letters, err)
	}
}
