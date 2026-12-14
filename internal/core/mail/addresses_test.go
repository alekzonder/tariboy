package mail_test

import (
	"reflect"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/mail"
)

// moduleAddresses lists the addresses of module, sorted.
func moduleAddresses(t *testing.T, f *fixture, module string) []string {
	t.Helper()
	rows, err := f.st.DB.Query(`SELECT address FROM mail_addresses WHERE module = ? ORDER BY address`, module)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			t.Fatal(err)
		}
		out = append(out, a)
	}
	return out
}

// cursor is the delivered_seq of module, or -1 without a cursor.
func cursor(t *testing.T, f *fixture, module string) int64 {
	t.Helper()
	var seq int64 = -1
	_ = f.st.DB.QueryRow(`SELECT delivered_seq FROM mail_address_cursors WHERE module = ?`, module).Scan(&seq)
	return seq
}

func TestAddressSetAddRemove(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if err := f.m.SetAddresses("tickets", []string{"ticket:a", "ticket:b"}); err != nil {
		t.Fatal(err)
	}
	if got := moduleAddresses(t, f, "tickets"); !reflect.DeepEqual(got, []string{"ticket:a", "ticket:b"}) {
		t.Fatalf("after set = %v", got)
	}
	if err := f.m.SetAddresses("tickets", []string{"ticket:b", "ticket:c"}); err != nil {
		t.Fatal(err)
	}
	if got := moduleAddresses(t, f, "tickets"); !reflect.DeepEqual(got, []string{"ticket:b", "ticket:c"}) {
		t.Fatalf("set replaces: %v", got)
	}
	for range 2 {
		if err := f.m.AddAddress("tickets", "ticket:d"); err != nil {
			t.Fatalf("add (idempotent for the owner): %v", err)
		}
	}
	if err := f.m.RemoveAddress("tickets", "ticket:b"); err != nil {
		t.Fatal(err)
	}
	if err := f.m.RemoveAddress("tickets", "ticket:missing"); err != nil {
		t.Fatalf("remove of a missing address: %v", err)
	}
	if got := moduleAddresses(t, f, "tickets"); !reflect.DeepEqual(got, []string{"ticket:c", "ticket:d"}) {
		t.Fatalf("after add and remove = %v", got)
	}
	if n, err := f.m.AddressCount("tickets"); err != nil || n != 2 {
		t.Fatalf("count = %d, %v", n, err)
	}
}

func TestAddressTaken(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if err := f.m.AddAddress("tickets", "ticket:a"); err != nil {
		t.Fatal(err)
	}
	wantCode(t, f.m.AddAddress("other", "ticket:a"), "address_taken")
	wantCode(t, f.m.SetAddresses("other", []string{"ticket:z", "ticket:a"}), "address_taken")
	if got := moduleAddresses(t, f, "other"); len(got) != 0 {
		t.Fatalf("a refused set wrote %v", got)
	}
	// Removing another module's address removes nothing.
	if err := f.m.RemoveAddress("other", "ticket:a"); err != nil {
		t.Fatal(err)
	}
	if got := moduleAddresses(t, f, "tickets"); !reflect.DeepEqual(got, []string{"ticket:a"}) {
		t.Fatalf("owner's addresses = %v", got)
	}
}

func TestAddressFirstStartsCursorAtPosition(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if p, err := f.m.Position(); err != nil || p != 0 {
		t.Fatalf("empty position = %d, %v", p, err)
	}
	f.sendOne(t, mail.Letter{From: "user:customer", To: "agent:alice", Body: "1"})
	last := f.sendOne(t, mail.Letter{From: "user:customer", To: "agent:alice", Body: "2"})
	if p, err := f.m.Position(); err != nil || p != last.Seq {
		t.Fatalf("position = %d, %v; want %d", p, err, last.Seq)
	}
	if err := f.m.AddAddress("tickets", "ticket:a"); err != nil {
		t.Fatal(err)
	}
	if c := cursor(t, f, "tickets"); c != last.Seq {
		t.Fatalf("cursor = %d; want %d", c, last.Seq)
	}
	// An existing cursor is kept.
	f.sendOne(t, mail.Letter{From: "user:customer", To: "agent:alice", Body: "3"})
	if err := f.m.SetAddresses("tickets", []string{"ticket:b"}); err != nil {
		t.Fatal(err)
	}
	if c := cursor(t, f, "tickets"); c != last.Seq {
		t.Fatalf("cursor after a second set = %d; want %d", c, last.Seq)
	}
}

