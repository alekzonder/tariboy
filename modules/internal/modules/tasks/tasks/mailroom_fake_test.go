package tasks

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/mail"
	basestore "github.com/alekzonder/tariboy/internal/core/store"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// mailRoom is the Mailroom of the in-package tests: it answers close and
// read calls with the mail service of the test's store as the module API
// does, and refuses what mail/close refuses. The tests of the real module API
// path (moduleapitest) are external, because that package imports this one.
// With fail set, a close fails as an answer of the core. closes counts the
// close calls.
type mailRoom struct {
	m      *mail.Mail
	fail   bool
	closes int
	// The address calls register the addresses of the module tasks with m;
	// with addressesDown set they fail as a core that is not listening.
	// addressCalls counts them.
	mu            sync.Mutex
	addressesDown bool
	addressCalls  int
}

// coreDown is a call that did not reach the core, as the module
// SDK's error reports it (CoreUnreachable).
type coreDown struct{}

func (coreDown) Error() string         { return "core is not listening" }
func (coreDown) CoreUnreachable() bool { return true }

// addressCall counts an address call and reports whether it fails.
func (r *mailRoom) addressCall() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.addressCalls++
	if r.addressesDown {
		return coreDown{}
	}
	return nil
}

func (r *mailRoom) setAddressesDown(down bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.addressesDown = down
}

func (r *mailRoom) addressCallCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.addressCalls
}

func (r *mailRoom) SetMailAddresses(_ context.Context, addresses []string) error {
	if err := r.addressCall(); err != nil {
		return err
	}
	return r.m.SetAddresses("tasks", addresses)
}

func (r *mailRoom) AddMailAddress(_ context.Context, address string) error {
	if err := r.addressCall(); err != nil {
		return err
	}
	return r.m.AddAddress("tasks", address)
}

func (r *mailRoom) MailPosition(context.Context) (int64, error) { return r.m.Position() }

// answerError is an answer of the core with its message, as the module
// SDK's error reports it (CoreMessage).
type answerError string

func (e answerError) Error() string       { return "core answered: " + string(e) }
func (e answerError) CoreMessage() string { return string(e) }

// tasksKinds are the mail kinds the tasks module declares.
var tasksKinds = []string{"task.question", "task.answered", "task.assigned", "task.triage", "task.goal", "task.budget_exhausted"}

func newMailRoom(db *basestore.Store, clock func() time.Time) *mailRoom {
	return &mailRoom{m: mail.New(db, clock, questionDirectory{})}
}

// withMailRoom sets a mailRoom on svc over the core store with its clock.
func withMailRoom(svc *Service) *mailRoom {
	room := newMailRoom(coreOf(svc), svc.clock)
	svc.SetMailroom(room)
	return room
}

func (r *mailRoom) SendMail(context.Context, modproto.MailSendRequest) (modproto.MailSendResponse, error) {
	return modproto.MailSendResponse{}, errors.New("the in-package mail room does not send")
}

// deliverQuestions does what the send phase of the notification worker does
// to the unpublished task.question rows about key: it sends each as a letter
// with m, from sender (data.from when sender is ""), and records the letter
// id on the row. It returns the letters in the order the rows were enqueued.
// The real worker (internal/modules/tasks) imports this package, so the
// in-package tests use this stand-in.
func deliverQuestions(t *testing.T, db *sql.DB, m *mail.Mail, key, sender string) []mail.Letter {
	t.Helper()
	rows, err := db.Query(`SELECT notification_id, channel, text, data FROM task_notification_outbox
		WHERE published_at = '' AND message_type = 'task.question' AND json_extract(data, '$.task_key') = ?
		ORDER BY event_sequence, notification_id`, key)
	if err != nil {
		t.Fatal(err)
	}
	type row struct{ id, channel, text, data string }
	var due []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.channel, &r.text, &r.data); err != nil {
			t.Fatal(err)
		}
		due = append(due, r)
	}
	rows.Close()
	var out []mail.Letter
	for _, r := range due {
		data := map[string]any{}
		if err := json.Unmarshal([]byte(r.data), &data); err != nil {
			t.Fatal(err)
		}
		from := sender
		if from == "" {
			from, _ = data["from"].(string)
		}
		sent, err := m.Send(mail.Letter{From: from, To: r.channel, Kind: kindTaskQuestion, Subject: "Question on " + key,
			Body: r.text, Data: data, NeedsReply: true, IdempotencyKey: r.id})
		if err != nil || len(sent) != 1 {
			t.Fatalf("send question %s: %v, %v", r.id, sent, err)
		}
		if _, err := db.Exec(`UPDATE task_notification_outbox SET published_at = ?, published_message = ?
			WHERE notification_id = ?`, sent[0].CreatedAt, sent[0].ID, r.id); err != nil {
			t.Fatal(err)
		}
		out = append(out, sent[0])
	}
	return out
}

func (r *mailRoom) CloseMail(_ context.Context, req modproto.MailCloseRequest) (int, error) {
	r.closes++
	if r.fail {
		return 0, answerError("close failed")
	}
	if (len(req.IDs) == 0 && len(req.Kinds) == 0) || req.Note == "" || slices.Contains(req.Author, "") {
		return 0, answerError("bad close request")
	}
	match := mail.Match{IDs: req.IDs, Kinds: req.Kinds, To: req.To, Data: req.Data, Author: req.Author}
	if len(match.Kinds) == 0 {
		match.Kinds = tasksKinds
	}
	if req.CreatedBefore != "" {
		at, err := time.Parse(time.RFC3339Nano, req.CreatedBefore)
		if err != nil || at.IsZero() {
			return 0, answerError("bad created_before")
		}
		match.CreatedBefore = at
	}
	return r.m.CloseMatching(match, req.Note)
}

func (r *mailRoom) Letters(_ context.Context, q modproto.MailLettersQuery) ([]modproto.Letter, error) {
	match := mail.Match{To: q.To, Kinds: q.Kinds, OpenOnly: q.State != "any", IdempotencyKey: q.IdempotencyKey,
		Newest: q.Newest, Limit: q.Limit}
	found, err := r.m.ListMatching(match)
	if err != nil {
		return nil, err
	}
	out := make([]modproto.Letter, 0, len(found))
	for _, l := range found {
		out = append(out, modproto.Letter{ID: l.ID, Seq: l.Seq, From: l.From, To: l.To, Subject: l.Subject,
			Body: l.Body, Kind: l.Kind, Data: l.Data, NeedsReply: l.NeedsReply, CreatedAt: l.CreatedAt,
			AnsweredAt: l.AnsweredAt, CloseNote: l.CloseNote, DeadAt: l.DeadAt, DeadReason: l.DeadReason})
	}
	return out, nil
}

// flushCloses runs the close intents of svc through its Mailroom.
func flushCloses(t interface {
	Helper()
	Fatal(...any)
}, svc *Service) int {
	t.Helper()
	n, err := svc.FlushMailCloses(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return n
}
