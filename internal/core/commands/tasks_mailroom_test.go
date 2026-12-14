package commands

import (
	"context"
	"database/sql"

	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
)

// positionMailroom is the Mailroom of the task services these tests serve
// without a core: the core's position is 0 and every queue address is
// taken, so a trigger and a queue can be created; every other mail call finds
// the core not listening, as before a module API serves.
type positionMailroom struct{}

func (positionMailroom) SendMail(context.Context, modproto.MailSendRequest) (modproto.MailSendResponse, error) {
	return modproto.MailSendResponse{}, modkit.ErrCoreNotReady
}

func (positionMailroom) CloseMail(context.Context, modproto.MailCloseRequest) (int, error) {
	return 0, modkit.ErrCoreNotReady
}

func (positionMailroom) Letters(context.Context, modproto.MailLettersQuery) ([]modproto.Letter, error) {
	return nil, modkit.ErrCoreNotReady
}

func (positionMailroom) SetMailAddresses(context.Context, []string) error { return nil }

func (positionMailroom) AddMailAddress(context.Context, string) error { return nil }

func (positionMailroom) MailPosition(context.Context) (int64, error) { return 0, nil }

// withPosition sets a positionMailroom on svc and returns svc.
func withPosition(svc *tasks.Service, db *sql.DB) *tasks.Service {
	svc.SetMailroom(positionMailroom{})
	svc.SetAgentSource(storetest.AgentSource(db))
	return svc
}