func TestAddressLettersStoredClosedAndUndeliveredInOrder(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if err := f.m.SetAddresses("tickets", []string{"ticket:a", "ticket:b"}); err != nil {
		t.Fatal(err)
	}
	if err := f.m.AddAddress("other", "note:x"); err != nil {
		t.Fatal(err)
	}
	a1 := f.sendOne(t, mail.Letter{From: "agent:alice", To: "ticket:a", Body: "1", NeedsReply: true})
	f.sendOne(t, mail.Letter{From: "agent:alice", To: "note:x", Body: "other"})
	b := f.sendOne(t, mail.Letter{From: "agent:alice", To: "ticket:b", Body: "2"})
	a2 := f.sendOne(t, mail.Letter{From: "user:customer", To: "ticket:a", Body: "3"})
	for _, l := range []mail.Letter{a1, b, a2} {
		if l.Open() || l.AnsweredAt == "" || l.DeadAt != "" {
			t.Fatalf("letter to a module address = %+v; want stored closed", l)
		}
	}
	if w := f.rec.woken(); len(w) != 0 {
		t.Fatalf("a module letter woke %v", w)
	}
	got, err := f.m.Undelivered("tickets", 50)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ids(got), []string{a1.ID, b.ID, a2.ID}) {
		t.Fatalf("undelivered = %v; want %v", ids(got), []string{a1.ID, b.ID, a2.ID})
	}
	if got, _ := f.m.Undelivered("tickets", 2); len(got) != 2 {
		t.Fatalf("limit 2 = %d letters", len(got))
	}
	if err := f.m.MarkDelivered("tickets", b.Seq); err != nil {
		t.Fatal(err)
	}
	if err := f.m.MarkDelivered("tickets", a1.Seq); err != nil {
		t.Fatal(err)
	}
	if c := cursor(t, f, "tickets"); c != b.Seq {
		t.Fatalf("cursor moved back to %d; want %d", c, b.Seq)
	}
	got, _ = f.m.Undelivered("tickets", 50)
	if !reflect.DeepEqual(ids(got), []string{a2.ID}) {
		t.Fatalf("undelivered after mark = %v", ids(got))
	}
}

func TestAddressUnknownForeignScheme(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	_, err := f.m.Send(mail.Letter{From: "agent:alice", To: "ticket:a", Body: "x"})
	wantCode(t, err, "unknown_recipient")
	// queue is a module's scheme: a queue no module registered is unknown.
	_, err = f.m.Send(mail.Letter{From: "agent:alice", To: "queue:NOPE", Body: "x"})
	wantCode(t, err, "unknown_recipient")
}

func TestAddressRemoveModule(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if err := f.m.SetAddresses("tickets", []string{"ticket:a"}); err != nil {
		t.Fatal(err)
	}
	delivered := f.sendOne(t, mail.Letter{From: "agent:alice", To: "ticket:a", Body: "1"})
	waiting := f.sendOne(t, mail.Letter{From: "agent:alice", To: "ticket:a", Body: "2"})
	if err := f.m.MarkDelivered("tickets", delivered.Seq); err != nil {
		t.Fatal(err)
	}
	n, err := f.m.RemoveModule("tickets")
	if err != nil || n != 1 {
		t.Fatalf("remove module = %d, %v; want 1", n, err)
	}
	if l := f.show(t, "agent:alice", waiting.ID); l.DeadAt == "" || l.DeadReason != mail.DeadModuleRemoved {
		t.Fatalf("undelivered letter = %+v; want dead %s", l, mail.DeadModuleRemoved)
	}
	if l := f.show(t, "agent:alice", delivered.ID); l.DeadAt != "" {
		t.Fatalf("delivered letter = %+v; want not dead", l)
	}
	if got := moduleAddresses(t, f, "tickets"); len(got) != 0 || cursor(t, f, "tickets") != -1 {
		t.Fatalf("addresses %v, cursor %d after remove", got, cursor(t, f, "tickets"))
	}
	_, err = f.m.Send(mail.Letter{From: "agent:alice", To: "ticket:a", Body: "3"})
	wantCode(t, err, "unknown_recipient")
	if n, err := f.m.RemoveModule("tickets"); err != nil || n != 0 {
		t.Fatalf("second remove = %d, %v", n, err)
	}
}

