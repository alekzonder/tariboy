// Package mailkit stores addressed mail in a host-owned SQLite database.
package mailkit

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/doug-martin/goqu/v9"
)

type Letter struct {
	Duplicate   bool       `json:"-"` // Set only on Send results that reused an existing delivery.
	ID          int64      `json:"id"`
	IterationID string     `json:"iteration_id,omitempty"`
	Thread      int64      `json:"thread"`
	InReplyTo   int64      `json:"in_reply_to,omitempty"`
	From        string     `json:"from"`
	To          string     `json:"to"`
	Subject     string     `json:"subject"`
	Text        string     `json:"text"`
	Kind        string     `json:"kind"`
	Status      string     `json:"status"`
	Read        bool       `json:"read"`
	Created     time.Time  `json:"created"`
	Deadline    *time.Time `json:"deadline,omitempty"`
}

type SendParams struct {
	IfInstance string     `json:"if_instance,omitempty"`
	To         []string   `json:"to"`
	Subject    string     `json:"subject,omitempty"`
	Text       string     `json:"text"`
	Notice     bool       `json:"notice,omitempty"`
	Key        string     `json:"key,omitempty"`
	Deadline   *time.Time `json:"deadline,omitempty"`
}

type ReplyParams struct {
	ID   int64  `json:"id"`
	Text string `json:"text"`
}

type ListParams struct {
	Sent   bool  `json:"sent,omitempty"`
	Thread int64 `json:"thread,omitempty"`
	After  int64 `json:"after,omitempty"`
}

type ReadParams struct {
	ID int64 `json:"id"`
}

var address = regexp.MustCompile(`^[a-z][a-z0-9_-]*:[a-zA-Z0-9_][a-zA-Z0-9_.@+-]*$`)

func ValidAddress(s string) bool { return len(s) <= 255 && address.MatchString(s) }

var ErrClosed = errors.New("no open request for this recipient")

func (s *Store) Send(ctx context.Context, tx *sql.Tx, from string, p SendParams) ([]Letter, error) {
	if p.IfInstance != "" {
		return nil, errors.New("mail host must verify recipient instance")
	}
	if !ValidAddress(from) || len(p.To) == 0 || strings.TrimSpace(p.Text) == "" {
		return nil, errors.New("sender, recipients and text required")
	}
	if p.Deadline != nil && (p.Notice || !time.Unix(0, p.Deadline.UnixNano()).Equal(*p.Deadline)) {
		return nil, errors.New("invalid request deadline")
	}
	seen := map[string]bool{}
	for _, to := range p.To {
		if !ValidAddress(to) || seen[to] {
			return nil, errors.New("invalid or duplicate recipient")
		}
		seen[to] = true
	}
	status := "pending"
	if p.Notice {
		status = "notice"
	}
	return within(ctx, s.db, tx, func(tx *goqu.TxDatabase) ([]Letter, error) {
		var out []Letter
		// Reserve space for status changes and generated deadline notices.
		used := 1 + 1024
		for _, to := range p.To {
			l, err := s.insert(ctx, tx, Letter{IterationID: s.iterationID, From: from, To: to, Subject: p.Subject, Text: p.Text, Deadline: p.Deadline, Status: status, Kind: "message"}, p.Key)
			if err != nil {
				return nil, err
			}
			used, err = s.addSize(used, l)
			if err != nil {
				return nil, err
			}
			out = append(out, l)
		}
		return out, nil
	})
}

func (s *Store) Reply(ctx context.Context, tx *sql.Tx, as string, p ReplyParams) (Letter, error) {
	if strings.TrimSpace(p.Text) == "" {
		return Letter{}, errors.New("reply text required")
	}
	return within(ctx, s.db, tx, func(tx *goqu.TxDatabase) (Letter, error) {
		parent, err := queryLetter(ctx, tx, updateLetter(tx,
			goqu.Record{"status": "answered", "is_read": 1}, goqu.Ex{"id": p.ID, "recipient": as, "status": "pending"}))
		if errors.Is(err, sql.ErrNoRows) {
			return Letter{}, ErrClosed
		}
		if err != nil {
			return Letter{}, err
		}
		reply, err := s.insert(ctx, tx, Letter{IterationID: s.iterationID, From: as, To: parent.From, Thread: parent.Thread, InReplyTo: p.ID, Subject: parent.Subject, Text: p.Text, Kind: "reply", Status: "notice"}, "")
		if err != nil {
			return Letter{}, err
		}
		if _, err = s.addSize(1, reply); err != nil {
			return Letter{}, err
		}
		return reply, nil
	})
}
