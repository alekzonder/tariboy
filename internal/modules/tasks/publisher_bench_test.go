package tasksmodule

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/taskstest"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// directRoom sends in process: it calls mail.Send with the letter the module
// API's mail/send handler builds, as the publisher did before Tasks sent
// through the module API. The tasks keys start with a legacy prefix (tn-), so
// the key is stored as given. Only SendMail is used by a pass without a
// closer and without queue addresses.
type directRoom struct {
	tasks.Mailroom
	m *mail.Mail
}

func (r directRoom) SendMail(_ context.Context, req modproto.MailSendRequest) (modproto.MailSendResponse, error) {
	letters, err := r.m.Send(mail.Letter{
		From: req.From, To: req.To, Subject: req.Subject, Body: req.Text, Kind: req.Kind,
		Data: req.Data, NeedsReply: !req.Notice, Instant: req.Instant, IdempotencyKey: req.IdempotencyKey,
	})
	if err != nil {
		return modproto.MailSendResponse{}, err
	}
	out := modproto.MailSendResponse{Letters: make([]modproto.Letter, len(letters))}
	for i, l := range letters {
		out.Letters[i] = modproto.Letter{ID: l.ID, Seq: l.Seq, From: l.From, To: l.To, Kind: l.Kind}
	}
	return out, nil
}

// BenchmarkNotificationSend measures one pass of the notification worker that
// turns one outbox row (a task.assigned) into a stored letter: through a
// direct in-process mail.Send, and through the module API with its real
// handlers on a unix socket, as the Tasks module does. Creating
// the task that writes the row is outside the timer.
func BenchmarkNotificationSend(b *testing.B) {
	cases := []struct {
		name string
		room func(b *testing.B, f *benchNotify) tasks.Mailroom
	}{
		{"direct", func(_ *testing.B, f *benchNotify) tasks.Mailroom { return directRoom{m: f.mail} }},
		{"module_api", func(b *testing.B, f *benchNotify) tasks.Mailroom {
			return moduleapitest.NewCore(b, f.st, f.mail, moduleapitest.TasksIdentity())
		}},
	}
	for _, c := range cases {
		b.Run(c.name, func(b *testing.B) {
			f := newBenchNotify(b)
			pub := NewPublisher(f.private.DB, c.room(b, f), nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
			ctx := context.Background()
			customer := tasks.CustomerActor("customer")
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				b.StopTimer()
				if _, err := f.svc.CreateTask(ctx, customer, tasks.CreateTaskInput{
					Queue: "BEN", Title: "bench", Assignee: "worker",
				}); err != nil {
					b.Fatal(err)
				}
				b.StartTimer()
				if err := pub.Flush(ctx); err != nil {
					b.Fatal(err)
				}
			}
			b.StopTimer()
			f.checkAllSent(b, b.N)
		})
	}
}

// benchNotify is one queue and a separate core mail service.
type benchNotify struct {
	st      *store.Store
	private *taskstest.Store
	svc     *tasks.Service
	mail    *mail.Mail
}

func newBenchNotify(b *testing.B) *benchNotify {
	b.Helper()
	st := storetest.Open(b)
	f := &benchNotify{st: st, private: taskstest.Open(b)}
	f.svc = testService(f.private, st, nil)
	f.svc.SetLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))
	f.mail = mail.New(st, nil, notifyDirectory{login: "customer"})
	if _, err := f.svc.CreateQueue(context.Background(), tasks.CustomerActor("customer"), tasks.CreateQueueInput{
		Prefix: "BEN", Name: "Bench",
	}); err != nil {
		b.Fatal(err)
	}
	return f
}

// checkAllSent fails unless want task.assigned rows are published and as many
// letters are stored.
func (f *benchNotify) checkAllSent(b *testing.B, want int) {
	b.Helper()
	var rows, published, letters int
	if err := f.private.DB.QueryRow(`SELECT COUNT(*), COUNT(NULLIF(published_message, ''))
		FROM task_notification_outbox WHERE message_type = 'task.assigned'`).Scan(&rows, &published); err != nil {
		b.Fatal(err)
	}
	if err := f.st.DB.QueryRow(`SELECT COUNT(*) FROM mail WHERE kind = 'task.assigned'`).Scan(&letters); err != nil {
		b.Fatal(err)
	}
	if rows != want || published != want || letters != want {
		b.Fatalf("rows %d, published %d, letters %d; want %d each", rows, published, letters, want)
	}
}
