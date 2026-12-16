package commands

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/registry"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// The operator mail commands (mailbox design §4). Every command acts as the
// principal in as, which defaults to the customer.

func requireMail(c *dispatch.Ctx) (*mail.Mail, error) {
	if c.Mail == nil {
		return nil, api.UserError{Status: http.StatusServiceUnavailable, Code: "unavailable", Msg: "mail is not available"}
	}
	return c.Mail, nil
}

// mailAs is the principal a command acts as: the as argument, or the customer.
func mailAs(c *dispatch.Ctx, p registry.Request) string {
	if as := p.Trimmed("as"); as != "" {
		return as
	}
	login := c.Operator
	if login == "" {
		login = modproto.DefaultCustomerLogin
	}
	return "user:" + login
}

var mailAsArg = registry.Arg{Name: "as", Flag: "as", Type: registry.String, Help: "principal to act as (default the customer)"}

// mailCommand builds one mail command whose handler gets the mail service and
// the principal it acts as. It serves HTTP only: `tariboy mail` is the tmail
// client, which calls these routes.
func mailCommand(path, summary, method, route string, args []registry.Arg, run func(*mail.Mail, string, registry.Request) (any, error)) dispatch.Command {
	return dispatch.Command{
		Path: path, Summary: summary, Args: append(args, mailAsArg), CLIHidden: true,
		HTTP: &registry.HTTPRoute{Method: method, Path: route},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			m, err := requireMail(c)
			if err != nil {
				return nil, err
			}
			return run(m, mailAs(c, p), p)
		},
	}
}

