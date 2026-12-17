package mail_test

import (
	"reflect"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/mail"
)

func aboutTask(key string) map[string]any { return map[string]any{"task_key": key} }

func TestOpenTaskKeysFollowRenderOrderWithoutSideEffects(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	n1 := f.sendOne(t, mail.Letter{From: "user:customer", To: "agent:alice", Body: "n", Data: aboutTask("DEV-1")})
	f.sendOne(t, mail.Letter{From: "user:customer", To: "agent:alice", Body: "plain"})
	f.sendOne(t, mail.Letter{From: "user:customer", To: "agent:alice", Body: "r", NeedsReply: true, Data: aboutTask("DEV-2")})
	f.sendOne(t, mail.Letter{From: "user:customer", To: "agent:bob", Body: "not alice's", Data: aboutTask("DEV-9")})

	keys, err := f.m.OpenTaskKeys("alice")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"DEV-2", "DEV-1", ""}; !reflect.DeepEqual(keys, want) {
		t.Fatalf("keys = %v; want %v", keys, want)
	}
	if got := f.show(t, "agent:alice", n1.ID); got.Attempts != 0 {
		t.Fatalf("reading the keys counted an attempt: %+v", got)
	}
}

// OpenLetters reads the rows OpenTaskKeys reads, in the same order: their
// focus keys are OpenTaskKeys. A letter whose data is not valid JSON has nil
// Data; reading changes nothing.
func TestOpenLettersMatchOpenTaskKeys(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	notice := f.sendOne(t, mail.Letter{From: "user:customer", To: "agent:alice", Kind: "task.assigned", Body: "n", Data: aboutTask("DEV-1")})
	plain := f.sendOne(t, mail.Letter{From: "user:customer", To: "agent:alice", Body: "plain", Data: map[string]any{"note": "x"}})
	bare := f.sendOne(t, mail.Letter{From: "agent:bob", To: "agent:alice", Body: "no data"})
	request := f.sendOne(t, mail.Letter{From: "user:customer", To: "agent:alice", Body: "r", NeedsReply: true, Data: aboutTask("DEV-2")})
	broken := f.sendOne(t, mail.Letter{From: "user:customer", To: "agent:alice", Body: "broken", Data: aboutTask("DEV-3")})
	f.sendOne(t, mail.Letter{From: "user:customer", To: "agent:bob", Body: "not alice's", Data: aboutTask("DEV-9")})
	if _, err := f.st.DB.Exec(`UPDATE mail SET data = '{not json' WHERE id = ?`, broken.ID); err != nil {
		t.Fatal(err)
	}

	letters, err := f.m.OpenLetters("alice")
	if err != nil {
		t.Fatal(err)
	}
	keys, err := f.m.OpenTaskKeys("alice")
	if err != nil {
		t.Fatal(err)
	}
	if got := focusKeys(letters); !reflect.DeepEqual(got, keys) {
		t.Fatalf("OpenLetters keys = %v; OpenTaskKeys = %v", got, keys)
	}
	want := []mail.OpenLetter{
		{ID: request.ID, Kind: "message", From: "user:customer", FocusKey: "DEV-2", Data: aboutTask("DEV-2")},
		{ID: notice.ID, Kind: "task.assigned", From: "user:customer", FocusKey: "DEV-1", Data: aboutTask("DEV-1")},
		{ID: plain.ID, Kind: "message", From: "user:customer", Data: map[string]any{"note": "x"}},
		{ID: bare.ID, Kind: "message", From: "agent:bob", Data: map[string]any{}},
		{ID: broken.ID, Kind: "message", From: "user:customer"},
	}
	if !reflect.DeepEqual(letters, want) {
		t.Fatalf("letters = %#v\nwant %#v", letters, want)
	}
	if got := f.show(t, "agent:alice", notice.ID); got.Attempts != 0 || !got.Open() {
		t.Fatalf("reading the letters touched one: %+v", got)
	}
}

