package moduleapi

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// addressModule is module() with the address scheme ticket and perms.
func addressModule(name string, perms ...string) modulehost.Identity {
	id := module(perms...)
	id.Name = name
	id.AddressSchemes = []string{"ticket"}
	return id
}

// addressCount decodes the answer of a mail/addresses route.
func addressCount(t *testing.T, rr *httptest.ResponseRecorder) int {
	t.Helper()
	var env struct {
		Result modproto.MailAddressesResponse `json:"result"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil || rr.Code != 200 {
		t.Fatalf("answer = %d %s (%v)", rr.Code, rr.Body, err)
	}
	return env.Result.Addresses
}

func TestMailAddressRoutesNeedPermission(t *testing.T) {
	t.Parallel()
	f := newMailFixture(t)
	tok := f.token(t, addressModule("tickets", modproto.PermMailSend))
	for _, c := range []struct{ method, path, body string }{
		{"PUT", "/api/module/v1/mail/addresses", `{"addresses":["ticket:a"]}`},
		{"POST", "/api/module/v1/mail/addresses", `{"address":"ticket:a"}`},
		{"DELETE", "/api/module/v1/mail/addresses/ticket:a", ""},
		{"GET", "/api/module/v1/mail/position", ""},
	} {
		wantErr(t, c.method+" "+c.path, call(f.api, c.method, c.path, tok, c.body), 403, "forbidden")
	}
}

func TestMailAddressRoutes(t *testing.T) {
	t.Parallel()
	f := newMailFixture(t)
	tok := f.token(t, addressModule("tickets", modproto.PermMailAddresses))
	other := f.token(t, addressModule("other", modproto.PermMailAddresses))
	put := func(token string, addresses ...string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(modproto.MailAddressesRequest{Addresses: addresses})
		return call(f.api, "PUT", "/api/module/v1/mail/addresses", token, string(body))
	}
	post := func(token, address string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(modproto.MailAddressRequest{Address: address})
		return call(f.api, "POST", "/api/module/v1/mail/addresses", token, string(body))
	}
	del := func(token, path string) *httptest.ResponseRecorder {
		return call(f.api, "DELETE", "/api/module/v1/mail/addresses/"+path, token, "")
	}

	// A module without its own address removes nothing: 0.
	if n := addressCount(t, del(tok, "ticket:missing")); n != 0 {
		t.Fatalf("delete of a missing address = %d; want 0", n)
	}
	for name, a := range map[string]string{
		"foreign scheme": "queue:OPS", "undeclared scheme": "note:a", "no scheme": "ticket",
		"empty name": "ticket:", "bad name": "ticket:-a", "long name": "ticket:" + strings.Repeat("a", 65),
		"slash": "ticket:a/b",
	} {
		wantErr(t, "post "+name, post(tok, a), 400, "invalid_argument")
		wantErr(t, "put "+name, put(tok, "ticket:ok", a), 400, "invalid_argument")
	}
	if n := addressCount(t, put(tok, "ticket:a", "ticket:b.c-d")); n != 2 {
		t.Fatalf("put = %d; want 2", n)
	}
	if n := addressCount(t, put(tok, "ticket:b.c-d", "ticket:e")); n != 2 {
		t.Fatalf("put again = %d; want 2", n)
	}
	if n, _ := f.mail.AddressCount("tickets"); n != 2 {
		t.Fatalf("put does not replace: %d addresses", n)
	}
	if _, err := f.mail.Send(mail.Letter{From: "agent:alice", To: "ticket:a", Body: "x"}); mail.ErrorCode(err) != "unknown_recipient" {
		t.Fatalf("send to a replaced address = %v", err)
	}
	for range 2 {
		if n := addressCount(t, post(tok, "ticket:f")); n != 3 {
			t.Fatalf("post = %d; want 3", n)
		}
	}
	wantErr(t, "post of a taken address", post(other, "ticket:f"), 409, "address_taken")
	wantErr(t, "put of a taken address", put(other, "ticket:f"), 409, "address_taken")
	if n := addressCount(t, del(other, "ticket:f")); n != 0 {
		t.Fatalf("delete of another module's address = %d", n)
	}
	if n := addressCount(t, del(tok, "ticket:b.c-d")); n != 2 {
		t.Fatalf("delete with . and - = %d; want 2", n)
	}
	if n := addressCount(t, del(tok, "ticket%3Ae")); n != 1 {
		t.Fatalf("delete of an escaped address = %d; want 1", n)
	}
	many := make([]string, 10001)
	for i := range many {
		many[i] = fmt.Sprintf("ticket:a%d", i)
	}
	wantErr(t, "put of 10 001 addresses", put(tok, many...), 400, "invalid_argument")
	if n := addressCount(t, put(tok, many[:10000]...)); n != 10000 {
		t.Fatalf("put of 10 000 addresses = %d", n)
	}
}

func TestMailPosition(t *testing.T) {
	t.Parallel()
	f := newMailFixture(t)
	tok := f.token(t, addressModule("tickets", modproto.PermMailAddresses))
	position := func() int64 {
		t.Helper()
		rr := call(f.api, "GET", "/api/module/v1/mail/position", tok, "")
		var env struct {
			Result modproto.MailPositionResponse `json:"result"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil || rr.Code != 200 {
			t.Fatalf("position = %d %s", rr.Code, rr.Body)
		}
		return env.Result.Seq
	}
	if p := position(); p != 0 {
		t.Fatalf("empty position = %d", p)
	}
	f.send(t, mail.Letter{From: "module:echo", To: "user:customer", Body: "1"})
	last := f.send(t, mail.Letter{From: "module:echo", To: "user:customer", Body: "2"})
	if p := position(); p != last.Seq {
		t.Fatalf("position = %d; want %d", p, last.Seq)
	}
}

func TestMailAddressRoutesUnavailableWithoutMail(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	a := New(Config{Tokens: reg, Log: quiet()})
	tok, _ := reg.Mint(addressModule("tickets", modproto.PermMailAddresses))
	for _, c := range []struct{ method, path, body string }{
		{"PUT", "/api/module/v1/mail/addresses", `{"addresses":[]}`},
		{"POST", "/api/module/v1/mail/addresses", `{"address":"ticket:a"}`},
		{"DELETE", "/api/module/v1/mail/addresses/ticket:a", ""},
		{"GET", "/api/module/v1/mail/position", ""},
	} {
		wantErr(t, c.method+" "+c.path, call(a, c.method, c.path, tok, c.body), 503, "unavailable")
	}
}