func mailCommands() []dispatch.Command {
	idArg := registry.Arg{Name: "id", Type: registry.String, Required: true, Help: "letter id"}
	return []dispatch.Command{
		registry.WithResult[mail.MailList](mailCommand("mail.ls", "List one mailbox: inbox, sent or archive", "GET", "/api/mail",
			[]registry.Arg{
				{Name: "box", Flag: "box", Type: registry.String, Default: mail.BoxInbox, Help: "inbox, sent or archive"},
				{Name: "limit", Flag: "limit", Type: registry.Int, Help: "most letters to return (default 100)"},
				{Name: "before", Flag: "before", Type: registry.String, Help: "cursor of the next page, from next_before"},
			},
			func(m *mail.Mail, as string, p registry.Request) (any, error) {
				box := p.Trimmed("box")
				if box == "" {
					box = mail.BoxInbox
				}
				return m.ListBox(box, as, p.Int("limit"), p.Trimmed("before"))
			})),
		registry.WithResult[mail.MailThread](mailCommand("mail.show", "Show one letter and its reply", "GET", "/api/mail/{id}",
			[]registry.Arg{idArg},
			func(m *mail.Mail, as string, p registry.Request) (any, error) {
				return m.Thread(as, p.Trimmed("id"))
			})),
		registry.WithResult[mail.MailSendResult](mailCommand("mail.send", "Send a letter: a request unless notice is set", "POST", "/api/mail",
			[]registry.Arg{
				{Name: "to", Flag: "to", Type: registry.String, Repeatable: true, Required: true, Help: "recipient principals, comma separated"},
				{Name: "subject", Flag: "subject", Type: registry.String, Help: "subject"},
				{Name: "text", Flag: "text", Type: registry.String, Help: "body"},
				{Name: "kind", Flag: "kind", Type: registry.String, Help: "kind (default message)"},
				{Name: "data", Flag: "data", Type: registry.JSONObject, Help: "structured data object"},
				{Name: "deadline", Flag: "deadline", Type: registry.String, Help: "reply deadline: a duration such as 5m or an RFC 3339 time"},
				{Name: "notice", Flag: "notice", Type: registry.Bool, Help: "send a notice that needs no reply"},
				{Name: "instant", Flag: "instant", Type: registry.Bool, Help: "deliver into the running iteration at its next tool call"},
			},
			func(m *mail.Mail, as string, p registry.Request) (any, error) {
				var data map[string]any
				if p.Has("data") {
					if err := p.Decode("data", &data); err != nil {
						return nil, api.UserError{Code: "invalid_argument", Msg: "data must be a JSON object"}
					}
				}
				letters, err := m.Send(mail.Letter{From: as, To: strings.Join(p.Strings("to"), ","),
					Subject: p.String("subject"), Body: p.String("text"), Kind: p.Trimmed("kind"),
					Data: data, Deadline: p.Trimmed("deadline"), NeedsReply: !p.Bool("notice"), Instant: p.Bool("instant")})
				if err != nil {
					return nil, err
				}
				return mail.MailSendResult{Letters: letters}, nil
			})),
		registry.WithResult[mail.MailReplyResult](mailCommand("mail.reply", "Reply to a letter, which closes it", "POST", "/api/mail/{id}/reply",
			[]registry.Arg{idArg,
				{Name: "text", Flag: "text", Type: registry.String, Required: true, Help: "reply body"},
				{Name: "ask", Flag: "ask", Type: registry.Bool, Help: "make the reply a request"},
				{Name: "instant", Flag: "instant", Type: registry.Bool, Help: "deliver into the running iteration at its next tool call"},
			},
			func(m *mail.Mail, as string, p registry.Request) (any, error) {
				// A reply as an agent is the operator writing on its behalf.
				reply, closed, err := m.Reply(mail.ReplyRequest{As: as, ID: p.Trimmed("id"), Text: p.String("text"),
					Ask: p.Bool("ask"), OnBehalf: strings.HasPrefix(as, "agent:"), Instant: p.Bool("instant")})
				if err != nil {
					return nil, err
				}
				return mail.MailReplyResult{Letter: reply, Closed: closed}, nil
			})),
		registry.WithResult[mail.MailCloseResult](mailCommand("mail.close", "Archive a letter without a reply", "POST", "/api/mail/{id}/close",
			[]registry.Arg{idArg, {Name: "note", Flag: "note", Type: registry.String, Help: "archive note"}},
			func(m *mail.Mail, as string, p registry.Request) (any, error) {
				l, err := m.Close(as, p.Trimmed("id"), p.String("note"))
				if err != nil {
					return nil, err
				}
				return mail.MailCloseResult{Letter: l}, nil
			})),
		registry.WithResult[mail.MailCloseAllResult](mailCommand("mail.close_all", "Archive every open letter without a reply", "POST", "/api/mail/close-all",
			[]registry.Arg{{Name: "note", Flag: "note", Type: registry.String, Help: "archive note"}},
			func(m *mail.Mail, as string, p registry.Request) (any, error) {
				n, err := m.CloseAll(as, p.String("note"))
				if err != nil {
					return nil, err
				}
				return mail.MailCloseAllResult{Closed: n}, nil
			})),
		registry.WithResult[mail.MailReadResult](mailCommand("mail.read", "Mark letters read; a read notice to an agent closes", "POST", "/api/mail/read",
			[]registry.Arg{{Name: "ids", Flag: "id", Type: registry.String, Repeatable: true, Required: true, Help: "letter ids"}},
			func(m *mail.Mail, as string, p registry.Request) (any, error) {
				closed, read, err := m.MarkRead(as, p.Strings("ids"))
				if err != nil {
					return nil, err
				}
				return mail.MailReadResult{ClosedNotices: closed, Read: read}, nil
			})),
		registry.WithResult[mail.MailRequeueResult](mailCommand("mail.requeue", "Return a dead letter to the inbox", "POST", "/api/mail/{id}/requeue",
			[]registry.Arg{idArg},
			func(m *mail.Mail, as string, p registry.Request) (any, error) {
				l, err := m.Requeue(as, p.Trimmed("id"))
				if err != nil {
					return nil, err
				}
				return mail.MailRequeueResult{Letter: l}, nil
			})),
		registry.WithResult[mail.MailUnread](mailCommand("mail.unread", "Count the open letters by sender and kind", "GET", "/api/mail/unread",
			nil,
			func(m *mail.Mail, as string, _ registry.Request) (any, error) {
				return m.Unread(as)
			})),
		registry.WithResult[mail.MailClearResult](dispatch.Command{
			Path:    "agent.mail.clear",
			Summary: "Delete the open letters in an agent's inbox",
			Args:    []registry.Arg{{Name: "name", Type: registry.String, Required: true, Help: "agent name"}},
			HTTP:    &registry.HTTPRoute{Method: "POST", Path: "/api/agents/{name}/mail/clear"},
			Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
				m, err := requireMail(c)
				if err != nil {
					return nil, err
				}
				a, err := getAgent(c, p.String("name"))
				if err != nil {
					return nil, err
				}
				n, err := m.ClearInbox(a.Name)
				if err != nil {
					return nil, err
				}
				return mail.MailClearResult{Deleted: n}, nil
			},
		}),
	}
}

