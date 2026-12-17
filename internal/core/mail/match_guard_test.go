package mail_test

import (
	"database/sql"
	"errors"
	"reflect"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/mail"
)

func TestGuardedCloseMatching(t *testing.T) {
	t.Parallel()
	f := questionFixture(t)
	m := fixedMail(f)
	before := dumpMail(t, f.st.DB)
	match := mail.Match{Kinds: []string{"task.question"}, To: "agent:bob", Author: []string{"agent:carol"}, Data: map[string]string{"task_key": "OPS-1"}}
	denied := errors.New("guard refused")
	reject := func(tx *sql.Tx) (bool, error) { return false, denied }
	for _, tc := range []struct {
		m    mail.Match
		note string
	}{{mail.Match{}, "note"}, {match, ""}} {
		if _, err := m.CloseMatchingGuarded(tc.m, tc.note, reject); err == nil || errors.Is(err, denied) {
			t.Fatalf("validation did not precede guard: %v", err)
		}
	}
	if n, err := m.CloseMatchingGuarded(mail.Match{Kinds: []string{"unmatched"}}, "note", reject); n != 0 || !errors.Is(err, denied) {
		t.Fatalf("empty match bypassed guard: %d %v", n, err)
	}
	if n, err := m.CloseMatchingGuarded(match, "note", func(tx *sql.Tx) (bool, error) {
		_, err := tx.Exec("UPDATE mail SET close_note='rollback'")
		return false, err
	}); n != 0 || err != nil {
		t.Fatalf("obsolete close: %d %v", n, err)
	}
	if !reflect.DeepEqual(before, dumpMail(t, f.st.DB)) {
		t.Fatal("guard changed mail")
	}
	allow := func(tx *sql.Tx) (bool, error) { return true, nil }
	f.exec(t, `CREATE TRIGGER fail_close BEFORE UPDATE ON mail BEGIN SELECT RAISE(ABORT, 'fail close'); END`)
	if n, err := m.CloseMatchingGuarded(match, "note", allow); n != 0 || err == nil {
		t.Fatalf("failed update: %d %v", n, err)
	}
	f.exec(t, `DROP TRIGGER fail_close`)
	if !reflect.DeepEqual(before, dumpMail(t, f.st.DB)) {
		t.Fatal("failed update changed mail")
	}
	for _, want := range []int{1, 0} {
		if n, err := m.CloseMatchingGuarded(match, "note", allow); n != want || err != nil {
			t.Fatalf("guarded close: %d %v want %d", n, err, want)
		}
	}
}
