package modkit

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestModuleServesDeliver(t *testing.T) {
	t.Parallel()
	var got []modproto.Letter
	fail := false
	m := &Module{Name: "tickets", Deliver: func(_ context.Context, l modproto.Letter) error {
		got = append(got, l)
		if fail {
			return errors.New("busy")
		}
		return nil
	}}
	deliver := func(h http.Handler, body string) int {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest("POST", "/deliver", strings.NewReader(body)))
		return rr.Code
	}
	body := `{"letter":{"id":"m-1","seq":7,"from":"agent:alice","to":"ticket:a","body":"hi","data":{"k":"v"},"attempts":3}}`
	if code := deliver(m.Handler(), body); code != 200 {
		t.Fatalf("deliver = %d; want 200", code)
	}
	if len(got) != 1 || got[0].ID != "m-1" || got[0].Seq != 7 || got[0].To != "ticket:a" || got[0].Data["k"] != "v" {
		t.Fatalf("letter = %+v", got)
	}
	fail = true
	if code := deliver(m.Handler(), body); code != 500 {
		t.Fatalf("deliver of a failing module = %d; want 500", code)
	}
	if code := deliver(m.Handler(), `{`); code != 400 {
		t.Fatalf("deliver of a bad body = %d; want 400", code)
	}
	if code := deliver((&Module{Name: "plain"}).Handler(), body); code != 404 {
		t.Fatalf("deliver without Deliver = %d; want 404", code)
	}
}
