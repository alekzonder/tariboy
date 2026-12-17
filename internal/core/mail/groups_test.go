package mail_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/groupproto"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/sdk/protocol"
)

func (f *fixture) setupGroups(t *testing.T) {
	t.Helper()
	as := agent.NewStore(f.st)
	dev := groupproto.Group{Name: "dev", Lead: "alice"}
	for _, name := range []string{"alice", "bob", "carol"} {
		if err := as.Create(agent.Agent{Name: name, ImageRef: "i:latest"}); err != nil {
			t.Fatal(err)
		}
		a, err := as.Get(name)
		if err != nil {
			t.Fatal(err)
		}
		dev.Members = append(dev.Members, groupproto.Member{Name: name, Incarnation: a.ModuleView().Incarnation})
	}
	f.m.SetGroupServices(testutil.GroupSnapshot(dev, groupproto.Group{Name: "empty", Members: []groupproto.Member{}}))
}

func TestGroupIdentityAtWrite(t *testing.T) {
	f := newInstantFixture(t)
	for _, tc := range []struct {
		to, replace string
		instant     bool
	}{
		{"agent:bob,group:dev", "bob", false},
		{"group:dev,agent:bob", "bob", false},
		{"agent:bob", "alice", true},
		{"agent:bob", "bob", true},
	} {
		_, err := f.m.SendGuarded(mail.Letter{From: "agent:alice", To: tc.to, Instant: tc.instant}, func(tx *sql.Tx) error {
			_, err := tx.Exec("UPDATE agent_identities SET incarnation=lower(hex(randomblob(16))) WHERE name=?", tc.replace)
			return err
		})
		wantCode(t, err, "group_member_changed")
	}
	var n int
	if err := f.st.DB.QueryRow("SELECT COUNT(*) FROM mail").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestGroupFailurePreservesReply(t *testing.T) {
	f := newInstantFixture(t)
	calls := 0
	f.m.SetGroupServices(groupproto.Services{Call: func(context.Context, string, string, any, any) error {
		calls++
		return protocol.ModuleUnavailable("groups")
	}})
	request := f.sendOne(t, mail.Letter{From: "agent:bob", To: "agent:alice", NeedsReply: true})
	f.idir.senders["carol"] = []string{"agent:alice"}
	f.sendOne(t, mail.Letter{From: "agent:alice", To: "agent:carol", Instant: true})
	if calls != 0 {
		t.Fatal("direct mail called Groups")
	}
	reply := mail.ReplyRequest{As: "agent:alice", ID: request.ID, Text: "ok", Instant: true}
	_, closed, err := f.m.Reply(reply)
	var service *protocol.ServiceError
	if closed || !errors.As(err, &service) || service.Code != "module_unavailable" || !f.show(t, "agent:alice", request.ID).Open() {
		t.Fatal(closed, err)
	}
	reply.Instant = false
	if _, closed, err := f.m.Reply(reply); err != nil || !closed {
		t.Fatal(closed, err)
	}
}

func TestGroupReplyLookupFailure(t *testing.T) {
	f := newFixture(t)
	request := f.sendOne(t, mail.Letter{From: "agent:bob", To: "agent:alice", NeedsReply: true})
	// Group aliases are recipients only. Exercise a stored reply address directly.
	if _, err := f.st.DB.Exec("UPDATE mail SET sender='group:dev' WHERE id=?", request.ID); err != nil {
		t.Fatal(err)
	}
	r := mail.ReplyRequest{As: "agent:alice", ID: request.ID, Text: "ok"}
	_, closed, err := f.m.Reply(r)
	var service *protocol.ServiceError
	if closed || !errors.As(err, &service) || service.Code != "module_unavailable" || !f.show(t, r.As, r.ID).Open() {
		t.Fatal(closed, err)
	}
	f.setupGroups(t)
	if _, closed, err := f.m.Reply(r); err != nil || !closed {
		t.Fatal(closed, err)
	}
}
