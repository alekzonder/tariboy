package core

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/agent"
	"github.com/alekzonder/tariboy/next/core/internal/mail"
	"github.com/alekzonder/tariboy/next/core/internal/service"
	"github.com/alekzonder/tariboy/next/libs/mailkit"
	"github.com/doug-martin/goqu/v9"
)

const Operator = mail.Operator

// Mail is the trusted host API. Remote handlers must supply the authenticated
// sender themselves. A module or agent never chooses its own identity.
type Mail struct {
	r         *Runtime
	store     *mailkit.Store
	agentName string
}

func (m Mail) forIteration(name, id string) *Mail {
	m.agentName = name
	m.store = m.store.WithIteration(id)
	return &m
}

// Check the live grant in the same transaction as the mailbox operation.
func (m *Mail) checkCaller(ctx context.Context, tx *sql.Tx, as string) error {
	if m.agentName == "" {
		return mail.Check(ctx, tx, as)
	}
	caps, err := agent.LiveGrants(ctx, tx, m.agentName)
	if err != nil || !slices.Contains(caps, "mail") {
		return service.Denied()
	}
	return nil
}

func (m *Mail) deliver(ctx context.Context, write func(*sql.Tx) ([]mailkit.Letter, error)) ([]mailkit.Letter, error) {
	var letters []mailkit.Letter
	var emitted []Event
	err := m.r.store.Update(ctx, func(tx *sql.Tx) error {
		var err error
		letters, err = write(tx)
		if err != nil {
			return err
		}
		for _, l := range letters {
			if l.Duplicate {
				continue
			}
			notice := struct {
				ID int64  `json:"id"`
				To string `json:"to"`
			}{l.ID, l.To}
			e, err := m.r.bus.Append(ctx, tx, "core.mail.received", notice)
			if err != nil {
				return err
			}
			emitted = append(emitted, e)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, e := range emitted {
		m.r.bus.Notify(e)
	}
	if len(emitted) > 0 {
		m.r.signal()
	}
	return letters, nil
}

func (m *Mail) Send(ctx context.Context, from string, p mailkit.SendParams) ([]mailkit.Letter, error) {
	return m.deliver(ctx, func(tx *sql.Tx) ([]mailkit.Letter, error) {
		if err := m.checkCaller(ctx, tx, from); err != nil {
			return nil, err
		}
		if p.IfInstance != "" {
			if len(p.To) != 1 || !strings.HasPrefix(p.To[0], "agent:") {
				return nil, errors.New("if_instance requires one agent")
			}
			var match bool
			found, err := goqu.NewTx("sqlite3", tx).From("agents").Prepared(true).Select(goqu.V(true)).
				Where(goqu.Ex{"name": strings.TrimPrefix(p.To[0], "agent:"), "instance": p.IfInstance},
					goqu.C("config").IsNotNull()).ScanValContext(ctx, &match)
			if err != nil {
				return nil, err
			}
			if !found {
				return nil, mail.ErrUnknown
			}
			p.IfInstance = ""
		}
		for _, to := range p.To {
			if err := mail.Check(ctx, tx, to); err != nil {
				return nil, err
			}
		}
		return m.store.Send(ctx, tx, from, p)
	})
}
func (m *Mail) Reply(ctx context.Context, as string, p mailkit.ReplyParams) (mailkit.Letter, error) {
	out, err := m.deliver(ctx, func(tx *sql.Tx) ([]mailkit.Letter, error) {
		if err := m.checkCaller(ctx, tx, as); err != nil {
			return nil, err
		}
		reply, err := m.store.Reply(ctx, tx, as, p)
		return []mailkit.Letter{reply}, err
	})
	if err != nil {
		return mailkit.Letter{}, err
	}
	return out[0], nil
}
func (m *Mail) List(ctx context.Context, as string, p mailkit.ListParams) ([]mailkit.Letter, error) {
	if m.agentName == "" {
		return m.store.List(ctx, nil, as, p)
	}
	var letters []mailkit.Letter
	err := m.r.store.Update(ctx, func(tx *sql.Tx) error {
		if err := m.checkCaller(ctx, tx, as); err != nil {
			return err
		}
		var err error
		letters, err = m.store.List(ctx, tx, as, p)
		return err
	})
	return letters, err
}
func (m *Mail) Read(ctx context.Context, as string, id int64) (mailkit.Letter, error) {
	if m.agentName != "" {
		var l mailkit.Letter
		err := m.r.store.Update(ctx, func(tx *sql.Tx) error {
			if err := m.checkCaller(ctx, tx, as); err != nil {
				return err
			}
			var err error
			l, err = m.store.Peek(ctx, tx, as, id)
			return err
		})
		return l, err
	}
	return m.markRead(ctx, as, id)
}

func (m *Mail) markRead(ctx context.Context, as string, id int64) (mailkit.Letter, error) {
	var l mailkit.Letter
	var e Event
	err := m.r.store.Update(ctx, func(tx *sql.Tx) error {
		if err := m.checkCaller(ctx, tx, as); err != nil {
			return err
		}
		var err error
		if m.agentName != "" {
			l, err = m.store.Ack(ctx, tx, as, id)
		} else {
			l, err = m.store.Read(ctx, tx, as, id)
		}
		if err != nil {
			return err
		}
		e, err = m.r.bus.Append(ctx, tx, "core.mail.read", id)
		return err
	})
	if err == nil {
		m.r.bus.Notify(e)
	}
	return l, err
}

func (m *Mail) expire(ctx context.Context) error {
	for {
		letters, err := m.deliver(ctx, func(tx *sql.Tx) ([]mailkit.Letter, error) {
			return m.store.Expire(ctx, tx, time.Now())
		})
		if err != nil || len(letters) == 0 {
			return err
		}
	}
}

func (m *Mail) purgeModule(ctx context.Context, tx *sql.Tx, name string) error {
	return m.store.Retire(ctx, tx, "module:"+name)
}

func (m *Mail) current(ctx context.Context, as string, after int64) ([]mailkit.Letter, error) {
	var letters []mailkit.Letter
	err := m.r.store.Update(ctx, func(tx *sql.Tx) error {
		if err := m.checkCaller(ctx, tx, as); err != nil {
			return err
		}
		var err error
		letters, err = m.store.Current(ctx, tx, as, after)
		return err
	})
	return letters, err
}
