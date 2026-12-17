// Package mailproto defines the shared mailbox responses.
package mailproto

// Letter is one row of the mail table. The JSON field names are the fixed
// Letter JSON every API route, tool route and `tmail --json` returns.
//
// On Send, To may hold several principals separated by commas, and NeedsReply
// selects a request (true) or a notice (false). Deadline accepts a Go duration
// such as 5m or an RFC 3339 time and is stored as the absolute time.
type Letter struct {
	ID                  string         `json:"id"`
	Seq                 int64          `json:"seq"`
	From                string         `json:"from"`
	To                  string         `json:"to"`
	Subject             string         `json:"subject"`
	Body                string         `json:"body"`
	Kind                string         `json:"kind"`
	Data                map[string]any `json:"data"`
	NeedsReply          bool           `json:"needs_reply"`
	InReplyTo           string         `json:"in_reply_to"`
	Deadline            string         `json:"deadline"`
	CreatedAt           string         `json:"created_at"`
	ReadAt              string         `json:"read_at"`
	AnsweredAt          string         `json:"answered_at"`
	AnswerID            string         `json:"answer_id"`
	CloseNote           string         `json:"close_note"`
	Attempts            int            `json:"attempts"`
	DeadAt              string         `json:"dead_at"`
	DeadReason          string         `json:"dead_reason"`
	ProducedInIteration string         `json:"produced_in_iteration"`
	// Instant asks for delivery into the recipient's running iteration at the
	// next tool call. InstantState is one of the Instant* states, "" without
	// the flag; InstantIteration and InstantAt are the iteration and the time
	// of the delivery or of the prompt render.
	Instant          bool   `json:"instant"`
	InstantState     string `json:"instant_state"`
	InstantIteration string `json:"instant_iteration"`
	InstantAt        string `json:"instant_at"`
	// IdempotencyKey is the producer retry guard, unique per recipient. It is
	// not part of the Letter JSON.
	IdempotencyKey string `json:"-"`
}

// Open reports whether the letter is still in its recipient's inbox.
func (l Letter) Open() bool { return l.AnsweredAt == "" && l.DeadAt == "" }

// MailUnread counts the open letters of one principal: Unread is the open
// letters not read yet, and BySender groups every open letter by sender and
// kind, which is what the Desktop badges count.
type MailUnread struct {
	As       string        `json:"as"`
	Open     int           `json:"open"`
	Unread   int           `json:"unread"`
	BySender []SenderCount `json:"by_sender"`
}

// SenderCount is one group of Unread.BySender.
type SenderCount struct {
	Sender string `json:"sender"`
	Kind   string `json:"kind"`
	Count  int    `json:"count"`
}

// Results of the mail operations. The operator commands and the agent tool
// routes return the same shapes, so `tmail --json` reads one format in both
// modes; the names are the OpenAPI component names.

// MailList is one mailbox view (mail.ls, tool inbox/sent/archive).
// NextBefore is the before value of the next page, or "" after the last one.
type MailList struct {
	Box        string   `json:"box"`
	As         string   `json:"as"`
	Letters    []Letter `json:"letters"`
	Count      int      `json:"count"`
	NextBefore string   `json:"next_before"`
}

// MailThread is one letter and its reply, if any (mail.show).
type MailThread struct {
	Letter Letter  `json:"letter"`
	Reply  *Letter `json:"reply,omitempty"`
}

// MailSendResult is the letters one send wrote, one per recipient (mail.send).
type MailSendResult struct {
	Letters []Letter `json:"letters"`
}

// MailReplyResult is the reply and whether it closed the letter (mail.reply).
type MailReplyResult struct {
	Letter Letter `json:"letter"`
	Closed bool   `json:"closed"`
}

// MailCloseResult is the archived letter (mail.close).
type MailCloseResult struct {
	Letter Letter `json:"letter"`
}

// MailCloseAllResult counts the open letters archived at once (mail.close_all).
type MailCloseAllResult struct {
	Closed int `json:"closed"`
}

// MailReadResult counts the notices a read closed and the letters read for
// the first time (mail.read).
type MailReadResult struct {
	ClosedNotices int `json:"closed_notices"`
	Read          int `json:"read"`
}

// MailRequeueResult is the letter back in the inbox (mail.requeue).
type MailRequeueResult struct {
	Letter Letter `json:"letter"`
}

// MailClearResult counts the open letters a clear deleted (agent.mail.clear).
type MailClearResult struct {
	Deleted int `json:"deleted"`
}

// MailInstantResult is what the tool route /tools/mail/instant returns: the
// instant letters it delivered and the text block a hook prints.
type MailInstantResult struct {
	IDs  []string `json:"ids"`
	Text string   `json:"text"`
}
