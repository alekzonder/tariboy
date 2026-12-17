// Package storedir provides the daemon-backed mail Directory.
package storedir

import (
	"database/sql"
	"errors"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/store"
)

// Directory reads local principal settings before mail opens its transaction.
type Directory struct {
	db       *sql.DB
	agents   *agent.Store
	customer string
}

// New returns the directory over st for the customer login customer.
func New(st *store.Store, customer string) Directory {
	return Directory{db: st.DB, agents: agent.NewStore(st), customer: customer}
}

func (d Directory) AgentExists(name string) (bool, error) {
	_, err := d.agents.Get(name)
	if errors.Is(err, agent.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// InboxCap is the agent's messages_max_queue; an unknown agent has none.
func (d Directory) InboxCap(name string) (int, error) {
	a, err := d.agents.Get(name)
	if errors.Is(err, agent.ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return a.MessagesMaxQueue, nil
}

func (d Directory) CustomerLogin() string { return d.customer }

func (d Directory) ModuleInstalled(name string) (bool, error) {
	return d.exists(`SELECT COUNT(*) FROM modules WHERE name = ?`, name)
}

func (d Directory) ModuleReceivesMail(name string) (bool, error) {
	return d.exists(`SELECT COUNT(*) FROM modules WHERE name = ? AND enabled = 1
		AND json_valid(mail) AND json_extract(mail, '$.receive') = 1`, name)
}

// InstantSenders is the agent's mail_instant_senders; an unknown agent has
// none set.
func (d Directory) InstantSenders(name string) ([]string, bool, error) {
	a, err := d.agents.Get(name)
	if errors.Is(err, agent.ErrNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return a.MailInstantSenders, a.MailInstantSenders != nil, nil
}

func (d Directory) exists(query string, arg any) (bool, error) {
	var n int
	err := d.db.QueryRow(query, arg).Scan(&n)
	return n > 0, err
}
