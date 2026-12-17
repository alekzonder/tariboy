package diagnostickit

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestPublicChain(t *testing.T) {
	cause := errors.New("private")
	d := New("image.missing", "Missing file").WithFile("a\x1b[30m").WithLine(3).WithField("prompt").WithHint("Create it").WithCause(cause).WithDetail("path", "./p").WithDetail("token", "private")
	err := errors.Join(fmt.Errorf("private: %w", d), New("other", "https://user:private@example.com"), cause)
	var got *Diagnostic
	if !errors.As(err, &got) || got != d || !errors.Is(err, cause) {
		t.Fatal(err)
	}
	p := Public(err)
	if len(p) != 2 || p[0].Line != 3 || p[0].Details["path"] != "./p" || p[0].Unwrap() != nil || len(Public(cause)) != 0 {
		t.Fatal(p)
	}
	for _, v := range []any{p, d} {
		raw, e := json.Marshal(v)
		if e != nil || strings.Contains(string(raw), "private") || strings.Contains(string(raw), "\\u001b") {
			t.Fatal(string(raw), e)
		}
	}
}
