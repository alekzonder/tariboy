package promptkit

import (
	"strings"
	"testing"
)

func TestPrompt(t *testing.T) {
	const body = "\r\nПривет 🙂\r\n---\r\n\n$skills/demo"
	got, err := Parse([]byte("---\r\nname: review-v1\r\n---\r\n" + body))
	if err != nil || got != (Prompt{Name: "review-v1", Body: body}) {
		t.Fatal(got, err)
	}
	for _, desc := range []string{"", "note: review # now", "one\ntwo"} {
		got.Description = desc
		b, err := Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		if p, err := Parse(b); err != nil || p != got {
			t.Fatal(p, err)
		}
	}
}
func TestInvalidPrompt(t *testing.T) {
	for _, header := range []string{"", "name: 42", "name: [hi]", "name: ../bad", "name: a\nname: b", "name: ok\ndescription: 1", "name: &a ok\ndescription: *a", "description: only", "name: ok\n...\n--- # extra\nname: duplicate"} {
		if _, err := Parse([]byte("---\n" + header + "\n---\nbody")); err == nil {
			t.Errorf("accepted %q", header)
		}
	}
	for _, raw := range []string{"body", "---\nname: ok", "---\nname: ok\n---\n \n", "---\nname: ok\n---\n\xff", "---\nname: ok\n---\n" + strings.Repeat("x", 4<<20)} {
		if _, err := Parse([]byte(raw)); err == nil {
			t.Error("accepted invalid file")
		}
	}
	if _, err := Marshal(Prompt{Name: "../outside", Body: "x"}); err == nil {
		t.Fatal("unsafe name")
	}
}