// TestAddressOwners lists, sorted and once each, the modules that hold an
// address or a cursor: a module that removed its last address keeps its
// cursor and is listed.
func TestAddressOwners(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if got, err := f.m.AddressOwners(); err != nil || len(got) != 0 {
		t.Fatalf("owners of a new store = %v, %v; want none", got, err)
	}
	if err := f.m.SetAddresses("tasks", []string{"queue:TASK"}); err != nil {
		t.Fatal(err)
	}
	if got, err := f.m.AddressOwners(); err != nil || !reflect.DeepEqual(got, []string{"tasks"}) {
		t.Fatalf("owners after registration = %v, %v; want [tasks]", got, err)
	}
	if err := f.m.SetAddresses("tickets", []string{"ticket:a", "ticket:b"}); err != nil {
		t.Fatal(err)
	}
	if err := f.m.SetAddresses("emptied", []string{"empty:a"}); err != nil {
		t.Fatal(err)
	}
	if err := f.m.RemoveAddress("emptied", "empty:a"); err != nil {
		t.Fatal(err)
	}
	got, err := f.m.AddressOwners()
	if err != nil || !reflect.DeepEqual(got, []string{"emptied", "tasks", "tickets"}) {
		t.Fatalf("owners = %v, %v; want [emptied tasks tickets]", got, err)
	}
}

// TestAddressRemovedKillsItsUndeliveredLetters: a letter accepted for an
// address and not delivered yet is marked dead with reason
// DeadAddressRemoved when the module removes the address, by RemoveAddress
// or by a SetAddresses that drops it, as RemoveModule does for all of a
// module's addresses. A delivered letter and a letter to a kept address stay.
func TestAddressRemovedKillsItsUndeliveredLetters(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if err := f.m.SetAddresses("tickets", []string{"ticket:a", "ticket:b", "ticket:c"}); err != nil {
		t.Fatal(err)
	}
	delivered := f.sendOne(t, mail.Letter{From: "agent:alice", To: "ticket:a", Body: "1"})
	if err := f.m.MarkDelivered("tickets", delivered.Seq); err != nil {
		t.Fatal(err)
	}
	toA := f.sendOne(t, mail.Letter{From: "agent:alice", To: "ticket:a", Body: "2"})
	toB := f.sendOne(t, mail.Letter{From: "agent:alice", To: "ticket:b", Body: "3"})
	toC := f.sendOne(t, mail.Letter{From: "agent:alice", To: "ticket:c", Body: "4"})
	if err := f.m.RemoveAddress("tickets", "ticket:a"); err != nil {
		t.Fatal(err)
	}
	if err := f.m.SetAddresses("tickets", []string{"ticket:c"}); err != nil {
		t.Fatal(err)
	}
	for _, l := range []mail.Letter{toA, toB} {
		if got := f.show(t, "agent:alice", l.ID); got.DeadAt == "" || got.DeadReason != mail.DeadAddressRemoved {
			t.Fatalf("undelivered letter to %s = %+v; want dead %s", l.To, got, mail.DeadAddressRemoved)
		}
	}
	for _, l := range []mail.Letter{delivered, toC} {
		if got := f.show(t, "agent:alice", l.ID); got.DeadAt != "" {
			t.Fatalf("letter to %s = %+v; want not dead", l.To, got)
		}
	}
	if n := f.rec.auditKinds("mail_dead"); n != 2 {
		t.Fatalf("mail_dead audits = %d; want 2", n)
	}
	got, err := f.m.Undelivered("tickets", 50)
	if err != nil || !reflect.DeepEqual(ids(got), []string{toC.ID}) {
		t.Fatalf("undelivered = %v, %v; want only the letter to the kept address", ids(got), err)
	}
}

// TestModuleAddressPredicate: IsModuleAddress is true for <scheme>:<name>
// whose scheme is not in CoreAddressSchemes, the one list of the schemes
// mail resolves itself. queue is a module's scheme.
func TestModuleAddressPredicate(t *testing.T) {
	t.Parallel()
	want := []string{"agent", "group", "plugin", "system", "user"}
	if !reflect.DeepEqual(mail.CoreAddressSchemes, want) {
		t.Fatalf("CoreAddressSchemes = %v; want %v", mail.CoreAddressSchemes, want)
	}
	for to, module := range map[string]bool{
		"queue:OPS": true, "ticket:a": true, "agent:alice": false, "group:dev": false,
		"plugin:telegram": false, "system:goal": false, "user:customer": false, "noscheme": false,
	} {
		if got := mail.IsModuleAddress(to); got != module {
			t.Errorf("IsModuleAddress(%q) = %v; want %v", to, got, module)
		}
	}
}