func focusKeys(letters []mail.OpenLetter) []string {
	keys := []string{}
	for _, l := range letters {
		keys = append(keys, l.FocusKey)
	}
	return keys
}

// The focus key of a letter is the key OpenTaskKeys gives it, whatever the
// JSON type of data.task_key: a string, a number, a boolean, an object, no
// key, or data that is not valid JSON.
func TestOpenLettersFocusKeyIsOpenTaskKey(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for _, data := range []map[string]any{
		aboutTask("DEV-1"),
		{"task_key": 12},
		{"task_key": true},
		{"task_key": map[string]any{"k": "DEV-2"}},
		{"note": "no key"},
		aboutTask("DEV-3"),
	} {
		f.sendOne(t, mail.Letter{From: "user:customer", To: "agent:alice", Body: "b", Data: data})
	}
	if _, err := f.st.DB.Exec(`UPDATE mail SET data = '{not json' WHERE body = 'b' AND data LIKE '%DEV-3%'`); err != nil {
		t.Fatal(err)
	}
	letters, err := f.m.OpenLetters("alice")
	if err != nil {
		t.Fatal(err)
	}
	keys, err := f.m.OpenTaskKeys("alice")
	if err != nil {
		t.Fatal(err)
	}
	if got := focusKeys(letters); !reflect.DeepEqual(got, keys) {
		t.Fatalf("focus keys = %q; OpenTaskKeys = %q", got, keys)
	}
	if want := []string{"DEV-1", "12", "1", `{"k":"DEV-2"}`, "", ""}; !reflect.DeepEqual(keys, want) {
		t.Fatalf("OpenTaskKeys = %q; want %q", keys, want)
	}
}

func TestRenderIterationTaskRendersOnlyThatTask(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	a := f.sendOne(t, mail.Letter{From: "user:customer", To: "agent:alice", Body: "a", Data: aboutTask("DEV-1")})
	b := f.sendOne(t, mail.Letter{From: "user:customer", To: "agent:alice", Body: "b", NeedsReply: true, Data: aboutTask("DEV-2")})
	plain := f.sendOne(t, mail.Letter{From: "user:customer", To: "agent:alice", Body: "plain"})

	batch, err := f.m.RenderIterationTask("alice", "it-1", "DEV-1", 10)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := ids(batch), []string{a.ID}; !reflect.DeepEqual(got, want) {
		t.Fatalf("batch = %v; want %v", got, want)
	}
	for _, id := range []string{b.ID, plain.ID} {
		if got := f.show(t, "agent:alice", id); got.Attempts != 0 || !got.Open() {
			t.Fatalf("a letter of another task was touched: %+v", got)
		}
	}
	batch, err = f.m.RenderIterationTask("alice", "it-2", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := ids(batch), []string{plain.ID}; !reflect.DeepEqual(got, want) {
		t.Fatalf("letters without a task = %v; want %v", got, want)
	}
}

func TestInstantTakeForTaskHoldsLettersOfAnotherTask(t *testing.T) {
	t.Parallel()
	f := newInstantFixture(t)
	own := f.sendOne(t, mail.Letter{From: "user:customer", To: "agent:alice", Body: "own", Instant: true, Data: aboutTask("DEV-1")})
	plain := f.sendOne(t, mail.Letter{From: "user:customer", To: "agent:alice", Body: "plain", Instant: true})
	other := f.sendOne(t, mail.Letter{From: "user:customer", To: "agent:alice", Body: "other", Instant: true, Data: aboutTask("DEV-2")})

	got, err := f.m.TakeInstantForTask("alice", "it-1", "DEV-1")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{own.ID, plain.ID}; !reflect.DeepEqual(ids(got), want) {
		t.Fatalf("taken = %v; want %v", ids(got), want)
	}
	if stored := f.show(t, "agent:alice", other.ID); stored.Attempts != 0 || stored.InstantState == mail.InstantDelivered {
		t.Fatalf("the letter of another task was delivered: %+v", stored)
	}
}