// AgentMessagesBatch is an agent's letters per iteration after
// agent.messages.batch.
type AgentMessagesBatch struct {
	Name          string `json:"name"`
	MessagesBatch int    `json:"messages_batch"`
}

// AgentMessagesMaxQueue is an agent's open inbox cap after
// agent.messages.max-queue.
type AgentMessagesMaxQueue struct {
	Name             string `json:"name"`
	MessagesMaxQueue int    `json:"messages_max_queue"`
}

// AgentMailInstantSenders is the agents that may send an agent instant
// letters, after agent.messages.instant-senders. Null means not set: the lead
// of the agent's group may.
type AgentMailInstantSenders struct {
	Name               string   `json:"name"`
	MailInstantSenders []string `json:"mail_instant_senders" jsonschema_extras:"nullable=true"`
}

// agentMailInstantSenders reads or sets mail_instant_senders. senders sets
// the list (an empty list refuses every agent), reset clears it to not set,
// and neither reads it.
func agentMailInstantSenders() dispatch.Command {
	return registry.WithResult[AgentMailInstantSenders](dispatch.Command{
		Path:    "agent.messages.instant-senders",
		Summary: "Set the agents that may send an agent instant letters",
		Args: []registry.Arg{
			{Name: "name", Type: registry.String, Required: true, Help: "agent name"},
			{Name: "senders", Flag: "sender", Type: registry.String, Repeatable: true, Help: "an allowed agent:<name>; an empty value sets an empty list"},
			{Name: "reset", Flag: "reset", Type: registry.Bool, Help: "clear the list: the lead of the agent's group may send"},
		},
		HTTP: &registry.HTTPRoute{Method: "POST", Path: "/api/agents/{name}/messages/instant-senders"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			a, err := getAgent(c, p.String("name"))
			if err != nil {
				return nil, err
			}
			switch {
			case p.Bool("reset"):
				a.MailInstantSenders = nil
			case p.Has("senders"):
				senders, err := instantSenders(c, p.Strings("senders"))
				if err != nil {
					return nil, err
				}
				a.MailInstantSenders = senders
			default:
				return AgentMailInstantSenders{Name: a.Name, MailInstantSenders: a.MailInstantSenders}, nil
			}
			if err := agentStore(c).SetMailInstantSenders(a.Name, a.MailInstantSenders); err != nil {
				return nil, err
			}
			return AgentMailInstantSenders{Name: a.Name, MailInstantSenders: a.MailInstantSenders}, nil
		},
	})
}

// instantSenders validates a mail_instant_senders list: each value is an
// existing agent:<name>; empty values are dropped.
func instantSenders(c *dispatch.Ctx, values []string) ([]string, error) {
	out := []string{}
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		name, ok := strings.CutPrefix(v, "agent:")
		if !ok {
			return nil, api.UserError{Code: "bad_mail_instant_senders", Msg: fmt.Sprintf("instant sender %q is not an agent:<name> principal", v)}
		}
		if _, err := getAgent(c, name); err != nil {
			return nil, api.UserError{Code: "bad_mail_instant_senders", Msg: fmt.Sprintf("instant sender %q is not an existing agent", v)}
		}
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out, nil
}
