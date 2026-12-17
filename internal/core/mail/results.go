package mail

import "github.com/alekzonder/tariboy/internal/mailproto"

type (
	Letter             = mailproto.Letter
	MailUnread         = mailproto.MailUnread
	SenderCount        = mailproto.SenderCount
	MailList           = mailproto.MailList
	MailThread         = mailproto.MailThread
	MailSendResult     = mailproto.MailSendResult
	MailReplyResult    = mailproto.MailReplyResult
	MailCloseResult    = mailproto.MailCloseResult
	MailCloseAllResult = mailproto.MailCloseAllResult
	MailReadResult     = mailproto.MailReadResult
	MailRequeueResult  = mailproto.MailRequeueResult
	MailClearResult    = mailproto.MailClearResult
	MailInstantResult  = mailproto.MailInstantResult
)

// ListBox returns the MailList of one mailbox view.
func (m *Mail) ListBox(box, as string, limit int, before string) (MailList, error) {
	letters, next, err := m.List(box, as, limit, before)
	if err != nil {
		return MailList{}, err
	}
	return MailList{Box: box, As: as, Letters: letters, Count: len(letters), NextBefore: next}, nil
}

// Thread returns the MailThread of letter id as seen by as.
func (m *Mail) Thread(as, id string) (MailThread, error) {
	l, reply, err := m.Show(as, id)
	if err != nil {
		return MailThread{}, err
	}
	return MailThread{Letter: l, Reply: reply}, nil
}
