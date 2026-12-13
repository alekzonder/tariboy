package tasksmodule

import (
	"context"
	"slices"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
)

type rehearsalMail struct {
	tasks.Mailroom
	sends, closes []string
}

func (m *rehearsalMail) SendMail(_ context.Context, req modproto.MailSendRequest) (modproto.MailSendResponse, error) {
	m.sends = append(m.sends, req.IdempotencyKey)
	return modproto.MailSendResponse{Letters: []modproto.Letter{{ID: "letter-new"}}}, nil
}

func (m *rehearsalMail) CloseMail(_ context.Context, req modproto.MailCloseRequest) (int, error) {
	m.closes = append(m.closes, req.IDs...)
	if slices.Contains(req.IDs, "letter-one") {
		return 0, &modkit.CoreError{Status: 403, Code: "forbidden", Msg: "permanent refusal"}
	}
	return 0, nil
}

// After both starts have preserved the original outboxes, run their
// consumers at a fixed instant. Retry a refusal and a malformed request
// indefinitely, while allowing the later successful close to retire.
func (h *rehearsal) checkMailReplay() {
	t := h.t
	mail := &rehearsalMail{}
	clock := func() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) }
	for i := range 2 {
		if i > 0 {
			h.reopen()
			h.transfer(1, "")
		}
		service := tasks.NewService(h.db.writer, "test", clock)
		service.SetMailroom(mail)
		p := NewPublisher(h.db.writer, mail, clock, nil)
		p.SetCloser(service)
		if err := p.Flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		checkSchemaRows(t, h.db.reader, "SELECT attempts FROM task_mail_close_outbox ORDER BY id", "92", "73")
		checkSchemaRows(t, h.db.reader, "SELECT published_message FROM task_notification_outbox ORDER BY notification_id", "letter-new", "letter-one")
		if !slices.Equal(mail.sends, []string{"tn-aaaa"}) || !slices.Equal(mail.closes, []string{"letter-one", "letter-three"}) {
			t.Fatal("lost or replayed mail effect")
		}
	}
}

// Exercise the installed triggers after reopening. New rows must allocate
// above the deleted tails, including the comment beyond float64 precision.
func (h *rehearsal) checkNewWrites() {
	t := h.t
	exec := func(query string) {
		t.Helper()
		if _, err := h.db.writer.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	check := func(query string, want ...string) {
		t.Helper()
		checkSchemaRows(t, h.db.reader, query, want...)
	}
	exec(`INSERT INTO task_comments(task_id,author,body,created_at,updated_at)
	VALUES (1,'user:test','a','later','later'),(1,'user:test','b','later','later')`)
	check("SELECT id FROM task_comments ORDER BY id", "9007199254740993", "9007199254741000", "9007199254741001")
	const blockers = "SELECT open_blockers FROM tasks WHERE id=2"
	check(blockers, "1")
	exec("UPDATE tasks SET status='in_progress', updated_at='later' WHERE id=1")
	check("SELECT started_at FROM tasks WHERE id=1", "later")
	exec("UPDATE tasks SET status='done' WHERE id=1")
	check(blockers, "0")
	exec("UPDATE tasks SET status='open' WHERE id=1; DELETE FROM task_relations")
	check(blockers, "0")
	exec("INSERT INTO task_relations(source_id,target_id,type,created_by,created_at) VALUES(1,2,'blocks','user:test','later')")
	check(blockers, "1")
	check("SELECT id FROM task_relations", "9")
	exec(`INSERT INTO tasks(task_key,queue_prefix,title,author,customer,created_at,updated_at,workflow_digest,workflow_status)
		SELECT 'FIX-efgh','FIX','New','user:test','user:test','later','later',digest,'work' FROM task_workflow_images`)
	const owner = "SELECT workflow_owner_kind FROM tasks WHERE id=10"
	check(owner, "pool")
	exec("UPDATE tasks SET workflow_digest='next-image' WHERE id=10")
	check(owner, "")
	exec(`INSERT INTO task_workflow_images SELECT 'next-image',name,'2.0.0',manifest,built_at FROM task_workflow_images`)
	check(owner, "pool")
	exec("UPDATE task_workflow_images SET manifest='{}' WHERE digest='next-image'")
	check(owner, "")
}
