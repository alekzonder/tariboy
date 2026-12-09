package mail_test

import (
	"database/sql"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/mail"
	"github.com/alekzonder/tariboy/internal/store"
)

// closeAt is the close time both sides of a comparison use.
var closeAt = time.Date(2026, 10, 26, 12, 0, 0, 0, time.UTC)

// fixedMail is a Mail over the fixture's store whose clock is closeAt, so the
// close timestamp of CloseMatching is the one CloseTask*Tx is given.
func fixedMail(f *fixture) *mail.Mail {
	return mail.New(f.st, func() time.Time { return closeAt }, f.dir)
}

// dumpMail returns every column of every row of the mail table, by seq.
func dumpMail(t *testing.T, db *sql.DB) [][]any {
	t.Helper()
	rows, err := db.Query(`SELECT * FROM mail ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var out [][]any
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		for i, v := range vals {
			if b, ok := v.([]byte); ok {
				vals[i] = string(b)
			}
		}
		out = append(out, vals)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *fixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := f.st.DB.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

// questionFixture sends task.question letters to two recipients about two
// task keys from two askers, with the edge rows CloseTaskQuestionsTx handles.
// It is deterministic: two calls build identical tables.
func questionFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	q := func(from, to, key string, extra map[string]any) mail.Letter {
		data := map[string]any{"task_key": key}
		for k, v := range extra {
			data[k] = v
		}
		return f.sendOne(t, mail.Letter{From: from, To: to, Kind: mail.KindTaskQuestion, Subject: "q " + key,
			Body: "?", NeedsReply: true, Data: data})
	}
	for _, to := range []string{"user:customer", "agent:bob"} {
		for _, key := range []string{"OPS-1", "OPS-2"} {
			for _, asker := range []string{"agent:alice", "agent:carol"} {
				q(asker, to, key, nil)
			}
		}
	}
	// data.from empty: the asker is the sender.
	q("agent:alice", "user:customer", "OPS-1", map[string]any{"from": ""})
	// Sent as system:tasks for an asker who could no longer send.
	q("system:tasks", "user:customer", "OPS-1", map[string]any{"from": "agent:alice"})
	q("system:tasks", "user:customer", "OPS-1", map[string]any{"from": "agent:carol"})
	// system:tasks without data.from speaks for itself.
	q("system:tasks", "user:customer", "OPS-1", nil)
	// Already closed.
	closed := q("agent:alice", "user:customer", "OPS-1", nil)
	if _, err := f.m.Close("user:customer", closed.ID, "earlier"); err != nil {
		t.Fatal(err)
	}
	// Dead.
	dead := q("agent:alice", "user:customer", "OPS-1", nil)
	f.exec(t, `UPDATE mail SET dead_at = ?, dead_reason = 'attempts' WHERE id = ?`, dead.CreatedAt, dead.ID)
	// data that is not valid JSON.
	broken := q("agent:alice", "user:customer", "OPS-1", nil)
	f.exec(t, `UPDATE mail SET data = '{"task_key": "OPS-1", ' WHERE id = ?`, broken.ID)
	// Another kind about the same task.
	f.sendOne(t, mail.Letter{From: "agent:alice", To: "user:customer", Kind: "task.assigned", Body: "a",
		Data: map[string]any{"task_key": "OPS-1"}})
	return f
}

func TestCloseMatchingEqualsCloseTaskQuestions(t *testing.T) {
	t.Parallel()
	cases := []struct {
		recipient, key string
		askers         []string
	}{
		{"user:customer", "OPS-1", []string{"agent:alice"}},
		{"user:customer", "OPS-1", []string{"agent:carol"}},
		{"user:customer", "OPS-1", []string{"agent:alice", "agent:carol"}},
		{"user:customer", "OPS-1", []string{"system:tasks"}},
		{"user:customer", "OPS-2", []string{"agent:alice"}},
		{"agent:bob", "OPS-1", []string{"agent:carol"}},
		{"agent:bob", "OPS-3", []string{"agent:alice"}},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%s %s %v", c.recipient, c.key, c.askers), func(t *testing.T) {
			t.Parallel()
			viaMatch, viaTx := questionFixture(t), questionFixture(t)
			before := dumpMail(t, viaMatch.st.DB)
			if !reflect.DeepEqual(before, dumpMail(t, viaTx.st.DB)) {
				t.Fatal("the two fixtures differ before the close")
			}
			n, err := fixedMail(viaMatch).CloseMatching(mail.Match{Kinds: []string{mail.KindTaskQuestion},
				To: c.recipient, Data: map[string]string{"task_key": c.key}, Author: c.askers}, "task-comment:9")
			if err != nil {
				t.Fatal(err)
			}
			tx, err := viaTx.st.DB.Begin()
			if err != nil {
				t.Fatal(err)
			}
			want, err := mail.CloseTaskQuestionsTx(tx, c.recipient, c.key, c.askers, "task-comment:9", closeAt)
			if err != nil {
				_ = tx.Rollback()
				t.Fatal(err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			if n != want {
				t.Errorf("CloseMatching closed %d; CloseTaskQuestionsTx closed %d", n, want)
			}
			got := dumpMail(t, viaMatch.st.DB)
			if !reflect.DeepEqual(got, dumpMail(t, viaTx.st.DB)) {
				t.Fatalf("tables differ:\nCloseMatching: %v\nCloseTaskQuestionsTx: %v", got, dumpMail(t, viaTx.st.DB))
			}
			if c.key == "OPS-1" && c.recipient == "user:customer" && reflect.DeepEqual(got, before) {
				t.Fatal("nothing was closed; the fixture does not exercise the close")
			}
		})
	}
}

// TestCloseMatchingWithoutAuthorDiffersFromCloseTaskQuestions records a
// deliberate difference, not an equality: CloseTaskQuestionsTx with no askers
// closes nothing, while CloseMatching with an empty Author has no author
// filter and closes every open question to the recipient about the task. A
// caller that means "the questions of these askers" and has none must not
// call CloseMatching.
func TestCloseMatchingWithoutAuthorDiffersFromCloseTaskQuestions(t *testing.T) {
	t.Parallel()
	viaMatch, viaTx := questionFixture(t), questionFixture(t)
	tx, err := viaTx.st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	none, err := mail.CloseTaskQuestionsTx(tx, "user:customer", "OPS-1", nil, "task-comment:9", closeAt)
	if err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if none != 0 {
		t.Fatalf("CloseTaskQuestionsTx without askers closed %d; want 0", none)
	}
	match := mail.Match{Kinds: []string{mail.KindTaskQuestion}, To: "user:customer", Data: map[string]string{"task_key": "OPS-1"}}
	open, err := viaMatch.m.ListMatching(mail.Match{Kinds: match.Kinds, To: match.To, Data: match.Data, OpenOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	// alice and carol, data.from empty, three sent as system:tasks.
	if len(open) != 6 {
		t.Fatalf("open questions = %d; want 6", len(open))
	}
	n, err := fixedMail(viaMatch).CloseMatching(match, "task-comment:9")
	if err != nil || n != len(open) {
		t.Fatalf("CloseMatching without Author closed %d, %v; want every open question (%d)", n, err, len(open))
	}
}

// An empty string in Author is refused, so [""] is never read as "no authors".
func TestMatchRefusesAnEmptyAuthor(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	q := f.sendOne(t, mail.Letter{From: "agent:alice", To: "user:customer", Kind: mail.KindTaskQuestion,
		Body: "?", NeedsReply: true, Data: aboutTask("OPS-1")})
	for _, author := range [][]string{{""}, {"agent:alice", ""}} {
		match := mail.Match{Kinds: []string{mail.KindTaskQuestion}, To: "user:customer", Author: author}
		if _, err := fixedMail(f).CloseMatching(match, "x"); mail.ErrorCode(err) != "invalid_argument" {
			t.Errorf("CloseMatching author %q: err = %v; want invalid_argument", author, err)
		}
		if _, err := f.m.ListMatching(match); mail.ErrorCode(err) != "invalid_argument" {
			t.Errorf("ListMatching author %q: err = %v; want invalid_argument", author, err)
		}
	}
	if got := f.show(t, "user:customer", q.ID); !got.Open() {
		t.Fatalf("a refused call closed the question: %+v", got)
	}
}

func TestValidDataKey(t *testing.T) {
	t.Parallel()
	for key, want := range map[string]bool{"task_key": true, "a": true, "a1_b": true, "": false, "Run": false,
		"1a": false, "_a": false, "a-b": false, "a.b": false, "a') OR 1=1 --": false} {
		if got := mail.ValidDataKey(key); got != want {
			t.Errorf("ValidDataKey(%q) = %v; want %v", key, got, want)
		}
	}
}

// noticeFixture sends task notices of three kinds about two tasks to two
// recipients, plus a closed, a dead and an undecodable one; it returns the
// fixture and the created_at of a letter in the middle.
func noticeFixture(t *testing.T) (*fixture, string) {
	t.Helper()
	f := newFixture(t)
	n := func(to, kind, key string) mail.Letter {
		return f.sendOne(t, mail.Letter{From: "system:tasks", To: to, Kind: kind, Subject: kind, Body: kind,
			NeedsReply: kind == "task.goal", Data: map[string]any{"task_key": key}})
	}
	var middle string
	for round := range 2 {
		for _, to := range []string{"agent:alice", "agent:bob"} {
			for _, key := range []string{"OPS-1", "OPS-2"} {
				for _, kind := range []string{"task.assigned", "task.goal", "task.question"} {
					l := n(to, kind, key)
					if round == 0 && to == "agent:bob" && key == "OPS-1" && kind == "task.goal" {
						middle = l.CreatedAt
					}
				}
			}
		}
	}
	closed := n("agent:alice", "task.assigned", "OPS-1")
	if _, err := f.m.Close("agent:alice", closed.ID, "earlier"); err != nil {
		t.Fatal(err)
	}
	dead := n("agent:alice", "task.assigned", "OPS-1")
	f.exec(t, `UPDATE mail SET dead_at = ?, dead_reason = 'attempts', created_at = ? WHERE id = ?`, dead.CreatedAt, middle, dead.ID)
	broken := n("agent:alice", "task.assigned", "OPS-1")
	f.exec(t, `UPDATE mail SET data = 'nope', created_at = ? WHERE id = ?`, middle, broken.ID)
	return f, middle
}

func TestCloseMatchingEqualsCloseTaskNotices(t *testing.T) {
	t.Parallel()
	cases := []struct {
		recipient, key string
		kinds          []string
	}{
		{"agent:alice", "OPS-1", []string{"task.assigned", "task.goal"}},
		{"agent:alice", "OPS-1", []string{"task.assigned", "task.goal", "task.question"}},
		{"agent:bob", "OPS-2", []string{"task.goal"}},
		// The letter created exactly at the bound is closed.
		{"agent:bob", "OPS-1", []string{"task.goal", "task.assigned"}},
		{"agent:bob", "OPS-9", []string{"task.goal"}},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%s %s %v", c.recipient, c.key, c.kinds), func(t *testing.T) {
			t.Parallel()
			viaMatch, middle := noticeFixture(t)
			viaTx, _ := noticeFixture(t)
			before := dumpMail(t, viaMatch.st.DB)
			if !reflect.DeepEqual(before, dumpMail(t, viaTx.st.DB)) {
				t.Fatal("the two fixtures differ before the close")
			}
			bound, err := store.ParseTime(middle)
			if err != nil {
				t.Fatal(err)
			}
			n, err := fixedMail(viaMatch).CloseMatching(mail.Match{Kinds: c.kinds, To: c.recipient,
				Data: map[string]string{"task_key": c.key}, CreatedBefore: bound}, "iteration-end:it-1")
			if err != nil {
				t.Fatal(err)
			}
			tx, err := viaTx.st.DB.Begin()
			if err != nil {
				t.Fatal(err)
			}
			want, err := mail.CloseTaskNoticesTx(tx, c.recipient, c.key, c.kinds, bound, "iteration-end:it-1", closeAt)
			if err != nil {
				_ = tx.Rollback()
				t.Fatal(err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			if n != want {
				t.Errorf("CloseMatching closed %d; CloseTaskNoticesTx closed %d", n, want)
			}
			got := dumpMail(t, viaMatch.st.DB)
			if !reflect.DeepEqual(got, dumpMail(t, viaTx.st.DB)) {
				t.Fatalf("tables differ:\nCloseMatching: %v\nCloseTaskNoticesTx: %v", got, dumpMail(t, viaTx.st.DB))
			}
			if c.key == "OPS-1" && reflect.DeepEqual(got, before) {
				t.Fatal("nothing was closed; the fixture does not exercise the close")
			}
		})
	}
}

func TestCloseMatchingByIDsStaysInsideKinds(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	question := f.sendOne(t, mail.Letter{From: "agent:alice", To: "user:customer", Kind: mail.KindTaskQuestion,
		Body: "?", NeedsReply: true, Data: aboutTask("OPS-1")})
	message := f.sendOne(t, mail.Letter{From: "agent:alice", To: "user:customer", Body: "hi", NeedsReply: true})
	m := fixedMail(f)
	n, err := m.CloseMatching(mail.Match{IDs: []string{question.ID, message.ID}, Kinds: []string{mail.KindTaskQuestion}}, "done")
	if err != nil || n != 1 {
		t.Fatalf("closed = %d, %v; want 1", n, err)
	}
	if got := f.show(t, "user:customer", question.ID); got.Open() || got.CloseNote != "done" ||
		got.AnsweredAt != store.FormatTime(closeAt) || got.AnswerID != "" {
		t.Fatalf("question = %+v", got)
	}
	if got := f.show(t, "user:customer", message.ID); !got.Open() {
		t.Fatalf("a letter of another kind was closed: %+v", got)
	}
	// Closing again closes nothing.
	if n, err := m.CloseMatching(mail.Match{IDs: []string{question.ID}, Kinds: []string{mail.KindTaskQuestion}}, "again"); err != nil || n != 0 {
		t.Fatalf("second close = %d, %v; want 0", n, err)
	}
	if got := f.show(t, "user:customer", question.ID); got.CloseNote != "done" {
		t.Fatalf("the second close rewrote the letter: %+v", got)
	}
	// Without kinds, without a note, or with a bad data key the call is refused.
	for name, c := range map[string]struct {
		match mail.Match
		note  string
	}{
		"no kinds":     {mail.Match{IDs: []string{message.ID}}, "x"},
		"no note":      {mail.Match{IDs: []string{message.ID}, Kinds: []string{mail.KindMessage}}, ""},
		"bad data key": {mail.Match{Kinds: []string{mail.KindMessage}, Data: map[string]string{"a') OR 1=1 --": "x"}}, "x"},
	} {
		_, err := m.CloseMatching(c.match, c.note)
		if mail.ErrorCode(err) != "invalid_argument" {
			t.Errorf("%s: err = %v; want invalid_argument", name, err)
		}
	}
	if got := f.show(t, "user:customer", message.ID); !got.Open() {
		t.Fatalf("a refused call closed a letter: %+v", got)
	}
}

func TestListMatchingOrderStateAndKey(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	send := func(to, kind, key string) mail.Letter {
		return f.sendOne(t, mail.Letter{From: "system:tasks", To: to, Kind: kind, Body: kind, NeedsReply: true,
			Data: aboutTask("OPS-1"), IdempotencyKey: key})
	}
	a := send("agent:alice", "task.goal", "task-goal:1")
	b := send("agent:alice", "task.assigned", "task-assigned:1")
	c := send("agent:alice", "task.goal", "task-goal:2")
	send("agent:bob", "task.goal", "task-goal:1")
	send("agent:alice", mail.KindMessage, "")
	if _, err := f.m.Close("agent:alice", b.ID, "seen"); err != nil {
		t.Fatal(err)
	}
	kinds := []string{"task.goal", "task.assigned"}
	list := func(match mail.Match) []string {
		t.Helper()
		got, err := f.m.ListMatching(match)
		if err != nil {
			t.Fatal(err)
		}
		return ids(got)
	}
	for name, c := range map[string]struct {
		match mail.Match
		want  []string
	}{
		"open, oldest":  {mail.Match{To: "agent:alice", Kinds: kinds, OpenOnly: true}, []string{a.ID, c.ID}},
		"any, oldest":   {mail.Match{To: "agent:alice", Kinds: kinds}, []string{a.ID, b.ID, c.ID}},
		"any, newest":   {mail.Match{To: "agent:alice", Kinds: kinds, Newest: true}, []string{c.ID, b.ID, a.ID}},
		"newest, limit": {mail.Match{To: "agent:alice", Kinds: kinds, Newest: true, Limit: 1}, []string{c.ID}},
		"by key":        {mail.Match{To: "agent:alice", Kinds: kinds, IdempotencyKey: "task-goal:1"}, []string{a.ID}},
		"closed by key": {mail.Match{To: "agent:alice", Kinds: kinds, IdempotencyKey: "task-assigned:1"}, []string{b.ID}},
		"open by key":   {mail.Match{To: "agent:alice", Kinds: kinds, OpenOnly: true, IdempotencyKey: "task-assigned:1"}, []string{}},
		"one kind":      {mail.Match{To: "agent:alice", Kinds: []string{"task.assigned"}}, []string{b.ID}},
	} {
		if got := list(c.match); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: ids = %v; want %v", name, got, c.want)
		}
	}
	if _, err := f.m.ListMatching(mail.Match{To: "agent:alice"}); mail.ErrorCode(err) != "invalid_argument" {
		t.Fatalf("list without kinds: err = %v; want invalid_argument", err)
	}
}
